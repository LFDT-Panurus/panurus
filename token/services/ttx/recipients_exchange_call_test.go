/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	driver_mock "github.com/LFDT-Panurus/panurus/internal/mock"
	mock2 "github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	endpointmock "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExchangeRecipientIdentitiesView_Remote(t *testing.T) {
	localIdentity := driver.Identity("local-identity")
	remoteIdentity := driver.Identity("remote-identity")

	run := func(t *testing.T, reply driver.Identity) (*driver_mock.Signer, *driver_mock.Verifier, *endpointmock.BindingStore, *mock2.Session, error) {
		t.Helper()

		wallet := &driver_mock.OwnerWallet{}
		wallet.GetRecipientDataReturns(&driver.RecipientData{Identity: localIdentity, AuditInfo: []byte("audit")}, nil)
		signer := &driver_mock.Signer{}
		signer.SignReturns([]byte("sig"), nil)
		wallet.GetSignerReturns(signer, nil)
		ws := &driver_mock.WalletService{}
		ws.OwnerWalletCalls(func(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
			if id == "local-wallet" {
				return wallet, nil
			}

			return nil, errors.New("not local")
		})

		verifier := &driver_mock.Verifier{}
		des := &driver_mock.Deserializer{}
		des.GetOwnerVerifierReturns(verifier, nil)
		store := &endpointmock.BindingStore{}

		ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws, Deserializer: des, BindingStore: store})
		ch := make(chan *view.Message, 1)
		ch <- withdrawalEnvelope(t, ttx.TypeExchangeRecipientResp, &ttx.ExchangeRecipientResponse{
			RecipientData: &ttx.RecipientData{Identity: reply, AuditInfo: []byte("audit")},
			Signature:     []byte("reply-sig"),
		})
		session.ReceiveReturns(ch)

		_, err := (&ttx.ExchangeRecipientIdentitiesView{TMSID: token.TMSID{}, Wallet: "local-wallet", Other: view.Identity("remote-party")}).Call(ctx)

		return signer, verifier, store, session, err
	}

	t.Run("verifies the reply bound to direction and nodes, binds to the peer node", func(t *testing.T) {
		signer, verifier, store, session, err := run(t, remoteIdentity)
		require.NoError(t, err)

		require.Equal(t, 1, session.SendCallCount())
		_, rawReq := session.SendArgsForCall(0)
		var sentReq ttx.ExchangeRecipientRequest
		require.NoError(t, json.Unmarshal(mustUnwrapBody(t, rawReq, ttx.TypeExchangeRecipientRequest), &sentReq))
		require.NotEmpty(t, sentReq.Nonce)

		// Verify exact DER structure on the initiator's signed request (catches swapped SignerNode/VerifierNode).
		require.Equal(t, 1, signer.SignCallCount())
		expectedReqMsg, berr := ttx.BuildAttestationMessage(
			ttx.AttestationScope{Tag: ttx.TagExchangeRequest, SignerNode: view.Identity("me_node"), VerifierNode: view.Identity("issuer_node")},
			token.TMSID{}, view.Identity("remote-party"), localIdentity, false, "", sentReq.Nonce, "a_session", "",
		)
		require.NoError(t, berr)
		assert.Equal(t, expectedReqMsg, signer.SignArgsForCall(0))

		// Verify exact DER structure on the verified reply.
		require.Equal(t, 1, verifier.VerifyCallCount())
		message, _ := verifier.VerifyArgsForCall(0)
		expectedReplyMsg, berr := ttx.BuildAttestationMessage(
			ttx.AttestationScope{Tag: ttx.TagExchangeReply, SignerNode: view.Identity("issuer_node"), VerifierNode: view.Identity("me_node")},
			token.TMSID{}, view.Identity("remote-party"), remoteIdentity, false, "", sentReq.Nonce, "a_session", "",
		)
		require.NoError(t, berr)
		assert.Equal(t, expectedReplyMsg, message)

		require.GreaterOrEqual(t, store.ReplaceBindingCallCount(), 1)
		_, longTerm, ephemeral := store.ReplaceBindingArgsForCall(0)
		assert.Equal(t, view.Identity("issuer_node"), longTerm)
		assert.Equal(t, view.Identity(remoteIdentity), ephemeral)
	})

	t.Run("rejects a reply echoing the initiator's own identity", func(t *testing.T) {
		_, verifier, store, _, err := run(t, localIdentity)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "echoed")
		assert.Zero(t, verifier.VerifyCallCount())
		assert.Zero(t, store.ReplaceBindingCallCount())
	})
}

