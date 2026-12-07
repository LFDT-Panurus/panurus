/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"encoding/json"
	"math/big"
	"reflect"
	"sync"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	drivermock "github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	x509id "github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	x509crypto "github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	sessionmock "github.com/LFDT-Panurus/panurus/token/services/utils/session/mock"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	epmock "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------------------------
// scenario: in a collect-actions (swap) flow, the counterparty appends to its reply a transfer that
// spends one of the initiator's own tokens, or an issue under the initiator's issuer identity.
// The initiator's CollectEndorsementsView signs it with the initiator's owner (or issuer) key,
// and the ledger validator and translator accept the request.
//
// Real code: collectActionsView.collectRemote (message exchange, Request.IsValid, merge,
// bindNewActions with the FSC endpoint service), the checks of the reference SwapInitiatorView
// (tx.IsValid, output sums by recipient), CollectEndorsementsView.Call (tryLocalSignature with a
// real x509 signer), the driver services, the ledger validator and the RWSet translator.
// Mocks: only plumbing (view context, session transport, wallet lookups, endpoint binding store).
// Uses collectactions_swap_harness_test.go and the test hooks in collectactions_swap_export_test.go.
// ---------------------------------------------------------------------------------------------

const swapAnchor = "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"

// viewCtx names the embedded interface so that it does not clash with the Context method.
type viewCtx = view.Context

// swapViewContext is Alice's view context: it serves the endpoint service, ttx metrics and the
// session to Bob's node.
type swapViewContext struct {
	viewCtx
	ctx      context.Context //nolint:containedctx // a test double of view.Context, which returns it
	es       *endpoint.Service
	metrics  *ttx.Metrics
	sessions func(party view.Identity) (view.Session, error)
}

func (c *swapViewContext) Context() context.Context { return c.ctx }
func (c *swapViewContext) Initiator() view.View     { return nil }
func (c *swapViewContext) GetSession(_ view.View, party view.Identity, _ ...view.View) (view.Session, error) {
	return c.sessions(party)
}

func (c *swapViewContext) GetService(v any) (any, error) {
	rt, ok := v.(reflect.Type)
	if !ok {
		return nil, errors.Errorf("unexpected service request [%T]", v)
	}
	switch rt {
	case reflect.TypeFor[*endpoint.Service]():
		return c.es, nil
	case reflect.TypeFor[*ttx.Metrics]():
		return c.metrics, nil
	}

	return nil, errors.Errorf("service [%s] not available in test", rt)
}

// addResolver calls endpoint.Service.AddResolver across FSC versions: v0.31.0 takes an
// organization argument after the domain, v0.29.2 (used by panurus v0.29.0) does not.
func addResolver(t *testing.T, es *endpoint.Service, name string, addresses map[string]string, id view.Identity) {
	t.Helper()
	m := reflect.ValueOf(es).MethodByName("AddResolver")
	var args []reflect.Value
	switch m.Type().NumIn() {
	case 6:
		args = []reflect.Value{reflect.ValueOf(name), reflect.ValueOf(""), reflect.ValueOf(""), reflect.ValueOf(addresses), reflect.ValueOf([]string(nil)), reflect.ValueOf([]byte(id))}
	case 5:
		args = []reflect.Value{reflect.ValueOf(name), reflect.ValueOf(""), reflect.ValueOf(addresses), reflect.ValueOf([]string(nil)), reflect.ValueOf([]byte(id))}
	default:
		t.Fatalf("unexpected AddResolver arity %d", m.Type().NumIn())
	}
	out := m.Call(args)
	if errV := out[len(out)-1]; !errV.IsNil() {
		require.NoError(t, errV.Interface().(error))
	}
}

func swapEnvelope(t *testing.T, msgType string, body any) []byte {
	t.Helper()
	env, err := jsession.WrapEnvelope(body, msgType)
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	return raw
}

func swapUnwrap(t *testing.T, wire []byte) (string, json.RawMessage) {
	t.Helper()
	var env jsession.Envelope
	require.NoError(t, json.Unmarshal(wire, &env))

	return env.Type, env.Body
}

// deriveX509AuditInfo computes x509 audit info from the public certificate alone.
func deriveX509AuditInfo(t *testing.T, id token.Identity) []byte {
	t.Helper()
	ti, err := identity.UnmarshalTypedIdentity(id)
	require.NoError(t, err)
	eid, err := x509crypto.GetEnrollmentID(ti.Identity)
	require.NoError(t, err)
	rh, err := x509crypto.GetRevocationHandle(ti.Identity)
	require.NoError(t, err)
	raw, err := (&x509id.AuditInfo{EID: eid, RH: rh}).Bytes()
	require.NoError(t, err)

	return raw
}

