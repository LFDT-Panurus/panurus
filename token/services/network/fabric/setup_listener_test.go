/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"context"
	"crypto/sha256"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	drivermock "github.com/LFDT-Panurus/panurus/internal/mock"
	token2 "github.com/LFDT-Panurus/panurus/token"
	tokendriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	translatormock "github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator/mock"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/lookup"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// GHSA-5v9q-94r4-qm8h: the setup listener stores public parameters only after the TMS accepted them.
func TestSetupListenerStoresOnlyAfterSuccessfulUpdate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		updateErr error
		active    []byte
		lookupErr error
		stored    int
	}{
		{name: "update fails", updateErr: errors.New("driver rejected the public parameters"), active: []byte("old"), stored: 0},
		{name: "cleanup fails after adoption", updateErr: errors.New("failed to unload token service"), active: []byte("pp"), stored: 1},
		{name: "active service lookup fails", updateErr: errors.New("update failed"), lookupErr: errors.New("service unavailable"), stored: 0},
		{name: "update succeeds", updateErr: nil, stored: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmsID := token2.TMSID{Network: "n", Channel: "c", Namespace: "ns"}
			tmsProvider := &drivermock.TokenManagerServiceProvider{}
			tmsProvider.UpdateReturns(tc.updateErr)
			ppm := &drivermock.PublicParamsManager{}
			ppm.PublicParamsHashReturns(hashOf(tc.active))
			active := &drivermock.TokenManagerService{}
			active.PublicParamsManagerReturns(ppm)
			tmsProvider.GetTokenManagerServiceReturns(active, tc.lookupErr)
			msp := token2.NewManagementServiceProvider(nil, tmsProvider, &setupNormalizer{}, &setupVaultProvider{}, nil, nil)

			store := &setupTokenStore{}
			storage, err := tokens.NewDBStorage(&setupPublisher{}, &tokendb.StoreService{TokenStore: store}, tmsID)
			require.NoError(t, err)
			svc := tokens.NewService(tmsID, nil, nil, storage, nil)

			l := &setupListener{
				GetTMSProvider: func() *token2.ManagementServiceProvider { return msp },
				GetTokens:      func() (*tokens.Service, error) { return svc, nil },
				TMSID:          tmsID,
			}
			l.OnStatus(context.Background(), "setup", []byte("pp"))

			require.Equal(t, 1, tmsProvider.UpdateCallCount())
			require.Equal(t, tc.stored, store.storeCalls)
			if tc.stored > 0 {
				require.Equal(t, []byte("pp"), store.stored)
			}
			if tc.updateErr == nil {
				require.Zero(t, tmsProvider.GetTokenManagerServiceCallCount())
			}
		})
	}
}

type setupNormalizer struct{}

func (*setupNormalizer) Normalize(opts *token2.ServiceOptions) (*token2.ServiceOptions, error) {
	return opts, nil
}

type setupVaultProvider struct{}

func (*setupVaultProvider) Vault(string, string, string) (tokendriver.Vault, error) {
	return &drivermock.Vault{}, nil
}

type fakeLedger struct {
	driver.Ledger
	results [][][]byte // one GetStates result per call; the last one repeats
	errs    []error
	calls   int
}

func (f *fakeLedger) GetStates(_ context.Context, _ string, _ ...string) ([][]byte, error) {
	i := min(f.calls, len(f.results)-1)
	f.calls++
	var err error
	if f.errs != nil {
		err = f.errs[min(i, len(f.errs)-1)]
	}

	return f.results[i], err
}

type recordingListener struct{ values [][]byte }

func (r *recordingListener) OnStatus(_ context.Context, _ string, v []byte) {
	r.values = append(r.values, v)
}
func (r *recordingListener) OnError(context.Context, string, error) {}

func hashOf(b []byte) []byte {
	d := sha256.Sum256(b)

	return d[:]
}

