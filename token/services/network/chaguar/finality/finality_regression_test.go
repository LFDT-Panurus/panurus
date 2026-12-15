/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality

import (
	"context"
	"testing"
	"time"

	"github.com/Chaguar/common/api/committerpb"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/finality/queue"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	sdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubQS struct {
	QueryService
	getStateVal  *fdriver.VaultValue
	getStateErr  error
	getStatesErr error
	txStatus     int32
	statuses     map[string]int32
	states       map[sdriver.Namespace]map[sdriver.PKey]fdriver.VaultValue
}

func (s *stubQS) GetState(_ context.Context, _ sdriver.Namespace, _ sdriver.PKey) (*fdriver.VaultValue, error) {
	return s.getStateVal, s.getStateErr
}
func (s *stubQS) GetStates(_ context.Context, _ map[sdriver.Namespace][]sdriver.PKey) (map[sdriver.Namespace]map[sdriver.PKey]fdriver.VaultValue, error) {
	if s.getStatesErr != nil {
		return nil, s.getStatesErr
	}

	return s.states, nil
}
func (s *stubQS) GetTransactionStatus(_ context.Context, _ string) (int32, error) {
	return s.txStatus, nil
}
func (s *stubQS) GetTransactionStatuses(_ context.Context, _ []string) (map[string]int32, error) {
	return s.statuses, nil
}

type stubKT struct {
	KeyTranslator
}

func (stubKT) CreateTokenRequestKey(id string) (string, error) { return "tr:" + id, nil }

type stubCfg struct{}

func (stubCfg) PollInterval() time.Duration { return time.Hour }
func (stubCfg) PollBatchSize() int          { return 10 }
func (stubCfg) PendingTTL() time.Duration   { return time.Hour }

type recordingListener struct {
	called int
	hash   []byte
}

func (r *recordingListener) OnStatus(_ context.Context, _ string, _ int, _ string, hash []byte) {
	r.called++
	r.hash = hash
}

func (r *recordingListener) OnError(_ context.Context, _ string, _ error) {}

type inlineQueue struct{}

func (inlineQueue) Enqueue(e queue.Event) error {
	return e.Process(context.Background())
}

func (inlineQueue) EnqueueBlocking(ctx context.Context, e queue.Event) error {
	return e.Process(ctx)
}

func TestListenerEventAndTxCheck_NilStateDoesNotPanic(t *testing.T) {
	t.Parallel()
	qs := &stubQS{
		getStateVal: nil,
		txStatus:    int32(committerpb.Status_COMMITTED),
	}
	l := &recordingListener{}

	ev := &ListenerEvent{
		QueryService:  qs,
		KeyTranslator: stubKT{},
		Listener:      l,
		TxID:          "tx1",
		Namespace:     "ns1",
		Status:        fdriver.Valid,
	}
	err := ev.process(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, l.called)
	assert.Nil(t, l.hash)

	check := &TxCheck{
		QueryService:  qs,
		KeyTranslator: stubKT{},
		Listener:      l,
		TxID:          "tx1",
		Namespace:     "ns1",
	}
	err = check.Process(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, l.called)
	assert.Nil(t, l.hash)
}

func TestNSListenerManager_ValidTxWithoutTokenRequestHashResolves(t *testing.T) {
	t.Parallel()
	qs := &stubQS{
		statuses: map[string]int32{
			"tx-setup": int32(committerpb.Status_COMMITTED),
		},
		// GetStates succeeds and omits "tr:tx-setup" (e.g. SetupPublicParams tx)
		states: map[sdriver.Namespace]map[sdriver.PKey]fdriver.VaultValue{},
	}
	mgr := NewNSListenerManager(nil, inlineQueue{}, qs, stubKT{}, stubCfg{})
	defer mgr.stop()

	l := &recordingListener{}
	require.NoError(t, mgr.AddFinalityListener("ns1", "tx-setup", l))

	mgr.pollOnce(context.Background())
	assert.Equal(t, 1, l.called)
	assert.Nil(t, l.hash)
}

func TestNSListenerManager_RetriesOnTransientGetStatesError(t *testing.T) {
	t.Parallel()
	qs := &stubQS{
		statuses: map[string]int32{
			"tx1": int32(committerpb.Status_COMMITTED),
		},
		getStatesErr: assert.AnError,
		states:       map[sdriver.Namespace]map[sdriver.PKey]fdriver.VaultValue{},
	}
	mgr := NewNSListenerManager(nil, inlineQueue{}, qs, stubKT{}, stubCfg{})
	defer mgr.stop()

	l := &recordingListener{}
	require.NoError(t, mgr.AddFinalityListener("ns1", "tx1", l))

	// First sweep: GetStates fails -> must NOT notify, must keep pending
	mgr.pollOnce(context.Background())
	assert.Equal(t, 0, l.called)

	// Second sweep: GetStates succeeds with hash -> notifies Valid with the actual hash
	qs.getStatesErr = nil
	qs.states["ns1"] = map[sdriver.PKey]fdriver.VaultValue{
		"tr:tx1": {Raw: []byte("real-hash")},
	}
	mgr.pollOnce(context.Background())
	assert.Equal(t, 1, l.called)
	assert.Equal(t, []byte("real-hash"), l.hash)
}

func TestNSListenerManager_AddAfterStopReturnsErrorAndDoesNotLeak(t *testing.T) {
	t.Parallel()
	mgr := NewNSListenerManager(nil, inlineQueue{}, &stubQS{}, stubKT{}, stubCfg{})
	mgr.stop()

	err := mgr.AddFinalityListener("ns1", "tx-after-stop", &recordingListener{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stopped")

	mgr.mu.Lock()
	pendingCount := len(mgr.pending)
	mgr.mu.Unlock()
	assert.Zero(t, pendingCount)
}

// stop cancels the background poll loop and clears pending waiters.
func (n *NSListenerManager) stop() {
	n.mu.Lock()
	n.stopped = true
	cancel := n.pollStop
	n.pollStop = nil
	clear(n.pending)
	n.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
