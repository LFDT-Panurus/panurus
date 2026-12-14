/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	mock "github.com/LFDT-Panurus/panurus/x/token/services/network/evm/internal/mock/client"
)

// stubState reports whether an anchor has been applied, and what hash it recorded.
type stubState struct {
	mu    sync.Mutex
	hash  []byte
	found bool
	err   error
}

func (s *stubState) TokenRequestHash(context.Context, [32]byte) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.hash, s.found, s.err
}

func (s *stubState) apply(hash []byte) {
	s.mu.Lock()
	s.hash, s.found = hash, true
	s.mu.Unlock()
}

// recordingListener captures the single notification a listener is allowed to receive, through
// whichever of OnStatus/OnError actually fires.
type recordingListener struct {
	mu           sync.Mutex
	done         chan struct{}
	status       int
	message      string
	trHash       []byte
	err          error
	notified     int
	statusCalled bool
	errorCalled  bool
}

func newRecordingListener() *recordingListener {
	return &recordingListener{done: make(chan struct{})}
}

func (l *recordingListener) OnStatus(_ context.Context, _ string, status int, message string, trHash []byte) {
	l.mu.Lock()
	l.status, l.message, l.trHash = status, message, trHash
	l.statusCalled = true
	l.notified++
	first := l.notified == 1
	l.mu.Unlock()
	if first {
		close(l.done)
	}
}

func (l *recordingListener) OnError(_ context.Context, _ string, err error) {
	l.mu.Lock()
	l.err = err
	l.errorCalled = true
	l.notified++
	first := l.notified == 1
	l.mu.Unlock()
	if first {
		close(l.done)
	}
}

func (l *recordingListener) wait(t *testing.T) {
	t.Helper()
	select {
	case <-l.done:
	case <-time.After(3 * time.Second):
		t.Fatal("listener was never notified")
	}
}

func anchor(low byte) [32]byte {
	var a [32]byte
	a[31] = low

	return a
}

func fastManager(evm client.EVMClient, state StateReader, timeout time.Duration) *Manager {
	return NewManager(evm, state, testAddress(0xAA), 0, "", 5*time.Millisecond, timeout)
}

// --- resolution by eth transaction hash ------------------------------------------------------------