// GHSA-5v9q-94r4-qm8h: only a value matching the committed setup hash is adopted.
func TestCommittedSetupListener(t *testing.T) {
	genuine, hostile := []byte("genuine"), []byte("hostile")

	for _, tc := range []struct {
		name    string
		ledger  *fakeLedger
		value   []byte
		forward bool
		calls   int
	}{
		{name: "matching hash is forwarded", ledger: &fakeLedger{results: [][][]byte{{hashOf(genuine)}}}, value: genuine, forward: true, calls: 1},
		{name: "mismatching hash is dropped", ledger: &fakeLedger{results: [][][]byte{{hashOf(genuine)}}}, value: hostile, calls: 3},
		{name: "absent hash is dropped", ledger: &fakeLedger{results: [][][]byte{{nil}}}, value: hostile, calls: 3},
		{name: "empty answer is dropped", ledger: &fakeLedger{results: [][][]byte{{}}}, value: hostile, calls: 3},
		{
			name: "read errors recover beyond the budget",
			ledger: &fakeLedger{
				results: [][][]byte{nil, nil, nil, {hashOf(genuine)}},
				errs:    []error{errors.New("peer down"), errors.New("peer down"), errors.New("peer down"), nil},
			},
			value:   genuine,
			forward: true,
			calls:   4,
		},
		{
			name: "mismatch after recovery is dropped",
			ledger: &fakeLedger{
				results: [][][]byte{nil, nil, nil, {hashOf(genuine)}},
				errs:    []error{errors.New("peer down"), errors.New("peer down"), errors.New("peer down"), nil},
			},
			value: hostile,
			calls: 6,
		},
		{name: "lagging peer is waited for", ledger: &fakeLedger{results: [][][]byte{{hashOf([]byte("old"))}, {hashOf(genuine)}}}, value: genuine, forward: true, calls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &recordingListener{}
			l := newCommittedSetupListener(inner, tc.ledger, "ns", "seh")
			l.attempts, l.delay = 3, time.Millisecond

			l.OnStatus(context.Background(), "se", tc.value)
			l.wg.Wait()

			if tc.forward {
				require.Equal(t, [][]byte{tc.value}, inner.values)
			} else {
				require.Empty(t, inner.values)
			}
			require.Equal(t, tc.calls, tc.ledger.calls)
		})
	}
}

type blockingLedger struct {
	driver.Ledger
	release chan struct{}
	hash    []byte
}

func (b *blockingLedger) GetStates(context.Context, string, ...string) ([][]byte, error) {
	<-b.release

	return [][]byte{b.hash}, nil
}

// The verification waits for peers; it must not block the delivery goroutine that calls OnStatus.
func TestCommittedSetupListenerDoesNotBlockDelivery(t *testing.T) {
	inner := &recordingListener{}
	ledger := &blockingLedger{release: make(chan struct{}), hash: hashOf([]byte("pp"))}
	l := newCommittedSetupListener(inner, ledger, "ns", "seh")

	returned := make(chan struct{})
	go func() {
		l.OnStatus(context.Background(), "se", []byte("pp"))
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("OnStatus blocked on the ledger read")
	}
	require.Empty(t, inner.values, "not forwarded before the hash is confirmed")

	close(ledger.release)
	l.wg.Wait()
	require.Equal(t, [][]byte{[]byte("pp")}, inner.values)
}

type setupAction struct{ raw []byte }

func (a setupAction) GetSetupParameters() ([]byte, error) { return a.raw, nil }

// stateLedger serves the committed state recorded by a translator write.
type stateLedger struct {
	driver.Ledger
	state map[string][]byte // namespace + "/" + key
}

func (s *stateLedger) GetStates(_ context.Context, namespace string, keys ...string) ([][]byte, error) {
	out := make([][]byte, len(keys))
	for i, k := range keys {
		out[i] = s.state[namespace+"/"+k]
	}

	return out, nil
}

type fakeProvider struct{ l lookup.Listener }

func (f fakeProvider) GetListener(token2.TMSID) lookup.Listener { return f.l }

