/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"encoding/json"
	"testing"

	drivermock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression tests for GHSA-wh8g-22f8-6cqm (co-owner side).
//
// The co-owner check that docs/services/ttx.md asks applications to run, as implemented by the
// reference MultiSigAcceptSpendView, reads tx.Request().Inputs(ctx). The token IDs there came from the
// initiator's unsigned metadata. A forged ID let a co-owner sign a spend of a token it never approved.
// The request must now be rejected before the check runs. The honest cases must keep working.
// Uses metadata_ids_harness_test.go and the hooks in metadata_ids_export_test.go.

// coOwnerCheck is the check loop of MultiSigAcceptSpendView/PolicyAcceptSpendView, verbatim except
// that assert.* calls return an error (those views live in the integration module).
func coOwnerCheck(ctx context.Context, tx *ttx.Transaction, request *token2.UnspentToken, sigService *token.SignatureService) error {
	inputs, err := tx.Request().Inputs(ctx)
	if err != nil {
		return err
	}
	if inputs.Count() == 0 {
		return errors.New("received tx has no inputs")
	}
	matched := false
	for i := range inputs.Count() {
		in := inputs.At(i)
		if in.Id != nil && in.Id.Equal(request.Id) {
			matched = true

			continue
		}
		// Any other input must NOT belong to this responder.
		if len(in.Owner) != 0 {
			isMe, err := sigService.IsMe(ctx, in.Owner)
			if err != nil {
				return err
			}
			if isMe {
				return errors.Errorf("received tx consumes additional token [%s] owned by this responder", in.Id)
			}
		}
	}
	if !matched {
		return errors.New("received tx does not consume the token named in SpendRequest")
	}

	return nil
}

func coOwnerWS(parties []*fxParty) *drivermock.WalletService {
	ws := &drivermock.WalletService{}
	ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
		for _, p := range parties {
			if p.id.Equal(id) {
				return p.auditInfo, nil
			}
		}

		return nil, nil // composite identities: built from the components
	}

	return ws
}

// bobEndorse runs Bob's real ttx.EndorseView on tx, answering nReq signature requests for bob,
// and returns the signatures Bob's node sent back.
func bobEndorse(t *testing.T, tx *ttx.Transaction, bob *fxParty, nReq int, bobMS *token.ManagementService, bobSS *token.SignatureService) [][]byte {
	t.Helper()
	c := newTestEndorseViewContext(t, &TestEndorseViewContextInput{QueueNothing: true})
	c.tms.SigServiceReturns(bobSS)
	c.tms.SetTokenManagementServiceStub = func(r *token.Request) error {
		r.SetTokenService(bobMS)

		return nil
	}
	var sent [][]byte
	c.session.SendStub = func(_ context.Context, wire []byte) error {
		var env jsession.Envelope
		require.NoError(t, json.Unmarshal(wire, &env))
		if env.Type == ttx.TypeSignature {
			var sp ttx.SignaturePayload
			require.NoError(t, json.Unmarshal(env.Body, &sp))
			sent = append(sent, sp.Signature)
		}

		return nil
	}
	for range nReq {
		c.ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeSignatureRequest, &ttx.SignatureRequest{Signer: view.Identity(bob.id)})}
	}
	txRaw, err := tx.Bytes(t.Context())
	require.NoError(t, err)
	c.ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeTransaction, &ttx.TransactionPayload{Raw: txRaw})}
	_, err = ttx.NewEndorseView(tx).Call(c.ctx)
	t.Logf("BOB EndorseView.Call: err=%v; TypeSignature messages sent: %d (%d request signature(s) + 1 distribution ack)", err, len(sent), nReq)

	return sent
}