// swapScenario holds a swap between Alice (initiator) and a malicious Bob, over the fabtoken driver.
type swapScenario struct {
	drv                               *swapDrv
	alice, aliceIssuer, bob, bobFresh *swapParty
	ledger                            *memRWSet
	idA, idB, idT                     *token2.ID
	tx                                *ttx.Transaction
	vctx                              *swapViewContext
	bs                                *epmock.BindingStore
	aliceOwnerSigner, aliceIssSigner  *countingSigner
	aliceIP                           *drivermock.IdentityProvider
	received                          []string
}

// signedCount returns how many times cs signed.
func (s *swapScenario) signedCount(cs *countingSigner) int {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	return len(cs.signed)
}

// newSwapSwap sets up the ledger, Alice's node, and Bob's node. Bob replies to the collect-actions
// request with the requested leg and then whatever extra appends.
func newSwapSwap(t *testing.T, drv *swapDrv, extra func(t *testing.T, s *swapScenario, req *token.Request, bob *swapNode)) *swapScenario {
	t.Helper()
	s := &swapScenario{
		drv:   drv,
		alice: newSwapParty(t, "alice"), aliceIssuer: newSwapParty(t, "alice-issuer"),
		bob: newSwapParty(t, "bob"), bobFresh: newSwapParty(t, "bob-fresh"),
	}
	auditInfos := map[string][]byte{}
	for _, p := range []*swapParty{s.alice, s.aliceIssuer, s.bob, s.bobFresh} {
		auditInfos[p.id.UniqueID()] = p.auditInfo
	}

	drv.init(t, s.aliceIssuer.id) // Alice's node is also an issuer (used by the issuer variant)

	// ---- the ledger before the swap ----
	s.ledger = &memRWSet{state: map[string][]byte{}}
	s.idA = &token2.ID{TxId: "00aa00aa00aa00aa00aa00aa00aa00aa00aa00aa00aa00aa00aa00aa00aa00aa", Index: 0} // Alice, 10 USD (her swap leg)
	s.idB = &token2.ID{TxId: "00bb00bb00bb00bb00bb00bb00bb00bb00bb00bb00bb00bb00bb00bb00bb00bb", Index: 0} // Bob, 20 EUR (his swap leg)
	s.idT = &token2.ID{TxId: "00cc00cc00cc00cc00cc00cc00cc00cc00cc00cc00cc00cc00cc00cc00cc00cc", Index: 1} // T: Alice, 100 USD, not in the swap
	drv.putToken(t, s.ledger, s.idA, s.alice.id, "USD", 10)
	drv.putToken(t, s.ledger, s.idB, s.bob.id, "EUR", 20)
	drv.putToken(t, s.ledger, s.idT, s.alice.id, "USD", 100)

	// ---- Alice's node: holds Alice's owner key and her issuer key ----
	s.aliceOwnerSigner = &countingSigner{Signer: s.alice.signer}
	s.aliceIssSigner = &countingSigner{Signer: s.aliceIssuer.signer}
	aliceIP := &drivermock.IdentityProvider{}
	s.aliceIP = aliceIP
	aliceIP.GetSignerStub = func(_ context.Context, id driver.Identity) (driver.Signer, error) {
		switch {
		case id.Equal(s.alice.id):
			return s.aliceOwnerSigner, nil
		case id.Equal(s.aliceIssuer.id):
			return s.aliceIssSigner, nil
		}

		return nil, errors.Errorf("no local signer for [%s]", id)
	}
	aliceWS := &drivermock.WalletService{}
	aliceWS.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
		if ai, ok := auditInfos[id.UniqueID()]; ok {
			return ai, nil
		}

		return nil, errors.New("unknown")
	}
	aliceWS.WalletStub = func(_ context.Context, id driver.Identity) driver.Wallet {
		if id.Equal(s.alice.id) || id.Equal(s.aliceIssuer.id) {
			return &drivermock.OwnerWallet{}
		}

		return nil
	}
	aliceWS.OwnerWalletReturns(nil, errors.New("no external wallet signer configured"))
	// Alice's node knows the openings of her tokens (A and T)
	aliceNode := drv.newNode(t, aliceWS, aliceIP, s.ledger, []*token2.ID{s.idA, s.idT})
	aliceMS := aliceNode.ms
	aliceTTX := &swapTTXTMS{ms: aliceMS, ss: token.NewSignatureService(aliceNode.des, aliceIP), wm: token.NewWalletManager(aliceWS)}

	tmsID := token.TMSID{Network: "swapnet", Channel: "swapch", Namespace: swapNS}
	s.tx = ttx.SwapNewTransaction(tmsID, swapAnchor, token.NewRequest(aliceMS, swapAnchor), aliceTTX, swapGetNetwork)
	// Alice adds her leg: 10 USD to Bob over her selected token idA (tx.Transfer equivalent).
	aliceNode.transfer(t, s.tx.TokenRequest, []*token2.ID{s.idA}, []*token2.Token{{Owner: s.bob.id, Type: "USD", Quantity: "0xa"}})

	// ---- Bob's node (malicious) ----
	bobWS := &drivermock.WalletService{}
	bobWS.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
		switch {
		case id.Equal(s.bob.id):
			return s.bob.auditInfo, nil
		case id.Equal(s.bobFresh.id):
			return s.bobFresh.auditInfo, nil
		}
		// anyone else (Alice, Alice's issuer): x509 audit info derived from the public certificate
		return deriveX509AuditInfo(t, id), nil
	}
	require.Equal(t, s.alice.auditInfo, deriveX509AuditInfo(t, s.alice.id), "x509 audit info is derivable from the certificate")
	// Bob holds no issuer key. The zkatdlog IssueService asks for an issuer wallet only to
	// serialize the issuer identity; this keyless one fails if anything tries to sign with it.
	noKey := &drivermock.Signer{}
	noKey.SignReturns(nil, errors.New("bob holds no issuer key"))
	iw := &drivermock.IssuerWallet{}
	iw.GetSignerReturns(noKey, nil)
	bobWS.IssuerWalletReturns(iw, nil)
	// Bob's node knows the openings of his token B and of T, which he paid to Alice earlier
	// (for fabtoken the ledger is cleartext, so anyone with ledger read access does)
	bobNode := drv.newNode(t, bobWS, &drivermock.IdentityProvider{}, s.ledger, []*token2.ID{s.idB, s.idT})
	bobMS := bobNode.ms

	bobNodeID := view.Identity("bob-node")
	var bobMu sync.Mutex
	var aliceTxRaw []byte
	ch := make(chan *view.Message, 8)
	bobSession := &sessionmock.Session{}
	bobSession.InfoReturns(view.SessionInfo{ID: "alice-bob-session"})
	bobSession.ReceiveReturns(ch)
	bobSession.SendStub = func(_ context.Context, wire []byte) error {
		bobMu.Lock()
		defer bobMu.Unlock()
		typ, body := swapUnwrap(t, wire)
		s.received = append(s.received, typ)
		switch typ {
		case ttx.TypeTransaction:
			var p ttx.TransactionPayload
			require.NoError(t, json.Unmarshal(body, &p))
			aliceTxRaw = p.Raw
		case ttx.TypeActionTransfer:
			var at ttx.ActionTransfer
			require.NoError(t, json.Unmarshal(body, &at))
			// Bob deserializes what Alice sent, adds the requested leg, then the extra action(s).
			p, err := ttx.SwapUnmarshal(swapGetNetwork, aliceTxRaw)
			require.NoError(t, err)
			p.TokenRequest.SetTokenService(bobMS)
			// the requested leg: 20 EUR from Bob to Alice
			bobNode.transfer(t, p.TokenRequest, []*token2.ID{s.idB}, []*token2.Token{{Owner: token.Identity(at.Recipient), Type: at.Type, Quantity: "0x14"}})
			extra(t, s, p.TokenRequest, bobNode)
			raw, err := ttx.SwapMarshal(t.Context(), p)
			require.NoError(t, err)
			ch <- &view.Message{Payload: swapEnvelope(t, ttx.TypeTransactionResponse, &ttx.TransactionPayload{Raw: raw})}
		case ttx.TypeSignatureRequest:
			// Bob signs for his own identity (he is the attacker).
			var sr ttx.SignatureRequest
			require.NoError(t, json.Unmarshal(body, &sr))
			p, err := ttx.SwapUnmarshal(swapGetNetwork, sr.TX)
			require.NoError(t, err)
			msg, err := p.TokenRequest.MarshalToSign()
			require.NoError(t, err)
			sigma, err := s.bob.signer.Sign(msg)
			require.NoError(t, err)
			ch <- &view.Message{Payload: swapEnvelope(t, ttx.TypeSignature, &ttx.SignaturePayload{Signature: sigma})}
		}

		return nil
	}

	// a stateful binding store, like FSC's sql binding store: Bob's recipient identity is bound
	// to his node by the recipient exchange that precedes the swap
	var bindMu sync.Mutex
	bindings := map[string]view.Identity{view.Identity(s.bob.id).UniqueID(): bobNodeID}
	s.bs = &epmock.BindingStore{}
	s.bs.PutBindingsStub = func(_ context.Context, lt view.Identity, eph ...view.Identity) error {
		bindMu.Lock()
		defer bindMu.Unlock()
		for _, e := range eph {
			if _, ok := bindings[e.UniqueID()]; !ok {
				bindings[e.UniqueID()] = lt
			}
		}

		return nil
	}
	s.bs.GetLongTermStub = func(_ context.Context, id view.Identity) (view.Identity, error) {
		bindMu.Lock()
		defer bindMu.Unlock()

		return bindings[id.UniqueID()], nil
	}
	es, err := endpoint.NewService(s.bs)
	require.NoError(t, err)
	addResolver(t, es, "bob", map[string]string{"P2P": "localhost:1"}, bobNodeID)
	s.vctx = &swapViewContext{
		ctx: t.Context(), es: es, metrics: ttx.NewMetrics(&disabled.Provider{}),
		sessions: func(party view.Identity) (view.Session, error) {
			if party.Equal(view.Identity(s.bob.id)) {
				return bobSession, nil
			}

			return nil, errors.Errorf("no session to [%s]", party)
		},
	}

	return s
}