// GHSA-5v9q-94r4-qm8h: the key and the namespace that connect registers match what the translator
// writes when public parameters are set, so a genuine update is not rejected by the hash check.
func TestSetupListenerMatchesTranslatorWrites(t *testing.T) {
	const ns = "tns"
	kt := &keys.Translator{}
	raw := []byte("genuine public parameters")

	// What a setup transaction writes, recorded by the real translator.
	rws := &translatormock.RWSet{}
	state := map[string][]byte{}
	rws.SetStateStub = func(namespace, key string, value []byte) error {
		state[namespace+"/"+key] = value

		return nil
	}
	require.NoError(t, translator.New("tx", translator.NewRWSetWrapper(rws, ns, "tx"), kt).Write(context.Background(), setupAction{raw: raw}))

	// What connect registers.
	inner := &recordingListener{}
	n := &Network{keyTranslator: kt, ledger: &stateLedger{state: state}, setupListenerProvider: fakeProvider{inner}}
	key, l, err := n.newSetupListener(ns, token2.TMSID{Network: "n", Channel: "c", Namespace: ns})
	require.NoError(t, err)

	cl := l.(*committedSetupListener)
	cl.attempts, cl.delay = 2, time.Millisecond

	require.Contains(t, state, ns+"/"+key, "the registered key is the one the translator writes the parameters under")

	l.OnStatus(context.Background(), key, state[ns+"/"+key])
	cl.wg.Wait()
	require.Equal(t, [][]byte{raw}, inner.values, "the genuine value passes the committed-hash check")

	// A value the translator did not commit does not.
	l.OnStatus(context.Background(), key, []byte("forged"))
	cl.wg.Wait()
	require.Len(t, inner.values, 1)
}

// valueLedger answers with the hash of the value the test currently holds as committed.
type valueLedger struct {
	driver.Ledger
	committed atomic.Pointer[[]byte]
}

func (v *valueLedger) GetStates(context.Context, string, ...string) ([][]byte, error) {
	return [][]byte{hashOf(*v.committed.Load())}, nil
}

// orderingListener records the order in which OnStatus calls finish. The call for "slow" waits for the gate.
type orderingListener struct {
	gate    chan struct{}
	entered chan struct{}
	mu      sync.Mutex
	done    []string
}

func (o *orderingListener) OnStatus(_ context.Context, _ string, v []byte) {
	if string(v) == "slow" {
		close(o.entered)
		<-o.gate
	}
	o.mu.Lock()
	o.done = append(o.done, string(v))
	o.mu.Unlock()
}
func (o *orderingListener) OnError(context.Context, string, error) {}

// GHSA-5v9q-94r4-qm8h: two verified values reach the TMS in the order the ledger delivered them,
// even if the first one is slow to apply.
func TestCommittedSetupListenerForwardsInOrder(t *testing.T) {
	inner := &orderingListener{gate: make(chan struct{}), entered: make(chan struct{})}
	ledger := &valueLedger{}
	slow, fast := []byte("slow"), []byte("fast")
	ledger.committed.Store(&slow)
	l := newCommittedSetupListener(inner, ledger, "ns", "seh")

	l.OnStatus(context.Background(), "se", slow)
	<-inner.entered
	ledger.committed.Store(&fast)
	l.OnStatus(context.Background(), "se", fast)
	time.Sleep(50 * time.Millisecond) // let the second verification run
	close(inner.gate)
	l.wg.Wait()

	require.Equal(t, []string{"slow", "fast"}, inner.done)
}

// retryLedger holds the second query until a newer value has been verified.
type retryLedger struct {
	driver.Ledger
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
	hash    []byte
}

func (l *retryLedger) GetStates(context.Context, string, ...string) ([][]byte, error) {
	switch l.calls.Add(1) {
	case 1:
		return nil, errors.New("peer unavailable")
	case 2:
		close(l.entered)
		<-l.release

		return nil, errors.New("peer still unavailable")
	default:
		return [][]byte{l.hash}, nil
	}
}