func TestRespondExchangeRecipientIdentitiesView_ScopeAndBindProven(t *testing.T) {
	initiatorID := driver.Identity("initiator-id")
	responderID := driver.Identity("responder-id")
	nonce := []byte("exchange-nonce")

	wallet := &driver_mock.OwnerWallet{}
	wallet.GetRecipientDataReturns(&driver.RecipientData{Identity: responderID, AuditInfo: []byte("audit")}, nil)
	signer := &driver_mock.Signer{}
	signer.SignReturns([]byte("reply-sig"), nil)
	wallet.GetSignerReturns(signer, nil)
	ws := &driver_mock.WalletService{}
	ws.OwnerWalletReturns(wallet, nil)

	verifier := &driver_mock.Verifier{}
	des := &driver_mock.Deserializer{}
	des.GetOwnerVerifierReturns(verifier, nil)
	store := &endpointmock.BindingStore{}

	ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws, Deserializer: des, BindingStore: store})
	ch := make(chan *view.Message, 1)
	ch <- withdrawalEnvelope(t, ttx.TypeExchangeRecipientRequest, &ttx.ExchangeRecipientRequest{
		TMSID:         token.TMSID{},
		WalletID:      []byte("responder-wallet"),
		RecipientData: &ttx.RecipientData{Identity: initiatorID, AuditInfo: []byte("init-audit")},
		Nonce:         nonce,
		Signature:     []byte("init-sig"),
	})
	session.ReceiveReturns(ch)

	_, err := (&ttx.RespondExchangeRecipientIdentitiesView{}).Call(ctx)
	require.NoError(t, err)

	// Verifies initiator attestation under TagExchangeRequest (caller -> me_node).
	require.Equal(t, 1, verifier.VerifyCallCount())
	verifiedMsg, verifiedSig := verifier.VerifyArgsForCall(0)
	expectedReq, berr := ttx.BuildAttestationMessage(
		ttx.AttestationScope{Tag: ttx.TagExchangeRequest, SignerNode: view.Identity("a_caller"), VerifierNode: view.Identity("me_node")},
		token.TMSID{}, []byte("responder-wallet"), initiatorID, false, "", nonce, "a_session", "",
	)
	require.NoError(t, berr)
	assert.Equal(t, expectedReq, verifiedMsg)
	assert.Equal(t, []byte("init-sig"), verifiedSig)

	// Signs reply attestation under TagExchangeReply (me_node -> caller).
	require.Equal(t, 1, signer.SignCallCount())
	expectedReply, berr := ttx.BuildAttestationMessage(
		ttx.AttestationScope{Tag: ttx.TagExchangeReply, SignerNode: view.Identity("me_node"), VerifierNode: view.Identity("a_caller")},
		token.TMSID{}, []byte("responder-wallet"), responderID, false, "", nonce, "a_session", "",
	)
	require.NoError(t, berr)
	assert.Equal(t, expectedReply, signer.SignArgsForCall(0))

	// Binds verified initiator identity via BindProven to caller, and local identity via Bind to me_node.
	require.Equal(t, 1, store.ReplaceBindingCallCount())
	_, provenLongTerm, provenEphemeral := store.ReplaceBindingArgsForCall(0)
	assert.Equal(t, view.Identity("a_caller"), provenLongTerm)
	assert.Equal(t, view.Identity(initiatorID), provenEphemeral)
	require.Equal(t, 1, store.PutBindingsCallCount())
}