// outcome of running Alice's side of the swap.
type swapOutcome struct {
	stoppedAt string // "" if the whole chain ran
	err       error  // why the step in stoppedAt refused
	ledger    *memRWSet
}

// run executes Alice's side: collectRemote, the reference swap checks, CollectEndorsementsView,
// the fabtoken validator and the RWSet translator. It stops at the first step that refuses.
func (s *swapScenario) run(t *testing.T) *swapOutcome {
	t.Helper()
	ctx := t.Context()
	tx := s.tx

	// Step 1: collectActionsView.collectRemote (what NewCollectActionsView(...).Call runs for a remote From)
	requested := &ttx.ActionTransfer{From: view.Identity(s.bob.id), Type: "EUR", Amount: 20, Recipient: view.Identity(s.alice.id)}
	if err := ttx.CollectRemoteForSwap(tx, s.vctx, requested); err != nil {
		t.Logf("STEP1 collectRemote rejected Bob's reply (correct behaviour): %v", err)

		return &swapOutcome{ledger: s.ledger, stoppedAt: "collectRemote", err: err}
	}
	t.Logf("STEP1 [alice] messages exchanged with Bob: %v", s.received)
	t.Logf("STEP1 [alice] collectRemote accepted Bob's reply: request has %d actions (issues=%d transfers=%d)",
		len(tx.TokenRequest.Actions.Actions), len(tx.TokenRequest.Actions.GetIssues()), len(tx.TokenRequest.Actions.GetTransfers()))
	for i := range s.bs.PutBindingsCallCount() {
		_, lt, eph := s.bs.PutBindingsArgsForCall(i)
		for _, e := range eph {
			t.Logf("STEP1 [alice] bindNewActions bound [%s] -> [%s] (alice? %v)", e, lt, e.Equal(view.Identity(s.alice.id)))
		}
	}

	// Step 2: the checks the reference SwapInitiatorView runs before CollectEndorsementsView
	require.NoError(t, tx.IsValid(ctx), "tx.IsValid")
	outputs, err := tx.Outputs(ctx)
	require.NoError(t, err)
	toBob := outputs.ByRecipient(s.bob.id).ByType("USD")
	toAlice := outputs.ByRecipient(s.alice.id).ByType("EUR")
	refPass := toBob.Sum().Cmp(big.NewInt(10)) == 0 && toBob.Count() == toBob.ByType("USD").Count() &&
		toAlice.Sum().Cmp(big.NewInt(20)) == 0 && toAlice.Count() == toAlice.ByType("EUR").Count()
	t.Logf("STEP2 [alice] tx.IsValid ok; reference swap checks: USD to bob=%s (want 10), EUR to alice=%s (want 20) -> pass=%v",
		toBob.Sum(), toAlice.Sum(), refPass)
	for _, o := range outputs.Outputs() {
		t.Logf("STEP2 [alice] output action=%d idx=%d %s %s owner=%s", o.ActionIndex, o.Index, o.Quantity.Decimal(), o.Type, o.Owner)
	}
	ins, err := tx.Inputs(ctx)
	require.NoError(t, err)
	for _, in := range ins.Inputs() {
		t.Logf("STEP2 [alice] input action=%d id=%s owner-is-alice=%v", in.ActionIndex, in.Id, in.Owner.Equal(s.alice.id))
	}
	if !refPass {
		t.Logf("STEP2 the reference swap checks would stop here")

		return &swapOutcome{ledger: s.ledger, stoppedAt: "reference-checks"}
	}

	// Step 3: CollectEndorsementsView.Call. Auditing, network approval and distribution are skipped:
	// the PP name no auditor, approval is the endorsement by the network, distribution is delivery.
	if _, err := ttx.NewCollectEndorsementsView(tx, ttx.WithSkipAuditing(), ttx.WithSkipApproval(), ttx.WithSkipDistributeEnv()).Call(s.vctx); err != nil {
		t.Logf("STEP3 CollectEndorsementsView refused (correct behaviour): %v", err)

		return &swapOutcome{ledger: s.ledger, stoppedAt: "CollectEndorsementsView", err: err}
	}
	toSign, err := tx.TokenRequest.MarshalToSign()
	require.NoError(t, err)
	for name, cs := range map[string]*countingSigner{"alice-owner": s.aliceOwnerSigner, "alice-issuer": s.aliceIssSigner} {
		cs.mu.Lock()
		n := len(cs.signed)
		last := n > 0 && string(cs.signed[n-1]) == string(toSign)
		cs.mu.Unlock()
		t.Logf("STEP3 [alice] key %s signed %d time(s); last signature covers the merged request: %v", name, n, last)
	}
	for _, sig := range tx.TokenRequest.Actions.Signatures {
		if sig.Action != nil {
			t.Logf("STEP3 [alice] request signature for action %d: %d bytes", sig.Action.ActionID, len(sig.Action.Signature))
		}
	}

	// Step 4: the fabtoken ledger validator over the request Alice submits
	raw, err := tx.TokenRequest.RequestToBytes()
	require.NoError(t, err)
	validated, err := s.drv.validate(ctx, swapAnchor, raw)
	t.Logf("STEP4 [validator] %s VerifyTokenRequestFromRaw: err=%v, actions=%d", s.drv.name, err, len(validated))
	if err != nil {
		return &swapOutcome{ledger: s.ledger, stoppedAt: "validator"}
	}

	// Step 5: Fabric RWSet translator: input existence check, spend, new outputs
	tr := translator.New(swapAnchor, translator.NewRWSetWrapper(s.ledger, swapNS, swapAnchor), &keys.Translator{})
	for i, a := range validated {
		if err := tr.Write(ctx, a); err != nil {
			t.Logf("STEP5 [translator] action %d: %v", i, err)

			return &swapOutcome{ledger: s.ledger, stoppedAt: "translator"}
		}
	}
	t.Logf("STEP5 [translator] all %d actions written", len(validated))

	return &swapOutcome{ledger: s.ledger}
}