// TestStatusByTxHash covers the lifecycle visible to whoever submitted the transaction.
func TestStatusByTxHash(t *testing.T) {
	blockNumber := uint64(10)

	t.Run("mined and successful is Valid", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.GetTransactionReceiptReturns(&client.Receipt{BlockNumber: &blockNumber, Status: 1}, nil)

		code, _, err := fastManager(evm, &stubState{}, time.Second).StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Valid, code)
	})

	t.Run("reverted is Invalid", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.GetTransactionReceiptReturns(&client.Receipt{BlockNumber: &blockNumber, Status: 0}, nil)

		code, message, err := fastManager(evm, &stubState{}, time.Second).StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Invalid, code)
		assert.NotEmpty(t, message, "a revert must carry a reason for the receipt")
	})

	t.Run("pending in the mempool is Busy", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.GetTransactionReceiptReturns(nil, nil)
		evm.IsPendingReturns(true, true, nil)

		code, _, err := fastManager(evm, &stubState{}, time.Second).StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Busy, code)
	})

	t.Run("unknown to the node is Unknown", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.GetTransactionReceiptReturns(nil, nil)
		evm.IsPendingReturns(false, false, nil)

		code, _, err := fastManager(evm, &stubState{}, time.Second).StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Unknown, code, "a dropped transaction must never be reported as the zero code")
	})

	t.Run("unfinalized mined receipt is Busy when blockTag is finalized", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.BlockNumberAtReturns(blockNumber-1, nil)
		evm.GetTransactionReceiptReturns(&client.Receipt{BlockNumber: &blockNumber, Status: 1}, nil)

		m := NewManager(evm, &stubState{}, testAddress(0xAA), 0, client.BlockTagFinalized, 5*time.Millisecond, time.Second)
		code, _, err := m.StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Busy, code)
		assert.Equal(t, 1, evm.BlockNumberAtCallCount())
	})

	t.Run("finalized mined receipt is Valid when blockTag is finalized", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.BlockNumberAtReturns(blockNumber, nil)
		evm.GetTransactionReceiptReturns(&client.Receipt{BlockNumber: &blockNumber, Status: 1}, nil)

		m := NewManager(evm, &stubState{}, testAddress(0xAA), 0, client.BlockTagFinalized, 5*time.Millisecond, time.Second)
		code, _, err := m.StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Valid, code)
	})

	t.Run("BlockNumberAt error returns Unknown", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.BlockNumberAtReturns(0, errors.New("rpc down"))

		m := NewManager(evm, &stubState{}, testAddress(0xAA), 0, client.BlockTagFinalized, 5*time.Millisecond, time.Second)
		code, _, err := m.StatusByTxHash(t.Context(), client.Hash{})
		require.Error(t, err)
		assert.Equal(t, driver.Unknown, code)
		assert.Zero(t, evm.GetTransactionReceiptCallCount(), "receipt must not be read when finality head fails")
	})

	t.Run("minority-fork receipt with mismatched BlockHash is Busy", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.BlockNumberAtReturns(blockNumber, nil)
		receiptHash := client.Hash{0xAA}
		canonicalHash := client.Hash{0xBB}
		evm.GetTransactionReceiptReturns(&client.Receipt{
			BlockNumber: &blockNumber,
			BlockHash:   receiptHash,
			Status:      1,
		}, nil)
		evm.BlockHashAtReturns(canonicalHash, nil)

		m := NewManager(evm, &stubState{}, testAddress(0xAA), 0, client.BlockTagFinalized, 5*time.Millisecond, time.Second)
		code, _, err := m.StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Busy, code)
		assert.Equal(t, 1, evm.BlockHashAtCallCount())
	})

	t.Run("finalized receipt with matching BlockHash is Valid", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.BlockNumberAtReturns(blockNumber, nil)
		canonicalHash := client.Hash{0xBB}
		evm.GetTransactionReceiptReturns(&client.Receipt{
			BlockNumber: &blockNumber,
			BlockHash:   canonicalHash,
			Status:      1,
		}, nil)
		evm.BlockHashAtReturns(canonicalHash, nil)

		m := NewManager(evm, &stubState{}, testAddress(0xAA), 0, client.BlockTagFinalized, 5*time.Millisecond, time.Second)
		code, _, err := m.StatusByTxHash(t.Context(), client.Hash{})
		require.NoError(t, err)
		assert.Equal(t, driver.Valid, code)
	})

	t.Run("BlockHashAt error returns Unknown", func(t *testing.T) {
		evm := &mock.EVMClient{}
		evm.BlockNumberAtReturns(blockNumber, nil)
		evm.GetTransactionReceiptReturns(&client.Receipt{
			BlockNumber: &blockNumber,
			BlockHash:   client.Hash{0xAA},
			Status:      1,
		}, nil)
		evm.BlockHashAtReturns(client.Hash{}, errors.New("rpc down"))

		m := NewManager(evm, &stubState{}, testAddress(0xAA), 0, client.BlockTagFinalized, 5*time.Millisecond, time.Second)
		code, _, err := m.StatusByTxHash(t.Context(), client.Hash{})
		require.Error(t, err)
		assert.Equal(t, driver.Unknown, code)
	})
}

func TestAddListenerBoundsConcurrentWatchers(t *testing.T) {
	state := &stubState{found: false}
	m := fastManager(&mock.EVMClient{}, state, 200*time.Millisecond)

	// Seed pending map to the cap directly so the test does not spawn 4096 goroutines.
	m.mu.Lock()
	for i := range maxPendingWatchers {
		m.pending["seeded-"+string(rune(i/256+1))+"-"+string(rune(i%256+1))] = []driver.FinalityListener{newRecordingListener()}
	}
	m.mu.Unlock()

	err := m.AddListener(t.Context(), anchor(99), "anchor-overflow", newRecordingListener())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many concurrent watchers")
}