func TestCommittedSetupListenerStopsSupersededRetries(t *testing.T) {
	newer := []byte("newer")
	ledger := &retryLedger{entered: make(chan struct{}), release: make(chan struct{}), hash: hashOf(newer)}
	inner := &recordingListener{}
	l := newCommittedSetupListener(inner, ledger, "ns", "seh")
	l.attempts, l.delay = 1, time.Millisecond

	l.OnStatus(context.Background(), "se", []byte("older"))
	select {
	case <-ledger.entered:
	case <-time.After(5 * time.Second):
		close(ledger.release)
		t.Fatal("verification did not retry after its budget expired")
	}
	l.OnStatus(context.Background(), "se", newer)
	close(ledger.release)
	l.wg.Wait()

	require.Equal(t, int32(3), ledger.calls.Load(), "the older value must not start another retry budget")
	require.Equal(t, [][]byte{newer}, inner.values)
}

// Close cancels in-flight verification and retry loops, and ignores subsequent notifications.
func TestCommittedSetupListenerCloseStopsRetries(t *testing.T) {
	inner := &recordingListener{}
	entered := make(chan struct{}, 1)
	failing := &alwaysFailLedger{entered: entered}
	l := newCommittedSetupListener(inner, failing, "ns", "seh")
	l.attempts, l.delay = 1, 50*time.Millisecond

	l.OnStatus(context.Background(), "se", []byte("pp"))
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("verification did not start")
	}

	l.Close()
	done := make(chan struct{})
	go func() {
		l.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not stop the retry loop")
	}

	// Notifications after Close are ignored.
	callsBefore := failing.calls.Load()
	l.OnStatus(context.Background(), "se", []byte("after-close"))
	l.wg.Wait()
	require.Equal(t, callsBefore, failing.calls.Load())
	require.Empty(t, inner.values)
}

type alwaysFailLedger struct {
	driver.Ledger
	calls   atomic.Int32
	entered chan struct{}
}

func (l *alwaysFailLedger) GetStates(ctx context.Context, _ string, _ ...string) ([][]byte, error) {
	if l.calls.Add(1) == 1 {
		l.entered <- struct{}{}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	return nil, errors.New("peer permanently unavailable")
}

type traceCtxKey struct{}

type ctxCapturingListener struct {
	called      bool
	ctxErr      error
	hasDeadline bool
	traceVal    any
	values      [][]byte
}

func (c *ctxCapturingListener) OnStatus(ctx context.Context, _ string, v []byte) {
	c.called = true
	c.ctxErr = ctx.Err()
	_, c.hasDeadline = ctx.Deadline()
	c.traceVal = ctx.Value(traceCtxKey{})
	c.values = append(c.values, v)
}

func (c *ctxCapturingListener) OnError(context.Context, string, error) {}

// Forwarding passes a context that preserves caller values, is not cancelled when the caller's
// context is cancelled, and does not carry the verification budget's deadline.
func TestCommittedSetupListenerForwardsUnexpiredContext(t *testing.T) {
	genuine := []byte("genuine")
	inner := &ctxCapturingListener{}
	ledger := &fakeLedger{results: [][][]byte{{hashOf(genuine)}}}
	l := newCommittedSetupListener(inner, ledger, "ns", "seh")
	l.attempts, l.delay = 1, time.Millisecond

	callerCtx, cancel := context.WithCancel(context.WithValue(context.Background(), traceCtxKey{}, "trace-id"))
	l.OnStatus(callerCtx, "se", genuine)
	cancel()
	l.wg.Wait()

	require.True(t, inner.called)
	require.Equal(t, [][]byte{genuine}, inner.values)
	require.NoError(t, inner.ctxErr)
	require.False(t, inner.hasDeadline, "forwarded context must not inherit the verification deadline")
	require.Equal(t, "trace-id", inner.traceVal)
}