// ---------------------------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------------------------

// runTheft: Bob appends a transfer that spends T, a 100 USD token Alice owns and never selected,
// to a fresh identity of his, with the stock driver TransferService.
func runTheft(t *testing.T, drv *swapDrv) {
	t.Helper()
	s := newSwapSwap(t, drv, func(t *testing.T, s *swapScenario, req *token.Request, bob *swapNode) {
		t.Helper()
		bob.transfer(t, req, []*token2.ID{s.idT}, []*token2.Token{{Owner: s.bobFresh.id, Type: "USD", Quantity: "0x64"}})
	})
	o := s.run(t)
	stolen := false
	if o.stoppedAt == "" {
		tStill := drv.outputOwner(t, o.ledger, s.idT.TxId, s.idT.Index) != nil
		owner := drv.outputOwner(t, o.ledger, swapAnchor, 2)
		stolen = !tStill && owner.Equal(s.bobFresh.id)
		t.Logf("RESULT [ledger] T (Alice, 100 USD) still unspent: %v; output :2 owned by bob-fresh: %v", tStill, owner.Equal(s.bobFresh.id))
	}
	// Correct behaviour: Alice's node must not authorize spending T, which she never selected.
	assert.False(t, stolen, "Alice's token T was spent to Bob's fresh identity with Alice's own owner signature")
	// The reply is refused by collectRemote itself, for the right reason, before any key is used.
	require.Equal(t, "collectRemote", o.stoppedAt)
	require.ErrorContains(t, o.err, "requires the signature of the local identity")
	assert.Zero(t, s.signedCount(s.aliceOwnerSigner)+s.signedCount(s.aliceIssSigner), "no local key may sign")
	assert.Nil(t, drv.outputOwner(t, o.ledger, swapAnchor, 2), "nothing is written to the ledger")
}