func TestAddListenerBoundsPerAnchorListeners(t *testing.T) {
	state := &stubState{found: false}
	m := fastManager(&mock.EVMClient{}, state, 200*time.Millisecond)

	for range maxListenersPerAnchor {
		require.NoError(t, m.AddListener(t.Context(), anchor(1), "anchor-1", newRecordingListener()))
	}
	err := m.AddListener(t.Context(), anchor(1), "anchor-1", newRecordingListener())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many listeners")
}

// --- resolution by anchor --------------------------------------------------------------------------

// TestStatusByAnchorSuccessIsObservable checks the recipient-side signal: a recorded anchor proves the
// transition committed, and carries the token-request hash.
func TestStatusByAnchorSuccessIsObservable(t *testing.T) {
	state := &stubState{hash: []byte("tr-hash"), found: true}
	m := fastManager(&mock.EVMClient{}, state, time.Second)

	code, hash, _, err := m.StatusByAnchor(t.Context(), anchor(0x01))
	require.NoError(t, err)
	assert.Equal(t, driver.Valid, code)
	assert.Equal(t, []byte("tr-hash"), hash)
}

// TestStatusByAnchorFailureIsNotObservable pins the asymmetry the design calls out: a failed
// apply reverts and leaves nothing on chain, so an absent anchor is Unknown, never Invalid. Reporting
// Invalid here would make a merely-pending transaction look permanently failed.
func TestStatusByAnchorFailureIsNotObservable(t *testing.T) {
	m := fastManager(&mock.EVMClient{}, &stubState{found: false}, time.Second)

	code, hash, _, err := m.StatusByAnchor(t.Context(), anchor(0x01))
	require.NoError(t, err)
	assert.Equal(t, driver.Unknown, code, "an unseen anchor is Unknown, not Invalid")
	assert.Nil(t, hash)
}

func TestStatusByAnchorSurfacesReadFailure(t *testing.T) {
	m := fastManager(&mock.EVMClient{}, &stubState{err: errors.New("node down")}, time.Second)

	_, _, _, err := m.StatusByAnchor(t.Context(), anchor(0x01))
	require.Error(t, err)
}

// --- listeners --------------------------------------------------------------------------------------

// TestAddListenerNotifiesImmediatelyWhenFinal checks the driver contract: a transaction that is
// already final must notify without waiting for a poll.
func TestAddListenerNotifiesImmediatelyWhenFinal(t *testing.T) {
	state := &stubState{hash: []byte("tr-hash"), found: true}
	m := fastManager(&mock.EVMClient{}, state, time.Second)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	listener.wait(t)
	assert.Equal(t, driver.Valid, listener.status)
	assert.Equal(t, []byte("tr-hash"), listener.trHash)
}

// TestAddListenerNotifiesOnceApplied checks the polling path: the listener fires when the anchor
// appears on chain.
func TestAddListenerNotifiesOnceApplied(t *testing.T) {
	state := &stubState{}
	m := fastManager(&mock.EVMClient{}, state, 3*time.Second)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	state.apply([]byte("tr-hash"))

	listener.wait(t)
	assert.Equal(t, driver.Valid, listener.status)
	assert.Equal(t, []byte("tr-hash"), listener.trHash)
}

// ctxRecordingListener records how long the context it is notified with has left.
type ctxRecordingListener struct {
	left chan time.Duration
}

func (l *ctxRecordingListener) OnStatus(ctx context.Context, _ string, _ int, _ string, _ []byte) {
	left := time.Duration(-1) // no deadline
	if d, ok := ctx.Deadline(); ok {
		left = time.Until(d)
	}
	l.left <- left
}