// test modes
const (
	modeForge        = "forge"        // SpendRequest{M1}; tx spends M1+M2; metadata of input 1 claims M1
	modeSubstitute   = "substitute"   // SpendRequest{M1}; tx spends only M2; metadata of input 0 claims M1
	modeStripInput   = "stripInput"   // SpendRequest{M1}; tx spends M1+M2; metadata of input 1 is empty (nil ID & senders)
	modeStripSenders = "stripSenders" // SpendRequest{M1}; tx spends M1+M2; metadata of input 1 has honest ID but no senders
	modeControl      = "control"      // SpendRequest{M1}; tx spends M1+M2; honest metadata (the check must refuse)
	modeLegit        = "legit"        // SpendRequest{M1}; tx spends only M1; honest metadata (must go through)
)

func runCoOwner(t *testing.T, drv *fxDrv, mode string) {
	t.Helper()
	ctx := t.Context()
	alice, bob := newFxParty(t, "alice"), newFxParty(t, "bob")
	parties := []*fxParty{alice, bob}
	drv.init(t, alice.id) // issuer unused
	composite, err := multisig.WrapIdentities(alice.id, bob.id)
	require.NoError(t, err)

	ledger := &memRWSet{state: map[string][]byte{}}
	M1 := &token2.ID{TxId: "00f100f100f100f100f100f100f100f100f100f100f100f100f100f100f100f1", Index: 0}
	M2 := &token2.ID{TxId: "00f200f200f200f200f200f200f200f200f200f200f200f200f200f200f200f2", Index: 0}
	TB := &token2.ID{TxId: "00f300f300f300f300f300f300f300f300f300f300f300f300f300f300f300f3", Index: 0}
	drv.putToken(t, ledger, M1, composite, "USD", 10)  // co-owned by Alice and Bob
	drv.putToken(t, ledger, M2, composite, "USD", 500) // co-owned by Alice and Bob
	drv.putToken(t, ledger, TB, bob.id, "USD", 300)    // Bob's own single-owner token

	// Alice's node (initiator, malicious): co-owner of M1/M2, so it knows their openings; for TB
	// (own-token form) the opening is known to whoever paid it to Bob, here Alice.
	aliceNode := drv.newNode(t, coOwnerWS(parties), &drivermock.IdentityProvider{}, ledger, []*token2.ID{M1, M2, TB})
	bobIP := &drivermock.IdentityProvider{}
	bobSigner := &countingSigner{Signer: bob.signer}
	// a co-owner node also answers IsMe for the composite identities it holds a component of
	bobIP.IsMeStub = func(_ context.Context, id driver.Identity) (bool, error) {
		return id.Equal(bob.id) || id.Equal(composite), nil
	}
	bobIP.GetSignerStub = func(_ context.Context, id driver.Identity) (driver.Signer, error) {
		if id.Equal(bob.id) {
			return bobSigner, nil
		}

		return nil, errors.New("no signer")
	}
	bobNode := drv.newNode(t, coOwnerWS(parties), bobIP, ledger, nil)
	bobSS := token.NewSignatureService(bobNode.des, bobIP)

	anchor := "00ab00ab00ab00ab00ab00ab00ab00ab00ab00ab00ab00ab00ab00ab00ab00ab"
	req := token.NewRequest(aliceNode.ms, token.RequestAnchor(anchor))
	var spendReq *token2.UnspentToken
	var nReq int
	var target *token2.ID
	switch mode {
	case modeSubstitute:
		// SpendRequest names M1; the tx spends only M2, and the metadata of its single input
		// claims M1 (unsigned; the action spends M2)
		spendReq = &token2.UnspentToken{Id: *M1, Owner: composite, Type: "USD", Quantity: "0xa"}
		aliceNode.transfer(t, req, []*token2.ID{M2}, []*token2.Token{{Owner: alice.id, Type: "USD", Quantity: token2.NewQuantityFromUInt64(500).Hex()}})
		req.Metadata.Actions[0].TransferMetadata.Inputs[0].TokenID = M1
		nReq, target = 1, M2
	case modeLegit:
		// SpendRequest names M1; the tx spends exactly M1
		spendReq = &token2.UnspentToken{Id: *M1, Owner: composite, Type: "USD", Quantity: "0xa"}
		aliceNode.transfer(t, req, []*token2.ID{M1}, []*token2.Token{{Owner: alice.id, Type: "USD", Quantity: "0xa"}})
		nReq, target = 1, M1
	default:
		// SpendRequest names M1; the tx spends M1 and M2
		spendReq = &token2.UnspentToken{Id: *M1, Owner: composite, Type: "USD", Quantity: "0xa"}
		aliceNode.transfer(t, req, []*token2.ID{M1, M2}, []*token2.Token{{Owner: alice.id, Type: "USD", Quantity: token2.NewQuantityFromUInt64(510).Hex()}})
		switch mode {
		case modeForge:
			// the metadata of input 1 claims M1 (unsigned; the action still spends M2)
			req.Metadata.Actions[0].TransferMetadata.Inputs[1].TokenID = M1
		case modeStripInput:
			// the metadata of input 1 omits both ID and senders (trying to hide M2 as a filtered entry)
			req.Metadata.Actions[0].TransferMetadata.Inputs[1] = &driver.TransferInputMetadata{}
		case modeStripSenders:
			// the metadata of input 1 keeps the honest ID but omits senders (trying to make Request.Inputs skip M2)
			req.Metadata.Actions[0].TransferMetadata.Inputs[1].Senders = nil
		}
		nReq, target = 2, M2
	}
	aliceTx := ttx.FxNewTransaction(token.TMSID{Network: "a_network", Channel: "a_channel", Namespace: "a_namespace"}, anchor, req,
		&fxTTXTMS{ms: aliceNode.ms}, fxGetNetwork)

	// ---- Bob receives the tx (ReceiveSpendTx) and runs the documented co-owner checks ----
	raw, err := aliceTx.Bytes(ctx)
	require.NoError(t, err)
	p, err := ttx.FxUnmarshal(fxGetNetwork, raw)
	require.NoError(t, err)
	p.TokenRequest.SetTokenService(bobNode.ms)
	bobTx := ttx.FxNewTransaction(token.TMSID{Network: "a_network", Channel: "a_channel", Namespace: "a_namespace"}, anchor, p.TokenRequest,
		&fxTTXTMS{ms: bobNode.ms, ss: bobSS, wm: token.NewWalletManager(coOwnerWS(parties))}, fxGetNetwork)
	if mode == modeForge || mode == modeSubstitute || mode == modeStripInput || mode == modeStripSenders {
		wantErr := "token ID mismatch"
		switch mode {
		case modeStripInput:
			wantErr = "missing token ID"
		case modeStripSenders:
			wantErr = "missing input senders"
		}
		// The forged or selectively stripped metadata must be rejected before any co-owner check
		// runs, on every path that reads the inputs.
		err = bobTx.IsValid(ctx)
		require.ErrorContains(t, err, wantErr, "Bob: tx.IsValid must reject the manipulated metadata")
		_, err = bobTx.Request().Inputs(ctx)
		require.ErrorContains(t, err, wantErr, "Bob: Request.Inputs must reject the manipulated metadata")
		require.Empty(t, bobSigner.signed, "Bob must not have signed")

		return
	}
	require.NoError(t, bobTx.IsValid(ctx), "Bob: tx.IsValid")
	ins, err := bobTx.Request().Inputs(ctx)
	require.NoError(t, err)
	t.Logf("BOB SpendRequest names %s; Request.Inputs() reports IDs %v", spendReq.Id.String(), ins.IDs())
	checkErr := coOwnerCheck(ctx, bobTx, spendReq, bobSS)
	t.Logf("BOB co-owner check (MultiSigAcceptSpendView loop): err=%v", checkErr)
	if mode == modeControl {
		require.Error(t, checkErr, "control: with honest metadata the documented check must refuse")

		return
	}
	if checkErr != nil {
		return // correct behaviour: Bob refuses
	}

	// ---- Bob endorses with the real EndorseView ----
	sigs := bobEndorse(t, bobTx, bob, nReq, bobNode.ms, bobSS)
	if len(sigs) == 0 {
		return
	}

	// ---- Alice assembles the request signatures and submits ----
	msg, err := req.MarshalToSign()
	require.NoError(t, err)
	sigA, err := alice.signer.Sign(msg)
	require.NoError(t, err)
	sigmas := map[string][]byte{}
	joined, err := multisig.JoinSignatures([]token.Identity{alice.id, bob.id}, map[string][]byte{alice.id.UniqueID(): sigA, bob.id.UniqueID(): sigs[0]})
	require.NoError(t, err)
	sigmas[composite.UniqueID()] = joined
	require.True(t, req.AppendSignatures(sigmas))
	reqRaw, err := req.RequestToBytes()
	require.NoError(t, err)
	acts, verr := drv.validate(ctx, anchor, reqRaw)
	t.Logf("LEDGER %s validator: err=%v", drv.name, verr)
	spent := false
	if verr == nil {
		commitOnLedger(t, drv, ledger, anchor, req)
		owner := drv.outputOwner(t, ledger, anchor, 0)
		spent = !onLedger(t, ledger, target) && owner.Equal(alice.id)
		t.Logf("LEDGER %s spent: %v; output %s..:0 owned by alice: %v (actions=%d)", target, !onLedger(t, ledger, target), anchor[:8], owner.Equal(alice.id), len(acts))
	}
	// The legitimate spend of the approved token must go through end to end.
	require.NoError(t, verr, "ledger validator must accept the honest spend")
	assert.True(t, spent, "the approved spend of %s must succeed", target)
}

