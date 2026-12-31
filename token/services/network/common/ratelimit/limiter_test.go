/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ratelimit

import (
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestAllow_EmptyPeerBypasses(t *testing.T) {
	t.Parallel()
	l := New(DefaultConfig())
	for range 100 {
		done, err := l.Allow("fsc_endorser", "")
		require.NoError(t, err)
		require.NotNil(t, done)
		done(true)
	}
}

func TestAllow_HonestPeerRefundsAndSustainsHighThroughput(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(time.Unix(1_700_000_000, 0))
	l := newBucketLimiter(Config{
		Rate:          100,
		Burst:         100,
		BaseCost:      0,
		FailureWeight: 20,
	})
	l.now = clk.Now

	// With BaseCost=0 and full refund on success, an honest peer can execute far more
	// sequential requests than Burst without advancing the clock.
	for range 500 {
		done, err := l.Allow("fsc_endorser", "honest-gateway")
		require.NoError(t, err)
		done(false)
	}
}

func TestAllow_WaveAttackBlockedByPessimisticReserve(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(time.Unix(1_700_000_000, 0))
	l := newBucketLimiter(Config{
		Rate:          100,
		Burst:         100, // 5 concurrent slots at FailureWeight=20
		BaseCost:      0,
		FailureWeight: 20,
	})
	l.now = clk.Now

	// Attacker fires 20 concurrent invalid requests before any finishes.
	var dones []func(bool)
	for range 5 {
		done, err := l.Allow("fsc_endorser", "attacker")
		require.NoError(t, err)
		dones = append(dones, done)
	}
	for range 15 {
		done, err := l.Allow("fsc_endorser", "attacker")
		require.ErrorIs(t, err, ErrRateLimited)
		assert.Nil(t, done)
	}

	// All 5 fail verification; tokens stay deducted.
	for _, done := range dones {
		done(true)
	}

	// Still blocked immediately after failures.
	_, err := l.Allow("fsc_endorser", "attacker")
	require.ErrorIs(t, err, ErrRateLimited)

	// After 199ms (19.9 tokens < 20), still blocked.
	clk.Advance(199 * time.Millisecond)
	_, err = l.Allow("fsc_endorser", "attacker")
	require.ErrorIs(t, err, ErrRateLimited)

	// After 1ms more (200ms total -> 20 tokens = 5 req/s sustained), exactly 1 allowed.
	clk.Advance(1 * time.Millisecond)
	done, err := l.Allow("fsc_endorser", "attacker")
	require.NoError(t, err)
	done(true)

	_, err = l.Allow("fsc_endorser", "attacker")
	require.ErrorIs(t, err, ErrRateLimited)
}

func TestAllow_DoneCallbackIsIdempotent(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(time.Unix(1_700_000_000, 0))
	l := newBucketLimiter(Config{
		Rate:          10,
		Burst:         40, // 2 slots
		BaseCost:      0,
		FailureWeight: 20,
	})
	l.now = clk.Now

	done1, err := l.Allow("fsc_endorser", "peer-a")
	require.NoError(t, err)
	done2, err := l.Allow("fsc_endorser", "peer-a")
	require.NoError(t, err)

	// Double-calling done1(false) must only refund once (20 tokens), not twice (40 tokens).
	done1(false)
	done1(false)
	done2(true)

	// Bucket has 20 tokens -> exactly 1 more request fits, not 2.
	done3, err := l.Allow("fsc_endorser", "peer-a")
	require.NoError(t, err)
	_, err = l.Allow("fsc_endorser", "peer-a")
	require.ErrorIs(t, err, ErrRateLimited)
	done3(true)
}

func TestAllow_PeerIsolationAndSharedAcrossComponents(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(time.Unix(1_700_000_000, 0))
	l := newBucketLimiter(Config{
		Rate:          10,
		Burst:         20,
		BaseCost:      0,
		FailureWeight: 20,
	})
	l.now = clk.Now

	// Exhaust attacker on fsc_endorser.
	done, err := l.Allow("fsc_endorser", "attacker")
	require.NoError(t, err)
	done(true)

	// Attacker is also blocked on evm_endorser (node-wide shared bucket).
	_, err = l.Allow("evm_endorser", "attacker")
	require.ErrorIs(t, err, ErrRateLimited)

	// Honest peer is completely unaffected.
	doneHonest, err := l.Allow("fsc_endorser", "honest")
	require.NoError(t, err)
	doneHonest(false)
}

func TestAllow_NonZeroBaseCost(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(time.Unix(1_700_000_000, 0))
	l := newBucketLimiter(Config{
		Rate:          10,
		Burst:         22,
		BaseCost:      2,
		FailureWeight: 20,
	})
	l.now = clk.Now

	// First valid request: reserves 20 (remaining 2), refunds 18 (remaining 20).
	done, err := l.Allow("fsc_endorser", "peer")
	require.NoError(t, err)
	done(false)

	// Second valid request: reserves 20 (remaining 0), refunds 18 (remaining 18).
	done, err = l.Allow("fsc_endorser", "peer")
	require.NoError(t, err)
	done(false)

	// Now at 18 < FailureWeight(20), so next request waits for 2 tokens (200ms).
	_, err = l.Allow("fsc_endorser", "peer")
	require.ErrorIs(t, err, ErrRateLimited)

	clk.Advance(200 * time.Millisecond)
	done, err = l.Allow("fsc_endorser", "peer")
	require.NoError(t, err)
	done(false)
}

func TestEviction_PreservesThrottledPeersUnderChurn(t *testing.T) {
	t.Parallel()
	clk := newFakeClock(time.Unix(1_700_000_000, 0))
	l := newBucketLimiter(Config{
		Rate:          1,
		Burst:         20,
		BaseCost:      0,
		FailureWeight: 20,
		MaxBuckets:    3,
		IdleTimeout:   time.Minute,
	})
	l.now = clk.Now

	// Attacker exhausts its bucket at t=0.
	done, err := l.Allow("fsc_endorser", "attacker")
	require.NoError(t, err)
	done(true)

	// Honest peers fill and churn the remaining slots.
	for i := range 10 {
		clk.Advance(10 * time.Millisecond)
		d, err := l.Allow("fsc_endorser", fmt.Sprintf("honest-%d", i))
		require.NoError(t, err)
		d(false)
	}

	// Attacker's depleted bucket must NOT have been evicted by honest peer churn.
	_, err = l.Allow("fsc_endorser", "attacker")
	require.ErrorIs(t, err, ErrRateLimited)
	assert.LessOrEqual(t, len(l.buckets), 3)
}

func TestNormalize_ClampsInvalidAndRefillIdleTimeout(t *testing.T) {
	t.Parallel()

	cfg := (Config{
		Rate:          math.NaN(),
		Burst:         math.Inf(1),
		BaseCost:      -5,
		FailureWeight: math.Inf(-1),
		MaxBuckets:    -1,
		IdleTimeout:   -time.Second,
	}).normalize()

	assert.InDelta(t, defaultRate, cfg.Rate, 1e-9)
	assert.InDelta(t, defaultBurst, cfg.Burst, 1e-9)
	assert.InDelta(t, defaultBaseCost, cfg.BaseCost, 1e-9)
	assert.InDelta(t, defaultFailureWeight, cfg.FailureWeight, 1e-9)
	assert.Equal(t, defaultMaxBuckets, cfg.MaxBuckets)
	assert.Equal(t, defaultIdleTimeout, cfg.IdleTimeout)

	// Burst < FailureWeight and FailureWeight < BaseCost are clamped upward.
	cfg2 := (Config{
		Rate:          1,
		Burst:         5,
		BaseCost:      30,
		FailureWeight: 10,
		IdleTimeout:   time.Second,
	}).normalize()
	assert.InDelta(t, 30.0, cfg2.FailureWeight, 1e-9)
	assert.InDelta(t, 30.0, cfg2.Burst, 1e-9)
	// IdleTimeout raised to at least Burst/Rate = 30s.
	assert.Equal(t, 30*time.Second, cfg2.IdleTimeout)
}

func TestConcurrency_RaceFree(t *testing.T) {
	t.Parallel()
	l := New(Config{
		Rate:          1000,
		Burst:         200,
		BaseCost:      0,
		FailureWeight: 20,
		MaxBuckets:    16,
		IdleTimeout:   time.Second,
	})

	var wg sync.WaitGroup
	var denied atomic.Int64
	for g := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			peer := fmt.Sprintf("peer-%d", id%24)
			for i := range 200 {
				done, err := l.Allow("fsc_endorser", peer)
				if err != nil {
					if errors.Is(err, ErrRateLimited) {
						denied.Add(1)
					}

					continue
				}
				done(i%3 == 0)
			}
		}(g)
	}
	wg.Wait()
	assert.Positive(t, denied.Load())
}
