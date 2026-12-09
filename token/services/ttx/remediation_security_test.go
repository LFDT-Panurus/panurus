/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"

	"context"
	"encoding/asn1"
	"math"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	endpointmock "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/id"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckActionsMetadataUnchanged_DuplicateNewActionAndReordering(t *testing.T) {
	ex0 := &driver.ActionMetadataEntry{ActionID: 0, TransferMetadata: &driver.TransferMetadata{}}
	new1 := &driver.ActionMetadataEntry{ActionID: 1, TransferMetadata: &driver.TransferMetadata{}}

	existing := &driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{ex0}}

	// Duplicate metadata for newly added action (ActionID >= n) must be rejected.
	dupIncoming := &driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{ex0, new1, new1}}
	err := checkActionsMetadataUnchanged(existing, dupIncoming, 1, 2)
	require.ErrorContains(t, err, "duplicate metadata for action [1]")

	// Reordering existing metadata entry to the end must be rejected.
	reorderedIncoming := &driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{new1, ex0}}
	err = checkActionsMetadataUnchanged(existing, reorderedIncoming, 1, 2)
	require.ErrorContains(t, err, "reorders metadata")

	// Dual-field metadata entry (both IssueMetadata and TransferMetadata set) must be rejected.
	dual := &driver.ActionMetadataEntry{
		ActionID:         0,
		IssueMetadata:    &driver.IssueMetadata{},
		TransferMetadata: &driver.TransferMetadata{},
	}
	_, err = marshalActionMetadata(dual)
	require.ErrorContains(t, err, "sets both issue and transfer metadata")
}

func TestMergeTokenRequest_RejectsPrePopulatedSignatures(t *testing.T) {
	tx := &Transaction{
		Payload: &Payload{
			TokenRequest: token.NewRequest(nil, "anchor-1"),
		},
	}
	incoming := token.NewRequest(nil, "anchor-1")
	incoming.Actions.Signatures = []*driver.RequestSignature{
		{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("bogus")}},
	}

	err := tx.mergeTokenRequest(incoming)
	require.ErrorContains(t, err, "unexpected signatures count")
}

func TestRouteHints_IgnoresEmptyNodeAndIdentity(t *testing.T) {
	var h routeHints
	require.NoError(t, h.Bind(t.Context(), nil, token.Identity("id1")))
	_, ok := h.get(view.Identity("id1"))
	assert.False(t, ok)

	// Subsequent valid binding must succeed (not poisoned by earlier empty node).
	require.NoError(t, h.Bind(t.Context(), token.Identity("nodeA"), token.Identity("id1")))
	node, ok := h.get(view.Identity("id1"))
	require.True(t, ok)
	assert.Equal(t, view.Identity("nodeA"), node)
}

func TestGetRandomBytes_RejectsNegativeLength(t *testing.T) {
	_, err := GetRandomBytes(-1)
	require.ErrorContains(t, err, "invalid random bytes length")
}

