/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"encoding/json"
	"testing"

	driver_mock "github.com/LFDT-Panurus/panurus/internal/mock"
	mock2 "github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	endpointmock "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var upgradeChallenge = []byte("issuer-challenge")

func upgradeEnvelope(t *testing.T, msgType string, body any) *view.Message {
	t.Helper()

	return &view.Message{Payload: mustEnvelopeBytes(t, msgType, body)}
}

// upgradeResponderFixture drives UpgradeTokensResponderView.Call.
type upgradeResponderFixture struct {
	ctx      *mock2.Context
	ws       *driver_mock.WalletService
	store    *endpointmock.BindingStore
	verifier *driver_mock.Verifier
}

func newUpgradeResponderFixture(t *testing.T, request *ttx.UpgradeTokensRequest, verifyErr error) *upgradeResponderFixture {
	t.Helper()

	verifier := &driver_mock.Verifier{}
	verifier.VerifyReturns(verifyErr)
	des := &driver_mock.Deserializer{}
	des.GetOwnerVerifierReturns(verifier, nil)
	ws := &driver_mock.WalletService{}
	store := &endpointmock.BindingStore{}
	us := &driver_mock.TokensUpgradeService{}
	us.NewUpgradeChallengeReturns(upgradeChallenge, nil)

	ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{
		WalletService:  ws,
		Deserializer:   des,
		BindingStore:   store,
		UpgradeService: us,
	})
	ch := make(chan *view.Message, 2)
	ch <- upgradeEnvelope(t, ttx.TypeUpgradeAgreement, &ttx.UpgradeTokensAgreement{TMSID: request.TMSID})
	ch <- upgradeEnvelope(t, ttx.TypeUpgradeRequest, request)
	session.ReceiveReturns(ch)

	return &upgradeResponderFixture{ctx: ctx, ws: ws, store: store, verifier: verifier}
}

func upgradeRequest(sig []byte) *ttx.UpgradeTokensRequest {
	return &ttx.UpgradeTokensRequest{
		TMSID:         token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
		ID:            upgradeChallenge,
		RecipientData: ttx.RecipientData{Identity: driver.Identity("victim-recipient")},
		Signature:     sig,
	}
}

// Issue #2646: the issuer must not register or bind an identity the caller cannot prove it owns.
func TestUpgradeResponder_RejectsMissingSignature(t *testing.T) {
	f := newUpgradeResponderFixture(t, upgradeRequest(nil), nil)

	_, err := (&ttx.UpgradeTokensResponderView{}).Call(f.ctx)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty signature")
	assert.Equal(t, 0, f.ws.RegisterRecipientIdentityCallCount(), "must not register")
	assert.Equal(t, 0, f.store.PutBindingsCallCount(), "must not bind")
	assert.Equal(t, 0, f.store.ReplaceBindingCallCount(), "must not replace bind")
}

func TestUpgradeResponder_RejectsBadSignature(t *testing.T) {
	f := newUpgradeResponderFixture(t, upgradeRequest([]byte("forged")), assert.AnError)

	_, err := (&ttx.UpgradeTokensResponderView{}).Call(f.ctx)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "attestation failed")
	assert.Equal(t, 0, f.ws.RegisterRecipientIdentityCallCount(), "must not register")
	assert.Equal(t, 0, f.store.PutBindingsCallCount(), "must not bind")
	assert.Equal(t, 0, f.store.ReplaceBindingCallCount(), "must not replace bind")
}

func TestUpgradeResponder_ValidAttestationBinds(t *testing.T) {
	req := upgradeRequest([]byte("valid"))
	f := newUpgradeResponderFixture(t, req, nil)

	out, err := (&ttx.UpgradeTokensResponderView{}).Call(f.ctx)

	require.NoError(t, err)
	assert.Equal(t, req.RecipientData.Identity, out.(*ttx.UpgradeTokensRequest).RecipientData.Identity)
	assert.Equal(t, 1, f.ws.RegisterRecipientIdentityCallCount())
	require.Equal(t, 1, f.store.ReplaceBindingCallCount())
	_, longTerm, ephemeral := f.store.ReplaceBindingArgsForCall(0)
	assert.Equal(t, view.Identity("a_caller"), longTerm)
	assert.Equal(t, view.Identity(req.RecipientData.Identity), ephemeral)

	// the verified message is bound to the scope, challenge the issuer sampled, the session and the context
	require.Equal(t, 1, f.verifier.VerifyCallCount())
	msg, sig := f.verifier.VerifyArgsForCall(0)
	scope := ttx.AttestationScope{Tag: ttx.TagUpgrade, SignerNode: view.Identity("a_caller"), VerifierNode: view.Identity("me_node")}
	expected, err := ttx.BuildAttestationMessage(scope, req.TMSID, nil, req.RecipientData.Identity, false, "", upgradeChallenge, "a_session", f.ctx.ID())
	require.NoError(t, err)
	assert.Equal(t, expected, msg)
	assert.Equal(t, []byte("valid"), sig)
}