func TestRequestRecipientIdentityView_BindProvenOnlyWhenSigned(t *testing.T) {
	remoteID := driver.Identity("remote-recipient-id")

	run := func(t *testing.T, echoData *ttx.RecipientData, respSig []byte) (*driver_mock.Verifier, *endpointmock.BindingStore, *mock2.Session, error) {
		t.Helper()

		ws := &driver_mock.WalletService{}
		ws.OwnerWalletReturns(nil, errors.New("not local"))
		verifier := &driver_mock.Verifier{}
		des := &driver_mock.Deserializer{}
		des.GetOwnerVerifierReturns(verifier, nil)
		store := &endpointmock.BindingStore{}

		ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws, Deserializer: des, BindingStore: store})
		ch := make(chan *view.Message, 1)
		resp := &ttx.RecipientResponse{Signature: respSig}
		if echoData == nil {
			resp.RecipientData = &ttx.RecipientData{Identity: remoteID, AuditInfo: []byte("audit")}
		}
		ch <- withdrawalEnvelope(t, ttx.TypeRecipientResponse, resp)
		session.ReceiveReturns(ch)

		v := &ttx.RequestRecipientIdentityView{
			TMSID: token.TMSID{},
			Recipients: ttx.Recipients{{
				Identity:      view.Identity("remote-party"),
				RecipientData: echoData,
			}},
		}
		_, err := v.Call(ctx)

		return verifier, store, session, err
	}

	t.Run("fresh signed path verifies exact TagRequestReply scope and calls BindProven", func(t *testing.T) {
		verifier, store, session, err := run(t, nil, []byte("fresh-sig"))
		require.NoError(t, err)

		require.Equal(t, 1, session.SendCallCount())
		_, rawReq := session.SendArgsForCall(0)
		var sentReq ttx.RecipientRequest
		require.NoError(t, json.Unmarshal(mustUnwrapBody(t, rawReq, ttx.TypeRecipientRequest), &sentReq))

		require.Equal(t, 1, verifier.VerifyCallCount())
		msg, _ := verifier.VerifyArgsForCall(0)
		expected, berr := ttx.BuildAttestationMessage(
			ttx.AttestationScope{Tag: ttx.TagRequestReply, SignerNode: view.Identity("issuer_node"), VerifierNode: view.Identity("me_node")},
			token.TMSID{}, view.Identity("remote-party"), remoteID, false, "", sentReq.Nonce, "a_session", "",
		)
		require.NoError(t, berr)
		assert.Equal(t, expected, msg)

		require.Equal(t, 1, store.ReplaceBindingCallCount())
		_, longTerm, ephemeral := store.ReplaceBindingArgsForCall(0)
		assert.Equal(t, view.Identity("issuer_node"), longTerm)
		assert.Equal(t, view.Identity(remoteID), ephemeral)
		assert.Zero(t, store.PutBindingsCallCount())
	})

	t.Run("signed echo path calls BindProven", func(t *testing.T) {
		echo := &ttx.RecipientData{Identity: remoteID, AuditInfo: []byte("audit")}
		verifier, store, _, err := run(t, echo, []byte("echo-sig"))
		require.NoError(t, err)
		assert.Equal(t, 1, verifier.VerifyCallCount())
		assert.Equal(t, 1, store.ReplaceBindingCallCount())
		assert.Zero(t, store.PutBindingsCallCount())
	})

	t.Run("unsigned echo path uses Bind and does not call BindProven", func(t *testing.T) {
		echo := &ttx.RecipientData{Identity: remoteID, AuditInfo: []byte("audit")}
		verifier, store, _, err := run(t, echo, nil)
		require.NoError(t, err)
		assert.Zero(t, verifier.VerifyCallCount())
		assert.Zero(t, store.ReplaceBindingCallCount(), "unsigned echo path must not overwrite an existing binding")
		assert.Equal(t, 1, store.PutBindingsCallCount())
	})
}