func (l *ctxRecordingListener) OnError(context.Context, string, error) {}

// TestValidFoundLateGetsAFreshContext checks a listener notified Valid near the end of the watch is
// not handed the watch's own context: the ttx listener commits the transaction under it, and with
// only the rest of the window left that commit can run out of time.
func TestValidFoundLateGetsAFreshContext(t *testing.T) {
	state := &stubState{}
	m := fastManager(&mock.EVMClient{}, state, 300*time.Millisecond)
	listener := &ctxRecordingListener{left: make(chan time.Duration, 1)}

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	time.Sleep(250 * time.Millisecond)
	state.apply([]byte("tr-hash"))

	select {
	case left := <-listener.left:
		assert.Equal(t, time.Duration(-1), left, "the listener's context must not carry the watch deadline")
	case <-time.After(5 * time.Second):
		t.Fatal("listener not notified")
	}
}

// TestAddListenerTimeoutIsNotAVerdict checks an anchor still absent at the timeout gets OnError, not
// Invalid. The transaction can still be mined, by its sender or by anyone holding the endorsed delta,
// and an Invalid would have the token layer discard a transfer that lands later.
func TestAddListenerTimeoutIsNotAVerdict(t *testing.T) {
	m := fastManager(&mock.EVMClient{}, &stubState{}, 50*time.Millisecond)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	listener.wait(t)
	listener.mu.Lock()
	defer listener.mu.Unlock()
	assert.True(t, listener.errorCalled)
	assert.False(t, listener.statusCalled, "an absent anchor is never a verdict")
	assert.Contains(t, listener.err.Error(), "timeout")
}

// TestAddListenerPollsImmediatelyBeforeTheFirstTick guards against a watch that only reads at the end
// of each pollInterval: without an immediate poll, an anchor that becomes final before the first tick
// is invisible to observed, and a pollInterval at or above the timeout makes the watch time out
// without ever reading the chain, reporting a connectivity error for a transaction that is already
// final.
func TestAddListenerPollsImmediatelyBeforeTheFirstTick(t *testing.T) {
	state := &stubState{}
	// pollInterval well above timeout: without an immediate poll inside watch, ctx.Done() always wins
	// the race against the first tick, so the anchor is never actually read before the timeout fires.
	m := NewManager(&mock.EVMClient{}, state, client.Address{}, 0, "", time.Second, 50*time.Millisecond)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	// Apply immediately, before the (much later) first tick would ever fire.
	state.apply([]byte("tr-hash"))

	listener.wait(t)
	assert.Equal(t, driver.Valid, listener.status, "an immediate poll must catch the anchor before the timeout")
	assert.Equal(t, []byte("tr-hash"), listener.trHash)
}

// TestListenerNotifiedExactlyOnce checks the exactly-once contract, which matters because the driver
// removes a listener when it fires.
func TestListenerNotifiedExactlyOnce(t *testing.T) {
	state := &stubState{}
	m := fastManager(&mock.EVMClient{}, state, 200*time.Millisecond)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	state.apply([]byte("tr-hash"))
	listener.wait(t)

	// Give the watcher room to (incorrectly) fire again on a later tick or the timeout.
	time.Sleep(300 * time.Millisecond)

	listener.mu.Lock()
	defer listener.mu.Unlock()
	assert.Equal(t, 1, listener.notified, "a listener must be notified exactly once")
}