func TestWithPollingTimeout_EnforcesFloor(t *testing.T) {
	_, err := CompileOpts(WithPollingTimeout(1 * time.Nanosecond))
	require.ErrorIs(t, err, ErrInvalidInput)

	opts, err := CompileOpts(nil, WithPollingTimeout(50*time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, 50*time.Millisecond, opts.PollingTimeout)
}

func TestCoverNetworkFinality_ClampsToMax(t *testing.T) {
	assert.Equal(t, maxFinalityTimeout, coverNetworkFinality(5*time.Minute, 24*time.Hour))
	assert.Equal(t, maxFinalityTimeout, coverNetworkFinality(5*time.Minute, math.MaxInt64))
}

func TestValidateEndorsedTransaction_RejectsApplicationMetadataTamper(t *testing.T) {
	expected := &Transaction{
		Payload: &Payload{
			ID:           "tx1",
			tmsID:        token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
			TokenRequest: token.NewRequest(nil, "tx1"),
		},
	}
	expected.TokenRequest.SetApplicationMetadata("k", []byte("v1"))

	received := &Transaction{
		Payload: &Payload{
			ID:           "tx1",
			tmsID:        token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
			TokenRequest: token.NewRequest(nil, "tx1"),
		},
	}
	received.TokenRequest.SetApplicationMetadata("k", []byte("tampered"))

	err := validateEndorsedTransaction(expected, received)
	require.ErrorContains(t, err, "application metadata changed")
}

func TestValidateEndorsedTransaction_AllowsEIDFilteredMetadataButRejectsTamper(t *testing.T) {
	newTx := func(outputs []*driver.TransferOutputMetadata) *Transaction {
		req := token.NewRequest(nil, "tx1")
		req.Metadata = &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					TransferMetadata: &driver.TransferMetadata{
						Outputs: outputs,
					},
				},
			},
		}

		return &Transaction{
			Payload: &Payload{
				ID:           "tx1",
				tmsID:        token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
				TokenRequest: req,
			},
		}
	}

	out0 := &driver.TransferOutputMetadata{OutputMetadata: []byte("out0")}
	out1 := &driver.TransferOutputMetadata{OutputMetadata: []byte("out1")}

	// Multi-wallet-per-node: expected filtered to out0, received filtered to out0+out1.
	require.NoError(t, validateEndorsedTransaction(
		newTx([]*driver.TransferOutputMetadata{out0, nil}),
		newTx([]*driver.TransferOutputMetadata{out0, out1}),
	))

	// Swap / CollectActionsView: expected unfiltered (out0+out1), received filtered to out0.
	require.NoError(t, validateEndorsedTransaction(
		newTx([]*driver.TransferOutputMetadata{out0, out1}),
		newTx([]*driver.TransferOutputMetadata{out0, nil}),
	))

	// Mutation of a populated output must still be rejected.
	tampered := &driver.TransferOutputMetadata{OutputMetadata: []byte("tampered")}
	err := validateEndorsedTransaction(
		newTx([]*driver.TransferOutputMetadata{out0, nil}),
		newTx([]*driver.TransferOutputMetadata{tampered, out1}),
	)
	require.ErrorContains(t, err, "action metadata changed")
}

func TestValidateCompositeRecipientData_RejectsEmptyNodeAndDuplicates(t *testing.T) {
	idA := token.Identity("idA")
	idB := token.Identity("idB")

	err := validateCompositeRecipientData(
		[]token.Identity{idA, idB},
		[][]byte{[]byte("a"), []byte("b")},
		[]view.Identity{nil, view.Identity("nodeB")},
		[]token.Identity{idA, idB},
		idA,
	)
	require.ErrorContains(t, err, "empty node identity")

	err = validateCompositeRecipientData(
		[]token.Identity{idA, idA},
		[][]byte{[]byte("a"), []byte("a")},
		[]view.Identity{view.Identity("nodeA"), view.Identity("nodeB")},
		[]token.Identity{idA, idA},
		idA,
	)
	require.ErrorContains(t, err, "duplicate component identity")
}

func TestRequestRecipientIdentityView_RejectsZeroRecipients(t *testing.T) {
	v := &RequestRecipientIdentityView{}
	_, err := v.Call(nil)
	require.ErrorContains(t, err, "at least one recipient is required")
}

func TestUnmarshal_RejectsNilPayload(t *testing.T) {
	require.ErrorContains(t, unmarshal(nil, nil, nil), "payload or token request is nil")
	require.ErrorContains(t, unmarshal(nil, &Payload{}, nil), "payload or token request is nil")
}

func TestNewAuditor_RejectsNilWallet(t *testing.T) {
	_, err := NewAuditor(nil, nil)
	require.ErrorContains(t, err, "auditor wallet is nil")
}

func TestNewOwner_NilBackendReturnsNil(t *testing.T) {
	assert.Nil(t, NewOwner(nil, nil))
}