// The attestation is over the issuer's challenge: one for another challenge does not verify.
func TestUpgradeResponder_AttestationBindsChallenge(t *testing.T) {
	req := upgradeRequest([]byte("valid"))
	f := newUpgradeResponderFixture(t, req, nil)

	_, err := (&ttx.UpgradeTokensResponderView{}).Call(f.ctx)
	require.NoError(t, err)

	msg, _ := f.verifier.VerifyArgsForCall(0)
	scope := ttx.AttestationScope{Tag: ttx.TagUpgrade, SignerNode: view.Identity("a_caller"), VerifierNode: view.Identity("me_node")}
	other, err := ttx.BuildAttestationMessage(scope, req.TMSID, nil, req.RecipientData.Identity, false, "", []byte("another-challenge"), "a_session", f.ctx.ID())
	require.NoError(t, err)
	assert.NotEqual(t, other, msg)
}

func TestUpgradeInitiator_SignsAttestation(t *testing.T) {
	identity := driver.Identity("my-recipient")
	signer := &driver_mock.Signer{}
	signer.SignReturns([]byte("a-signature"), nil)
	ow := &driver_mock.OwnerWallet{}
	ow.GetRecipientDataReturns(&driver.RecipientData{Identity: identity}, nil)
	ow.GetSignerReturns(signer, nil)
	ws := &driver_mock.WalletService{}
	ws.OwnerWalletReturns(ow, nil)

	ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws})
	ch := make(chan *view.Message, 1)
	ch <- upgradeEnvelope(t, ttx.TypeUpgradeAgreement, &ttx.UpgradeTokensAgreement{Challenge: upgradeChallenge})
	session.ReceiveReturns(ch)

	out, err := ttx.NewRequestTokensUpgradeView(view.Identity("issuer"), "w", nil, false).Call(ctx)

	require.NoError(t, err)
	wr := out.([]any)[0].(*ttx.UpgradeTokensRequest)
	assert.Equal(t, []byte("a-signature"), wr.Signature)
	require.Equal(t, 1, signer.SignCallCount())
	scope := ttx.AttestationScope{Tag: ttx.TagUpgrade, SignerNode: view.Identity("me_node"), VerifierNode: view.Identity("issuer_node")}
	expected, err := ttx.BuildAttestationMessage(scope, wr.TMSID, nil, identity, false, "", upgradeChallenge, "a_session", ctx.ID())
	require.NoError(t, err)
	assert.Equal(t, expected, signer.SignArgsForCall(0))

	// the signature is on the wire
	require.Equal(t, 2, session.SendCallCount())
	_, raw := session.SendArgsForCall(1)
	var sent ttx.UpgradeTokensRequest
	require.NoError(t, json.Unmarshal(mustUnwrapBody(t, raw, ttx.TypeUpgradeRequest), &sent))
	assert.Equal(t, []byte("a-signature"), sent.Signature)
}

func TestUpgradeInitiator_ExternalRecipientNeedsSigner(t *testing.T) {
	ow := &driver_mock.OwnerWallet{}
	ws := &driver_mock.WalletService{}
	ws.OwnerWalletReturns(ow, nil)
	rd := &ttx.RecipientData{Identity: driver.Identity("external")}

	run := func(t *testing.T, signers map[string]ttx.ExternalWalletSigner) (any, *mock2.Context, error) {
		t.Helper()
		ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws})
		ch := make(chan *view.Message, 1)
		ch <- upgradeEnvelope(t, ttx.TypeUpgradeAgreement, &ttx.UpgradeTokensAgreement{Challenge: upgradeChallenge})
		session.ReceiveReturns(ch)
		v := ttx.NewRequestTokensUpgradeView(view.Identity("issuer"), "ext", nil, false).WithRecipientData(rd)
		v.Signers = signers
		out, err := v.Call(ctx)

		return out, ctx, err
	}

	t.Run("no signer", func(t *testing.T) {
		_, _, err := run(t, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no signer for wallet")
	})

	t.Run("with signer", func(t *testing.T) {
		es := &mock2.ExternalWalletSigner{}
		es.SignReturns([]byte("ext-sig"), nil)
		out, ctx, err := run(t, map[string]ttx.ExternalWalletSigner{"ext": es})
		require.NoError(t, err)
		assert.Equal(t, []byte("ext-sig"), out.([]any)[0].(*ttx.UpgradeTokensRequest).Signature)
		require.Equal(t, 1, es.SignCallCount())
		id, msg := es.SignArgsForCall(0)
		assert.Equal(t, view.Identity(rd.Identity), id)
		scope := ttx.AttestationScope{Tag: ttx.TagUpgrade, SignerNode: view.Identity("me_node"), VerifierNode: view.Identity("issuer_node")}
		expected, berr := ttx.BuildAttestationMessage(scope, token.TMSID{}, nil, rd.Identity, false, "", upgradeChallenge, "a_session", ctx.ID())
		require.NoError(t, berr)
		assert.Equal(t, expected, msg)
	})
}

func TestUpgradeInitiator_RejectsEmptyChallenge(t *testing.T) {
	ws := &driver_mock.WalletService{}
	ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws})
	ch := make(chan *view.Message, 1)
	ch <- upgradeEnvelope(t, ttx.TypeUpgradeAgreement, &ttx.UpgradeTokensAgreement{Challenge: nil})
	session.ReceiveReturns(ch)

	v := ttx.NewRequestTokensUpgradeView(view.Identity("issuer"), "w", nil, false)
	_, err := v.Call(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing challenge")
	assert.Equal(t, 1, session.SendCallCount(), "must not send upgrade request on empty challenge")
}