func TestCoOwnerCheck_ForgedMetadataID_Fabtoken(t *testing.T) {
	runCoOwner(t, newFabtokenDrv(), modeForge)
}
func TestCoOwnerCheck_ForgedMetadataID_Zkatdlog(t *testing.T) {
	runCoOwner(t, newZkatdlogDrv(), modeForge)
}
func TestCoOwnerCheck_SubstitutedMetadataID_Fabtoken(t *testing.T) {
	runCoOwner(t, newFabtokenDrv(), modeSubstitute)
}
func TestCoOwnerCheck_SubstitutedMetadataID_Zkatdlog(t *testing.T) {
	runCoOwner(t, newZkatdlogDrv(), modeSubstitute)
}
func TestCoOwnerCheck_StrippedInputMetadata_Fabtoken(t *testing.T) {
	runCoOwner(t, newFabtokenDrv(), modeStripInput)
}
func TestCoOwnerCheck_StrippedInputMetadata_Zkatdlog(t *testing.T) {
	runCoOwner(t, newZkatdlogDrv(), modeStripInput)
}
func TestCoOwnerCheck_StrippedInputSenders_Fabtoken(t *testing.T) {
	runCoOwner(t, newFabtokenDrv(), modeStripSenders)
}
func TestCoOwnerCheck_StrippedInputSenders_Zkatdlog(t *testing.T) {
	runCoOwner(t, newZkatdlogDrv(), modeStripSenders)
}
func TestCoOwnerCheck_HonestMetadata_ExtraInputRefused_Fabtoken(t *testing.T) {
	runCoOwner(t, newFabtokenDrv(), modeControl)
}
func TestCoOwnerCheck_HonestMetadata_ExtraInputRefused_Zkatdlog(t *testing.T) {
	runCoOwner(t, newZkatdlogDrv(), modeControl)
}
func TestCoOwnerCheck_HonestSpend_Succeeds_Fabtoken(t *testing.T) {
	runCoOwner(t, newFabtokenDrv(), modeLegit)
}
func TestCoOwnerCheck_HonestSpend_Succeeds_Zkatdlog(t *testing.T) {
	runCoOwner(t, newZkatdlogDrv(), modeLegit)
}