func TestAcceptView_RejectsEmptyFromRaw(t *testing.T) {
	v := NewAcceptView(&Transaction{
		Payload: &Payload{TokenRequest: token.NewRequest(nil, "tx1")},
	})
	_, err := v.Call(nil)
	require.ErrorIs(t, err, ErrInvalidInput)
}

type stubExternalStream struct {
	msgs   []*StreamExternalWalletMsg
	idx    int
	closed atomic.Bool
}

func (f *stubExternalStream) Send(any) error { return nil }

func (f *stubExternalStream) Close() error {
	f.closed.Store(true)

	return nil
}

func (f *stubExternalStream) Recv(m any) error {
	if f.idx >= len(f.msgs) {
		return errors.New("eof")
	}
	dst := m.(*StreamExternalWalletMsg)
	*dst = *f.msgs[f.idx]
	f.idx++

	return nil
}

func TestStreamExternalWalletSignerClient_RejectsUnknownMsgType(t *testing.T) {
	st := &stubExternalStream{msgs: []*StreamExternalWalletMsg{{Type: 999}}}
	client := NewStreamExternalWalletSignerClientWithTimeout(nil, st, time.Second)
	err := client.Respond()
	require.ErrorContains(t, err, "unexpected external wallet message type [999]")
}

func TestStreamExternalWalletSignerClient_DoesNotCloseStreamOnNormalDone(t *testing.T) {
	st := &stubExternalStream{msgs: []*StreamExternalWalletMsg{{Type: Done}}}
	client := NewStreamExternalWalletSignerClientWithTimeout(nil, st, time.Second)
	require.NoError(t, client.Respond())
	assert.False(t, st.closed.Load(), "stream must remain open after Done so caller can read stream.Result()")
}

func TestAddPartyToDistributionList_DoesNotMergeUnprovenHintEID(t *testing.T) {
	longTerm := view.Identity("mallory-lt")
	c := newDistributionListTestContext(t, longTerm)
	c.eIDs["victim-eph"] = "victim-eid"

	// Endpoint service only knows mallory-lt, NOT victim-eph, so victim-eph is unproven.
	bindings := &endpointmock.BindingStore{}
	bindings.GetLongTermCalls(func(_ context.Context, id view.Identity) (view.Identity, error) {
		if id.Equal(longTerm) {
			return longTerm, nil
		}

		return nil, errors.New("not found")
	})
	es, err := endpoint.NewService(bindings)
	require.NoError(t, err)
	_, err = es.AddResolver("remote-node", "", "", nil, nil, longTerm)
	require.NoError(t, err)
	c.ctx.getService = func(v any) (any, error) {
		rt, ok := v.(reflect.Type)
		if !ok {
			return nil, errors.Errorf("unexpected service request [%T]", v)
		}
		switch rt.String() {
		case "*endpoint.Service":
			return es, nil
		case "*id.Provider":
			return &id.Provider{}, nil
		default:
			return nil, errors.Errorf("unexpected service request [%s]", rt.String())
		}
	}

	// Record an unproven routing hint claiming victim-eph belongs to mallory-lt.
	require.NoError(t, c.view.tx.hints.Bind(t.Context(), token.Identity(longTerm), token.Identity("victim-eph")))
	_, proven := c.view.routeWithProof(c.ctx, view.Identity("victim-eph"))
	require.False(t, proven, "victim-eph must be routed only via unproven hint")

	list := []distributionListEntry{
		{IsMe: false, LongTerm: longTerm, ID: view.Identity("mallory-eph"), EIDs: []string{"mallory-eid"}},
	}
	list, err = c.view.addPartyToDistributionList(c.ctx, view.Identity("victim-eph"), collections.NewSet[string](), c.auditInfos, list)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, []string{"mallory-eid"}, list[0].EIDs, "unproven hint must not merge victim EID into Mallory's entry")
}

type stubOrphanDB struct {
	status dbdriver.TxStatus
	ready  chan chan db.TransactionStatusEvent
}