// runIssue: Alice's node is also an issuer. Bob appends an issue of 1,000,000 USD to a fresh
// identity of his, naming Alice's issuer identity (public, in the PP) as the issuer.
func runIssue(t *testing.T, drv *swapDrv) {
	t.Helper()
	s := newSwapSwap(t, drv, func(t *testing.T, s *swapScenario, req *token.Request, bob *swapNode) {
		t.Helper()
		bob.issue(t, req, s.aliceIssuer.id, "USD", 1_000_000, s.bobFresh.id)
	})
	o := s.run(t)
	minted := false
	if o.stoppedAt == "" {
		owner := drv.outputOwner(t, o.ledger, swapAnchor, 2)
		minted = owner.Equal(s.bobFresh.id)
		t.Logf("RESULT [ledger] issued output :2 owned by bob-fresh: %v", minted)
	}
	// Correct behaviour: Alice's issuer key must not sign an issue she never requested.
	assert.False(t, minted, "Bob minted 1,000,000 USD with Alice's issuer signature")
	require.Equal(t, "collectRemote", o.stoppedAt)
	require.ErrorContains(t, o.err, "added an issue action")
	assert.Zero(t, s.signedCount(s.aliceOwnerSigner)+s.signedCount(s.aliceIssSigner), "no local key may sign")
	assert.Nil(t, drv.outputOwner(t, o.ledger, swapAnchor, 2), "nothing is written to the ledger")
}

