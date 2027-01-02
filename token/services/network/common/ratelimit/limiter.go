/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package ratelimit provides an anonymity-preserving, per-peer failure-weighted rate limiter
// for expensive cold signature verification at endorsement ingress.
//
// Buckets are keyed exclusively by the remote peer's authenticated transport identity (never by
// token-level pseudonyms such as nymEID), preventing both cross-transaction linkability and
// victim-UTXO lockout attacks.
//
// Admission uses pessimistic reservation with refund on success: Allow reserves FailureWeight
// tokens upfront before entering signature verification, and the returned done(penalize)
// callback refunds (FailureWeight - BaseCost) tokens when the request succeeds or fails for
// non-adversarial reasons (transient ledger/RPC errors, context cancellation, stale local
// public parameters, already-processed replays). Reserving FailureWeight upfront prevents
// concurrent wave attacks from bypassing the failure budget before verification completes,
// while refunding immediately on success lets honest gateway peers sustain high throughput.
package ratelimit

import (
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
)

const (
	defaultRate          = 100.0
	defaultBurst         = 1000.0
	defaultBaseCost      = 0.0
	defaultFailureWeight = 20.0
	defaultIdleTimeout   = 5 * time.Minute
	defaultMaxBuckets    = 4096

	maxIdleTimeout       = time.Hour
	sweepEveryNCalls     = 512
	evictionWarnInterval = time.Minute
)

var (
	logger = logging.MustGetLogger()

	// ErrRateLimited is returned (wrapped) when a remote peer has exhausted its
	// failure-weighted verification allowance.
	ErrRateLimited = errors.New("verification rate limit exceeded")
)

func noopDone(bool) {}

// Limiter meters expensive verification requests per authenticated remote peer.
//
// Implementations must be safe for concurrent use.
type Limiter interface {
	// Allow reserves FailureWeight tokens for peerID before verification begins.
	//
	// component identifies the ingress point for metrics (e.g. "fsc_endorser", "evm_endorser");
	// buckets themselves are shared node-wide by peerID so a peer cannot multiply its CPU
	// budget across endorsement protocols or TMSs.
	//
	// When allowed, Allow returns a non-nil idempotent done callback and a nil error. Callers
	// must invoke done(true) when cryptographic/request verification fails and done(false) when
	// verification succeeds or fails due to transient/infrastructure causes.
	//
	// An empty peerID is never throttled and returns a no-op callback.
	Allow(component string, peerID string) (done func(penalize bool), err error)
}

// Config configures the per-peer failure-weighted token-bucket limiter. Non-positive values
// for Rate, Burst, FailureWeight, MaxBuckets, and IdleTimeout fall back to DefaultConfig.
// BaseCost may be 0 (the default, pure failure-weighted mode); negative BaseCost falls back
// to 0.
type Config struct {
	// Rate is the sustained token refill rate per second, per peer.
	Rate float64
	// Burst is the maximum token capacity per peer. Must be at least FailureWeight;
	// Burst / FailureWeight bounds the maximum concurrent in-flight verifications per peer.
	Burst float64
	// BaseCost is the net token cost retained for a valid (non-penalized) request.
	// 0 (default) means honest requests are refunded in full after verification succeeds.
	BaseCost float64
	// FailureWeight is the token cost reserved upfront by Allow and retained on a penalized
	// verification failure. Sustained invalid verifications per peer are capped at
	// Rate / FailureWeight requests per second.
	FailureWeight float64
	// MaxBuckets caps the number of live peer buckets in memory.
	MaxBuckets int
	// IdleTimeout is how long a peer bucket may stay untouched before idle eviction.
	// Normalized to at least the time needed to refill from 0 to Burst (capped at 1h).
	IdleTimeout time.Duration
	// Metrics is the process-wide metrics provider. Nil discards metrics.
	Metrics metrics.Provider
}

// DefaultConfig returns the default per-peer verification rate limiter configuration:
// Rate=100/s, Burst=1000, BaseCost=0, FailureWeight=20 (50 concurrent in-flight slots per
// peer; 5 invalid verifications/s sustained), MaxBuckets=4096, IdleTimeout=5m.
func DefaultConfig() Config {
	return Config{
		Rate:          defaultRate,
		Burst:         defaultBurst,
		BaseCost:      defaultBaseCost,
		FailureWeight: defaultFailureWeight,
		MaxBuckets:    defaultMaxBuckets,
		IdleTimeout:   defaultIdleTimeout,
	}
}

func isValidPositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func isValidNonNegative(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func (c Config) normalize() Config {
	if !isValidPositive(c.Rate) {
		c.Rate = defaultRate
	}
	if !isValidNonNegative(c.BaseCost) {
		c.BaseCost = defaultBaseCost
	}
	if !isValidPositive(c.FailureWeight) {
		c.FailureWeight = defaultFailureWeight
	}
	if c.FailureWeight < c.BaseCost {
		c.FailureWeight = c.BaseCost
	}
	if !isValidPositive(c.Burst) {
		c.Burst = defaultBurst
	}
	if c.Burst < c.FailureWeight {
		c.Burst = c.FailureWeight
	}
	if c.MaxBuckets <= 0 {
		c.MaxBuckets = defaultMaxBuckets
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = defaultIdleTimeout
	}
	if refill := refillDuration(c.Burst, c.Rate); c.IdleTimeout < refill {
		c.IdleTimeout = refill
	}

	return c
}

func refillDuration(tokens float64, rate float64) time.Duration {
	if tokens <= 0 {
		return 0
	}
	seconds := tokens / rate
	if seconds >= maxIdleTimeout.Seconds() {
		return maxIdleTimeout
	}

	return time.Duration(seconds * float64(time.Second))
}

type bucket struct {
	tokens float64
	last   time.Time
}

func (b *bucket) effectiveTokens(now time.Time, rate float64, burst float64) float64 {
	elapsed := now.Sub(b.last)
	if elapsed <= 0 {
		return b.tokens
	}

	return math.Min(burst, b.tokens+elapsed.Seconds()*rate)
}

func (b *bucket) refill(now time.Time, rate float64, burst float64) {
	b.tokens = b.effectiveTokens(now, rate, burst)
	if now.After(b.last) {
		b.last = now
	}
}

type bucketLimiter struct {
	rate          float64
	burst         float64
	baseCost      float64
	failureWeight float64
	refundAmount  float64
	idleTimeout   time.Duration
	maxBuckets    int
	metrics       *limiterMetrics
	now           func() time.Time

	mu               sync.Mutex
	buckets          map[string]*bucket
	callsSinceSweep  int
	lastEvictionWarn time.Time
	published        int
}

// New returns a thread-safe per-peer failure-weighted Limiter with the given configuration.
// Non-positive values fall back to DefaultConfig.
func New(c Config) Limiter {
	return newBucketLimiter(c)
}

func newBucketLimiter(c Config) *bucketLimiter {
	c = c.normalize()

	return &bucketLimiter{
		rate:          c.Rate,
		burst:         c.Burst,
		baseCost:      c.BaseCost,
		failureWeight: c.FailureWeight,
		refundAmount:  c.FailureWeight - c.BaseCost,
		idleTimeout:   c.IdleTimeout,
		maxBuckets:    c.MaxBuckets,
		metrics:       newMetrics(c.Metrics),
		now:           time.Now,
		buckets:       make(map[string]*bucket),
		published:     -1,
	}
}

func (l *bucketLimiter) Allow(component string, peerID string) (func(bool), error) {
	if len(peerID) == 0 {
		return noopDone, nil
	}

	if err := l.reserve(peerID); err != nil {
		l.metrics.Denied.With(componentLabel, component).Add(1)

		return nil, err
	}

	var finished atomic.Bool

	return func(penalize bool) {
		if !finished.CompareAndSwap(false, true) {
			return
		}
		if penalize {
			l.metrics.Penalties.With(componentLabel, component).Add(1)

			return
		}
		l.refund(peerID)
	}, nil
}

func (l *bucketLimiter) reserve(peerID string) error {
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.publishBucketsLocked()

	l.maybeSweep(now)

	b, ok := l.buckets[peerID]
	if !ok {
		l.makeRoom(now)
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[peerID] = b
	} else {
		b.refill(now, l.rate, l.burst)
	}

	if b.tokens < l.failureWeight {
		retryAfter := refillDuration(l.failureWeight-b.tokens, l.rate)

		return errors.Wrapf(ErrRateLimited, "peer [%s] retry after %s", peerID, retryAfter)
	}

	b.tokens -= l.failureWeight

	return nil
}

func (l *bucketLimiter) refund(peerID string) {
	if l.refundAmount <= 0 {
		return
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[peerID]
	if !ok {
		return
	}
	b.refill(now, l.rate, l.burst)
	b.tokens = math.Min(l.burst, b.tokens+l.refundAmount)
}

func (l *bucketLimiter) maybeSweep(now time.Time) {
	l.callsSinceSweep++
	if l.callsSinceSweep < sweepEveryNCalls {
		return
	}
	l.callsSinceSweep = 0
	l.sweepIdle(now)
}

func (l *bucketLimiter) sweepIdle(now time.Time) {
	for key, b := range l.buckets {
		if now.Sub(b.last) >= l.idleTimeout {
			delete(l.buckets, key)
		}
	}
}

func (l *bucketLimiter) makeRoom(now time.Time) {
	if len(l.buckets) < l.maxBuckets {
		return
	}

	l.sweepIdle(now)
	if len(l.buckets) < l.maxBuckets {
		return
	}

	type entry struct {
		key       string
		last      time.Time
		throttled bool
	}
	entries := make([]entry, 0, len(l.buckets))
	for k, b := range l.buckets {
		eff := b.effectiveTokens(now, l.rate, l.burst)
		entries = append(entries, entry{
			key:       k,
			last:      b.last,
			throttled: eff < l.failureWeight,
		})
	}
	// Evict non-throttled buckets before throttled buckets so churn of honest peers
	// cannot clear an active attacker's depleted bucket; within each tier evict LRU.
	slices.SortFunc(entries, func(a, b entry) int {
		if a.throttled != b.throttled {
			if !a.throttled {
				return -1
			}

			return 1
		}

		return a.last.Compare(b.last)
	})

	toDrop := len(l.buckets) - l.maxBuckets + 1
	for i := range toDrop {
		delete(l.buckets, entries[i].key)
	}

	if l.lastEvictionWarn.IsZero() || now.Sub(l.lastEvictionWarn) >= evictionWarnInterval {
		l.lastEvictionWarn = now
		logger.Warnf("verification rate limiter reached maxBuckets (%d); evicted %d peer bucket(s)", l.maxBuckets, toDrop)
	}
}

func (l *bucketLimiter) publishBucketsLocked() {
	n := len(l.buckets)
	if n == l.published {
		return
	}
	l.published = n
	l.metrics.BucketsActive.Set(float64(n))
}