func (s *stubOrphanDB) AddStatusListener(_ string, ch chan db.TransactionStatusEvent) {
	if s.ready != nil {
		s.ready <- ch
	}
}
func (s *stubOrphanDB) DeleteStatusListener(string, chan db.TransactionStatusEvent) {}
func (s *stubOrphanDB) GetStatus(context.Context, string) (dbdriver.TxStatus, error) {
	return s.status, nil
}
func (s *stubOrphanDB) GetStatuses(context.Context, []string) (map[string]dbdriver.TxStatus, error) {
	return nil, nil
}
func (s *stubOrphanDB) ListenerTxIDs() []string                                         { return nil }
func (s *stubOrphanDB) NotifyStatus(context.Context, string, dbdriver.TxStatus, string) {}

func TestDBFinality_OrphanIsTerminalAndPendingEventIgnored(t *testing.T) {
	fv := &finalityView{pollingTimeout: time.Hour}

	// Orphan on initial GetStatus returns ErrFinalityInvalidTransaction immediately.
	err := fv.dbFinality(t.Context(), "tx-orphan", &stubOrphanDB{status: dbdriver.Orphan})
	require.ErrorIs(t, err, ErrFinalityInvalidTransaction)

	// Non-terminal Pending event on dbChannel is ignored until Confirmed arrives.
	sdb := &stubOrphanDB{status: dbdriver.Pending, ready: make(chan chan db.TransactionStatusEvent, 1)}
	done := make(chan error, 1)
	go func() {
		done <- fv.dbFinality(t.Context(), "tx-pending", sdb)
	}()
	ch := <-sdb.ready
	ch <- db.TransactionStatusEvent{TxID: "tx-pending", ValidationCode: dbdriver.Pending}
	ch <- db.TransactionStatusEvent{TxID: "tx-pending", ValidationCode: dbdriver.Confirmed}
	require.NoError(t, <-done)
}

func TestUnmarshal_EmptyEnvelopeLeavesEnvelopeNil(t *testing.T) {
	raw, err := asn1.Marshal(TransactionSer{
		ID:        "tx-no-env",
		Network:   "net",
		Channel:   "ch",
		Namespace: "ns",
	})
	require.NoError(t, err)

	p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, "")}
	called := false
	err = unmarshal(func(string, string) (dep.Network, error) {
		called = true

		return nil, errors.New("should not be called when Envelope is empty")
	}, p, raw)
	require.NoError(t, err)
	assert.False(t, called)
	assert.Nil(t, p.Envelope)
}

type stubErrStatusDB struct {
	stubOrphanDB
	err error
}

func (s *stubErrStatusDB) GetStatus(context.Context, string) (dbdriver.TxStatus, error) {
	return s.status, s.err
}

func TestCheckTransactionKnown_PropagatesSingleDBError(t *testing.T) {
	okDB := &stubErrStatusDB{status: dbdriver.Pending}
	errDB := &stubErrStatusDB{err: errors.New("audit db unavailable")}

	_, _, err := checkTransactionKnown(t.Context(), "tx-1", okDB, errDB)
	require.ErrorContains(t, err, "audit db unavailable")

	_, _, err = checkTransactionKnown(t.Context(), "tx-1", errDB, okDB)
	require.ErrorContains(t, err, "audit db unavailable")
}

func TestNewFinalityWithOpts_ClampsDirectPollingTimeout(t *testing.T) {
	fv := NewFinalityWithOpts(func(o *TxOptions) error {
		o.PollingTimeout = time.Nanosecond

		return nil
	})
	assert.Equal(t, minPollingTimeout, fv.pollingTimeout)
}

func TestStoreTransactionRecords_AndAuditApproveView_NilGuards(t *testing.T) {
	require.ErrorIs(t, StoreTransactionRecords(nil, nil), ErrStorage)
	require.ErrorIs(t, StoreTransactionRecords(nil, &Transaction{}), ErrStorage)

	_, err := NewAuditApproveView(nil, nil).Call(nil)
	require.ErrorIs(t, err, ErrInvalidInput)
}