func TestCollectActions_CounterpartySpendsInitiatorToken_Fabtoken(t *testing.T) {
	runTheft(t, newFabtokenDrv())
}

func TestCollectActions_CounterpartyAppendsIssue_Fabtoken(t *testing.T) {
	runIssue(t, newFabtokenDrv())
}

func TestCollectActions_CounterpartySpendsInitiatorToken_Zkatdlog(t *testing.T) {
	runTheft(t, newZkatdlogDrv())
}

func TestCollectActions_CounterpartyAppendsIssue_Zkatdlog(t *testing.T) {
	runIssue(t, newZkatdlogDrv())
}

// runHonest: Bob adds only the requested leg. The swap must still go through end to end:
// the fix must not refuse a legitimate counterparty.
func runHonest(t *testing.T, drv *swapDrv) {
	t.Helper()
	s := newSwapSwap(t, drv, func(*testing.T, *swapScenario, *token.Request, *swapNode) {})
	o := s.run(t)
	require.Empty(t, o.stoppedAt, "the honest swap must reach the ledger: %v", o.err)
	assert.Nil(t, drv.outputOwner(t, o.ledger, s.idA.TxId, s.idA.Index), "Alice's leg is spent")
	assert.Nil(t, drv.outputOwner(t, o.ledger, s.idB.TxId, s.idB.Index), "Bob's leg is spent")
	assert.NotNil(t, drv.outputOwner(t, o.ledger, s.idT.TxId, s.idT.Index), "T, which is not in the swap, is untouched")
	assert.True(t, drv.outputOwner(t, o.ledger, swapAnchor, 0).Equal(s.bob.id), "Bob receives 10 USD")
	assert.True(t, drv.outputOwner(t, o.ledger, swapAnchor, 1).Equal(s.alice.id), "Alice receives 20 EUR")
	assert.Equal(t, 1, s.signedCount(s.aliceOwnerSigner), "Alice signs once, for her own input")
	assert.Zero(t, s.signedCount(s.aliceIssSigner), "Alice's issuer key is not used")
}

func TestCollectActions_HonestSwap_Fabtoken(t *testing.T) { runHonest(t, newFabtokenDrv()) }

func TestCollectActions_HonestSwap_Zkatdlog(t *testing.T) { runHonest(t, newZkatdlogDrv()) }