func TestRespondRequestRecipientIdentityView_SignsTagRequestReplyScope(t *testing.T) {
	responderID := driver.Identity("responder-id")
	nonce := []byte("request-nonce")

	wallet := &driver_mock.OwnerWallet{}
	wallet.GetRecipientDataReturns(&driver.RecipientData{Identity: responderID, AuditInfo: []byte("audit")}, nil)
	signer := &driver_mock.Signer{}
	signer.SignReturns([]byte("reply-sig"), nil)
	wallet.GetSignerReturns(signer, nil)
	ws := &driver_mock.WalletService{}
	ws.OwnerWalletReturns(wallet, nil)
	store := &endpointmock.BindingStore{}

	ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws, BindingStore: store})
	ch := make(chan *view.Message, 1)
	ch <- withdrawalEnvelope(t, ttx.TypeRecipientRequest, &ttx.RecipientRequest{
		TMSID:    token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"},
		WalletID: []byte("responder-wallet"),
		Nonce:    nonce,
	})
	session.ReceiveReturns(ch)

	_, err := (&ttx.RespondRequestRecipientIdentityView{}).Call(ctx)
	require.NoError(t, err)

	require.Equal(t, 1, signer.SignCallCount())
	expected, berr := ttx.BuildAttestationMessage(
		ttx.AttestationScope{Tag: ttx.TagRequestReply, SignerNode: view.Identity("me_node"), VerifierNode: view.Identity("a_caller")},
		token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}, []byte("responder-wallet"), responderID, false, "", nonce, "a_session", "",
	)
	require.NoError(t, berr)
	assert.Equal(t, expected, signer.SignArgsForCall(0))
	assert.Equal(t, 1, store.PutBindingsCallCount())
	assert.Zero(t, store.ReplaceBindingCallCount())
}

func TestPeerNode(t *testing.T) {
	es, err := endpoint.NewService(&endpointmock.BindingStore{})
	require.NoError(t, err)
	_, err = es.AddResolver("peer-pkid", "", "", nil, nil, []byte("peer-node-id"))
	require.NoError(t, err)

	ctx := &mock2.Context{}
	ctx.ContextReturns(t.Context())
	ctx.GetServiceCalls(func(v any) (any, error) {
		if v == reflect.TypeFor[*endpoint.Service]() {
			return es, nil
		}

		return nil, assert.AnError
	})

	t.Run("resolves from RemotePKID when present", func(t *testing.T) {
		s := &mock2.Session{}
		s.InfoReturns(view.SessionInfo{RemotePKID: []byte("peer-pkid")})
		node, err := ttx.PeerNode(ctx, s, view.Identity("unregistered-alias"))
		require.NoError(t, err)
		assert.Equal(t, view.Identity("peer-node-id"), node)
	})

	t.Run("returns error when RemotePKID is unknown", func(t *testing.T) {
		s := &mock2.Session{}
		s.InfoReturns(view.SessionInfo{RemotePKID: []byte("unknown-pkid")})
		_, err := ttx.PeerNode(ctx, s, view.Identity("peer-pkid"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed resolving node identity")
	})

	t.Run("falls back to GetResolver when RemotePKID is empty", func(t *testing.T) {
		s := &mock2.Session{}
		s.InfoReturns(view.SessionInfo{})
		node, err := ttx.PeerNode(ctx, s, view.Identity("peer-pkid"))
		require.NoError(t, err)
		assert.Equal(t, view.Identity("peer-node-id"), node)
	})

	t.Run("returns error when fallback resolver is not found", func(t *testing.T) {
		s := &mock2.Session{}
		s.InfoReturns(view.SessionInfo{})
		_, err := ttx.PeerNode(ctx, s, view.Identity("missing-party"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed resolving node identity")
	})
}