func TestRequestWithdrawalAndUpgrade_NilSignerInMapRejected(t *testing.T) {
	vctx := withViewContext(nil, t.Context())
	wView := &RequestWithdrawalView{
		Wallet:         "alice",
		ExternalWallet: true,
		Signers:        map[string]ExternalWalletSigner{"alice": nil},
	}
	_, err := wView.Call(vctx)
	require.ErrorContains(t, err, "no signer for wallet [alice]")

	uView := &UpgradeTokensInitiatorView{
		Wallet:        "alice",
		RecipientData: &RecipientData{Identity: []byte("id")},
		Signers:       map[string]ExternalWalletSigner{"alice": nil},
	}
	_, err = uView.Call(vctx)
	require.ErrorContains(t, err, "no signer for wallet [alice]")
}

func TestStreamExternalWalletSignerClient_RejectsEmptyRequest(t *testing.T) {
	c := &StreamExternalWalletSignerClient{}
	_, err := c.sign(nil)
	require.ErrorContains(t, err, "empty")
	_, err = c.sign(&StreamExternalWalletSignRequest{Party: view.Identity("p"), Message: nil})
	require.ErrorContains(t, err, "empty")
	_, err = c.sign(&StreamExternalWalletSignRequest{Party: view.Identity("p"), Message: []byte("m")})
	require.ErrorContains(t, err, "signer provider is nil")
}

func TestRequestCompositeIdentity_RejectsSharedRecipientData(t *testing.T) {
	rd := &RecipientData{Identity: []byte("shared")}
	_, err := RequestMultisigIdentity(nil, []view.Identity{[]byte("a"), []byte("b")}, WithRecipientData(rd))
	require.ErrorIs(t, err, ErrInvalidInput)

	_, err = RequestPolicyIdentity(nil, "$0 AND $1", []view.Identity{[]byte("a"), []byte("b")}, WithRecipientData(rd))
	require.ErrorIs(t, err, ErrInvalidInput)
}

func TestUnwrapDistributionIDs_RespectsPolicySigners(t *testing.T) {
	alice, err := identity.WrapWithType(identity.Type(1), []byte("alice"))
	require.NoError(t, err)
	bob, err := identity.WrapWithType(identity.Type(1), []byte("bob"))
	require.NoError(t, err)
	polID, err := boolpolicy.WrapPolicyIdentity("$0 OR $1", alice, bob)
	require.NoError(t, err)

	v := &CollectEndorsementsView{
		Opts: &EndorsementsOpts{PolicySigners: []token.Identity{alice}},
	}
	// For senders (filterPolicySigners=true), only PolicySigners are expanded.
	unwrapped, err := v.unwrapDistributionIDs(t.Context(), []view.Identity{view.Identity(polID)}, true)
	require.NoError(t, err)
	require.Len(t, unwrapped, 1)
	assert.Equal(t, view.Identity(alice), unwrapped[0])

	// For output receivers (filterPolicySigners=false), all policy co-owners are retained.
	unwrappedAll, err := v.unwrapDistributionIDs(t.Context(), []view.Identity{view.Identity(polID)}, false)
	require.NoError(t, err)
	require.Len(t, unwrappedAll, 2)
	assert.Equal(t, []view.Identity{view.Identity(alice), view.Identity(bob)}, unwrappedAll)
}

func TestCachedMetricsProvider_KeysByNamespaceSubsystemAndName(t *testing.T) {
	p := newCachedMetricsProvider(&disabled.Provider{}).(*cachedMetricsProvider)
	_ = p.NewCounter(metrics.CounterOpts{Namespace: "ns1", Subsystem: "sub", Name: "hits"})
	_ = p.NewCounter(metrics.CounterOpts{Namespace: "ns2", Subsystem: "sub", Name: "hits"})
	assert.Len(t, p.counters, 2)
}