// TestAddListenerJoinsAnExistingWatch checks a second listener for one anchor joins the watch already
// running: it is accepted, it is notified, and it does not start a second poller.
//
// The manager used to refuse it. That failed the caller outright, and both registration sites in the
// token layer treat the failure as fatal, so a node that owns a transaction (registering through the
// ttx store) and also audits it (registering again through the audit store) had its second Append
// fail and never wrote the audit record. The Fabric driver's listener manager appends listeners for
// exactly this reason.
//
// Not spawning a second watcher, which is what the refusal was really protecting, still holds: watch
// is started only for an anchor that had no entry, so one entry holding both listeners is what "one
// watcher" means here.
func TestAddListenerJoinsAnExistingWatch(t *testing.T) {
	state := &stubState{}
	m := fastManager(&mock.EVMClient{}, state, 5*time.Second)

	owner, auditor := newRecordingListener(), newRecordingListener()
	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", owner))
	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", auditor),
		"a node that both owns and audits one transaction registers for it twice")

	m.mu.Lock()
	waiting, entries := len(m.pending["anchor-1"]), len(m.pending)
	m.mu.Unlock()
	assert.Equal(t, 2, waiting, "both listeners must be waiting on the one anchor")
	assert.Equal(t, 1, entries, "and there must be exactly one watch")

	state.apply([]byte("tr-hash"))
	owner.wait(t)
	auditor.wait(t)

	for name, l := range map[string]*recordingListener{"owner": owner, "auditor": auditor} {
		l.mu.Lock()
		assert.Equal(t, driver.Valid, l.status, "%s must see the transaction as valid", name)
		assert.Equal(t, 1, l.notified, "%s must be notified exactly once", name)
		l.mu.Unlock()
	}
}

func TestAddListenerRejectsNil(t *testing.T) {
	m := fastManager(&mock.EVMClient{}, &stubState{}, time.Second)
	require.Error(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", nil))
}

// TestTransientReadFailureDoesNotResolve checks that a flaky node does not produce a verdict before
// the timeout: the manager keeps polling rather than reporting a status it cannot support.
func TestTransientReadFailureDoesNotResolve(t *testing.T) {
	state := &stubState{err: errors.New("temporarily unavailable")}
	m := fastManager(&mock.EVMClient{}, state, 500*time.Millisecond)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	select {
	case <-listener.done:
		t.Fatal("listener notified before the timeout on a read failure alone")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestPersistentReadFailureReportsErrorNotInvalid is the fix for a real bug: a chain the manager can
// never reach used to resolve as Invalid at the timeout, which the shared ttx listener maps straight
// to a deleted transaction. Nothing was ever actually observed here, so there is no evidence the
// anchor is invalid, only that it could not be checked. That must surface as OnError, not a verdict.
func TestPersistentReadFailureReportsErrorNotInvalid(t *testing.T) {
	state := &stubState{err: errors.New("temporarily unavailable")}
	m := fastManager(&mock.EVMClient{}, state, 100*time.Millisecond)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	listener.wait(t)

	listener.mu.Lock()
	defer listener.mu.Unlock()
	assert.True(t, listener.errorCalled, "an unreachable chain must report OnError, not a verdict")
	assert.False(t, listener.statusCalled, "OnStatus must not fire when nothing was ever observed")
	require.Error(t, listener.err)
}

// TestOneCleanMissThenPersistentFailureReportsAbsence checks a watch that reached the chain at least
// once reports the anchor as absent at the timeout, not as unreachable, and still not as Invalid.
func TestOneCleanMissThenPersistentFailureReportsAbsence(t *testing.T) {
	state := &stubState{}
	m := fastManager(&mock.EVMClient{}, state, 200*time.Millisecond)
	listener := newRecordingListener()

	require.NoError(t, m.AddListener(t.Context(), anchor(0x01), "anchor-1", listener))
	// Let at least one clean poll land (5ms interval) before the chain goes unreachable for the rest
	// of the window.
	time.Sleep(20 * time.Millisecond)
	state.mu.Lock()
	state.err = errors.New("node down")
	state.mu.Unlock()

	listener.wait(t)
	listener.mu.Lock()
	defer listener.mu.Unlock()
	assert.True(t, listener.errorCalled)
	assert.False(t, listener.statusCalled)
	assert.Contains(t, listener.err.Error(), "may still land")
}
