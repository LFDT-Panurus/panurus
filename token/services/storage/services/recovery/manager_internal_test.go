/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package recovery

import (
	"context"
	"testing"
	"time"

	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubStorage is a hand-written Storage double, not the counterfeiter mock in
// this package's mock subpackage: that mock imports this package to reference
// its interfaces, so an internal (package recovery) test file cannot import
// it without an import cycle. External tests use the counterfeiter mock; this
// file needs the internal-test package for direct access to unexported
// Manager fields and methods.
type stubStorage struct {
	releaseFn   func(ctx context.Context, txID, owner, message string) error
	setStatusFn func(ctx context.Context, txID string, status dbdriver.TxStatus, message string) error
}

func (s *stubStorage) AcquireRecoveryLeadership(context.Context) (Leadership, bool, error) {
	return nil, false, nil
}

func (s *stubStorage) ClaimPendingTransactions(context.Context, time.Duration, time.Duration, int, string) ([]*ttxdb.RecoveryClaim, error) {
	return nil, nil
}

func (s *stubStorage) ReleaseRecoveryClaim(ctx context.Context, txID, owner, message string) error {
	if s.releaseFn != nil {
		return s.releaseFn(ctx, txID, owner, message)
	}

	return nil
}

func (s *stubStorage) SetStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) error {
	if s.setStatusFn != nil {
		return s.setStatusFn(ctx, txID, status, message)
	}

	return nil
}

// TestFinishAbandonedRecovery_ClearsInFlightOnlyAfterReleaseCompletes is the
// regression test for round 8 review finding 2: clearing inFlight before the
// release completes lets a sweep that reclaims txID in that window start a
// second, concurrent Recover call, which the finisher's later release then
// pulls the rug out from under.
func TestFinishAbandonedRecovery_ClearsInFlightOnlyAfterReleaseCompletes(t *testing.T) {
	releaseStarted := make(chan struct{})
	releaseProceed := make(chan struct{})
	store := &stubStorage{
		releaseFn: func(context.Context, string, string, string) error {
			close(releaseStarted)
			<-releaseProceed

			return nil
		},
	}

	m := NewManager(logging.MustGetLogger(), store, nil, Config{InstanceID: "inst"})
	//nolint:fatcontext // test double for Start's own field assignment, not a per-request context
	m.ctx, m.cancel = context.WithCancel(context.Background())
	defer m.cancel()

	const txID = "tx1"
	require.True(t, m.tryMarkInFlight(txID))

	resultCh := make(chan error, 1)
	resultCh <- nil
	_, cancelRecover := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		m.finishAbandonedRecovery(m.ctx, "inst", txID, time.Time{}, resultCh, cancelRecover)
		close(done)
	}()

	select {
	case <-releaseStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("release was never started")
	}

	assert.False(t, m.tryMarkInFlight(txID),
		"inFlight must still be held while the release is in progress, or a concurrent sweep could start a second Recover call for the same tx")

	close(releaseProceed)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("finishAbandonedRecovery never returned")
	}

	assert.True(t, m.tryMarkInFlight(txID), "inFlight must be cleared once the release has actually completed")
}

// TestFinishAbandonedRecovery_SkipsOrphanPromotionAfterStop is the regression
// test for round 8 review finding 3: SetStatus is unconditional and
// owner-blind, unlike the owner-scoped release beside it, so once Stop() has
// released leadership a live peer could have already resolved txID (e.g. to
// Confirmed) by the time this detached finisher's NotFound result arrives.
// Promoting to Orphan in that case would stomp a real outcome with a stale
// one; finishAbandonedRecovery must skip the promotion once it observes the
// manager already stopped.
func TestFinishAbandonedRecovery_SkipsOrphanPromotionAfterStop(t *testing.T) {
	setStatusCalls := 0
	store := &stubStorage{
		setStatusFn: func(context.Context, string, dbdriver.TxStatus, string) error {
			setStatusCalls++

			return nil
		},
	}

	m := NewManager(logging.MustGetLogger(), store, nil, Config{
		InstanceID:          "inst",
		NotFoundGracePeriod: time.Millisecond,
	})
	//nolint:fatcontext // test double for Start's own field assignment, not a per-request context
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.cancel() // simulate Stop() having already run before this attempt returns

	const txID = "tx1"
	m.tryMarkInFlight(txID)

	resultCh := make(chan error, 1)
	resultCh <- errors.Wrap(storage.ErrTxNotFound, "failed to get transaction")
	_, cancelRecover := context.WithCancel(context.Background())

	storedAt := time.Now().Add(-time.Hour) // well past the 1ms grace period

	m.finishAbandonedRecovery(m.ctx, "inst", txID, storedAt, resultCh, cancelRecover)

	assert.Equal(t, 0, setStatusCalls,
		"must not promote to Orphan once Stop() has already run: a live peer may have since resolved txID and SetStatus has no owner/status guard to protect that outcome")
}

// TestPreferResult exercises the tie-break directly, without relying on real
// goroutine/timer timing to force the race between a handler result and a
// deadline firing at the same instant.
func TestPreferResult(t *testing.T) {
	t.Run("returns the result and ok=true when it arrived before the deadline fired", func(t *testing.T) {
		resultCh := make(chan error, 1)
		resultCh <- nil

		ok, err := preferResult(resultCh)
		assert.True(t, ok)
		assert.NoError(t, err)
	})

	t.Run("reports ok=false when the handler has not finished yet", func(t *testing.T) {
		resultCh := make(chan error, 1)

		ok, _ := preferResult(resultCh)
		assert.False(t, ok)
	})
}

func TestIsPowerOfTwo(t *testing.T) {
	assert.False(t, isPowerOfTwo(0))
	assert.False(t, isPowerOfTwo(-2))
	assert.True(t, isPowerOfTwo(1))
	assert.True(t, isPowerOfTwo(2))
	assert.False(t, isPowerOfTwo(3))
	assert.True(t, isPowerOfTwo(4))
	assert.False(t, isPowerOfTwo(5))
	assert.True(t, isPowerOfTwo(8))
}

func TestFinishAbandonedRecovery_BoundsCleanupWithTimeoutAndClearsInFlight(t *testing.T) {
	var hasDeadline bool
	store := &stubStorage{
		releaseFn: func(ctx context.Context, _, _, _ string) error {
			_, hasDeadline = ctx.Deadline()
			<-ctx.Done()

			return ctx.Err()
		},
	}

	m := NewManager(logging.MustGetLogger(), store, nil, Config{
		InstanceID:         "inst",
		TransactionTimeout: 50 * time.Millisecond,
	})
	//nolint:fatcontext // test double for Start's own field assignment
	m.ctx, m.cancel = context.WithCancel(context.Background())
	defer m.cancel()

	require.True(t, m.tryMarkInFlight("tx-bound"))
	resultCh := make(chan error, 1)
	resultCh <- nil
	_, cancelRecover := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		m.finishAbandonedRecovery(m.ctx, "inst", "tx-bound", time.Time{}, resultCh, cancelRecover)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("finishAbandonedRecovery did not time out a hung release")
	}

	assert.True(t, hasDeadline, "cleanup context must carry a deadline")
	assert.True(t, m.tryMarkInFlight("tx-bound"), "inFlight must be cleared after cleanup finishes")
}

type statusReaderStorage struct {
	stubStorage
	status dbdriver.TxStatus
	getErr error
}

func (s *statusReaderStorage) GetStatus(context.Context, string) (dbdriver.TxStatus, string, error) {
	return s.status, "", s.getErr
}

type conditionalStatusStorage struct {
	stubStorage
	called  bool
	updated bool
	err     error
}

func (s *conditionalStatusStorage) SetStatusIfPending(context.Context, string, dbdriver.TxStatus, string) (bool, error) {
	s.called = true

	return s.updated, s.err
}

func TestTryMarkOrphan_ChecksPendingStatus(t *testing.T) {
	t.Run("skips SetStatus when StatusReader reports Confirmed", func(t *testing.T) {
		setCalled := false
		store := &statusReaderStorage{
			setStatusFn: func(context.Context, string, dbdriver.TxStatus, string) error {
				setCalled = true

				return nil
			},
			status: dbdriver.Confirmed,
		}
		m := NewManager(logging.MustGetLogger(), store, nil, Config{NotFoundGracePeriod: time.Millisecond})
		assert.False(t, m.tryMarkOrphan(context.Background(), "tx-confirmed", "orphan"))
		assert.False(t, setCalled, "must not overwrite Confirmed with Orphan")
	})

	t.Run("marks Orphan when StatusReader reports Pending", func(t *testing.T) {
		setCalled := false
		store := &statusReaderStorage{
			setStatusFn: func(context.Context, string, dbdriver.TxStatus, string) error {
				setCalled = true

				return nil
			},
			status: dbdriver.Pending,
		}
		m := NewManager(logging.MustGetLogger(), store, nil, Config{NotFoundGracePeriod: time.Millisecond})
		assert.True(t, m.tryMarkOrphan(context.Background(), "tx-pending", "orphan"))
		assert.True(t, setCalled)
	})

	t.Run("prefers ConditionalStatusStore when implemented", func(t *testing.T) {
		setCalled := false
		store := &conditionalStatusStorage{
			setStatusFn: func(context.Context, string, dbdriver.TxStatus, string) error {
				setCalled = true

				return nil
			},
			updated: false,
		}
		m := NewManager(logging.MustGetLogger(), store, nil, Config{NotFoundGracePeriod: time.Millisecond})
		assert.False(t, m.tryMarkOrphan(context.Background(), "tx-cas", "orphan"))
		assert.True(t, store.called)
		assert.False(t, setCalled)
	})
}

type stubLeadership struct {
	closed bool
}

func (l *stubLeadership) Close() error {
	l.closed = true

	return nil
}

type failingClaimStorage struct {
	stubStorage
	claimErr error
}

func (s *failingClaimStorage) ClaimPendingTransactions(context.Context, time.Duration, time.Duration, int, string) ([]*ttxdb.RecoveryClaim, error) {
	return nil, s.claimErr
}

func TestRunSweep_ReleasesReusedLeadershipOnError(t *testing.T) {
	leader := &stubLeadership{}
	store := &failingClaimStorage{claimErr: errors.New("connection lost")}
	m := NewManager(logging.MustGetLogger(), store, nil, Config{
		InstanceID:  "inst",
		BatchSize:   1,
		WorkerCount: 1,
	})
	// Simulate leadership held across sweeps because an abandoned tx is still inFlight.
	m.leadership = leader
	require.True(t, m.tryMarkInFlight("tx-stuck"))

	err := m.runSweep(context.Background())
	require.Error(t, err)
	assert.True(t, leader.closed, "reused leadership must be released when sweep fails so next sweep re-acquires cleanly")
	assert.Nil(t, m.leadership)
}
