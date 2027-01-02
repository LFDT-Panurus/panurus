/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	drivermock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	tokenmock "github.com/LFDT-Panurus/panurus/token/mock"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	fsclogging "github.com/hyperledger-labs/fabric-smart-client/pkg/logging/loggingtest"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type derivingIP struct {
	*drivermock.IdentityProvider
	signer      driver.Signer
	err         error
	deriveCalls atomic.Int32
}

func (d *derivingIP) DeriveSigner(context.Context, driver.Identity, []byte) (driver.Signer, error) {
	d.deriveCalls.Add(1)

	return d.signer, d.err
}

type sigServiceTMS struct {
	dep.TokenManagementServiceWithExtensions
	ss *token.SignatureService
	wm *token.WalletManager
}

func (f *sigServiceTMS) SigService() *token.SignatureService { return f.ss }
func (f *sigServiceTMS) WalletManager() *token.WalletManager { return f.wm }

// confirmingTS is a transfer service whose actions have the passed owner signers.
type confirmingTS struct {
	*drivermock.TransferService
	signers []driver.Identity
}

func (c *confirmingTS) OwnerSigners(context.Context, driver.TransferAction) ([]driver.Identity, error) {
	return c.signers, nil
}

// newDerivedView returns a view whose request lists signers as the owner signers of one transfer.
// The transfer action confirms the confirmed identities, or signers if confirmed is nil.
func newDerivedView(t *testing.T, ip driver.IdentityProvider, signers []driver.AuditableIdentity, confirmed ...driver.Identity) (*CollectEndorsementsView, *fakeViewContext) {
	t.Helper()
	if confirmed == nil {
		for _, s := range signers {
			confirmed = append(confirmed, s.Identity)
		}
	}
	ts := &confirmingTS{TransferService: &drivermock.TransferService{}, signers: confirmed}
	ts.DeserializeTransferActionReturns(&drivermock.TransferAction{}, nil)
	tms := &drivermock.TokenManagerService{}
	tms.TransferServiceReturns(ts)
	ws := &drivermock.WalletService{}
	ws.OwnerWalletReturns(nil, errors.New("no local wallet"))
	tms.WalletServiceReturns(ws)
	ppm := &drivermock.PublicParamsManager{}
	ppm.PublicParametersReturns(&drivermock.PublicParameters{})
	tms.PublicParamsManagerReturns(ppm)
	vault := &drivermock.Vault{}
	vault.QueryEngineReturns(&drivermock.QueryEngine{})
	vp := &tokenmock.VaultProvider{}
	vp.VaultReturns(vault, nil)
	logger, _ := fsclogging.NewTestLogger(t)
	ms, err := token.NewManagementService(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}, tms, logger, vp, nil, nil)
	require.NoError(t, err)

	req := token.NewRequest(ms, "anchor")
	req.Actions.Actions = []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer")}}
	req.Metadata.Actions = []*driver.ActionMetadataEntry{
		{TransferMetadata: &driver.TransferMetadata{OwnerSigners: signers}},
	}
	tx := &Transaction{
		Payload: &Payload{TokenRequest: req},
		TMS:     &sigServiceTMS{ss: token.NewSignatureService(&drivermock.Deserializer{}, ip), wm: ms.WalletManager()},
	}

	return &CollectEndorsementsView{tx: tx}, &fakeViewContext{t: t}
}

func TestTryDerivedSignature(t *testing.T) {
	id := driver.Identity("owner")
	raw := []byte("raw")
	listed := []driver.AuditableIdentity{{Identity: id, AuditInfo: []byte("ai")}}

	t.Run("signer not listed", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		v, ctx := newDerivedView(t, ip, listed)
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity("other"), raw)
		require.NoError(t, err)
		assert.False(t, handled)
		assert.Nil(t, sigma)
	})

	t.Run("empty audit info", func(t *testing.T) {
		s := &drivermock.Signer{}
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, []driver.AuditableIdentity{{Identity: id}})
		_, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.False(t, handled)
		assert.Equal(t, 0, s.SignCallCount())
	})

	t.Run("derivation unsupported", func(t *testing.T) {
		v, ctx := newDerivedView(t, &drivermock.IdentityProvider{}, listed)
		_, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.False(t, handled)
	})

	t.Run("derivation error", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no key")}
		v, ctx := newDerivedView(t, ip, listed)
		_, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.False(t, handled)
	})

	t.Run("owner signer not confirmed by the action", func(t *testing.T) {
		s := &drivermock.Signer{}
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, listed, driver.Identity("other"))
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.ErrorContains(t, err, "does not sign for the inputs")
		assert.True(t, handled)
		assert.Nil(t, sigma)
		assert.Zero(t, s.SignCallCount())
	})

	t.Run("success", func(t *testing.T) {
		s := &drivermock.Signer{}
		s.SignReturns([]byte("sigma"), nil)
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, listed)
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.True(t, handled)
		assert.Equal(t, []byte("sigma"), sigma)
		assert.Equal(t, raw, s.SignArgsForCall(0))
	})

	t.Run("sign error", func(t *testing.T) {
		s := &drivermock.Signer{}
		s.SignReturns(nil, errors.New("sign failed"))
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, listed)
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.ErrorContains(t, err, "sign failed")
		assert.True(t, handled)
		assert.Nil(t, sigma)
	})
}

func TestExtractDerivedSigners(t *testing.T) {
	id := token.Identity("owner")
	listed := []driver.AuditableIdentity{{Identity: id, AuditInfo: []byte("ai")}}
	newView := func(ip driver.IdentityProvider) *EndorseView {
		v, _ := newDerivedView(t, ip, listed)

		return &EndorseView{tx: v.tx}
	}

	t.Run("derivable owner signer", func(t *testing.T) {
		s := &drivermock.Signer{}
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		res, signers, err := newView(ip).extractDerivedSigners(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, []token.Identity{id}, res)
		assert.Equal(t, map[string]token.Signer{id.UniqueID(): s}, signers)
	})
	t.Run("already known", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		res, signers, err := newView(ip).extractDerivedSigners(t.Context(), []token.Identity{id})
		require.NoError(t, err)
		assert.Empty(t, res)
		assert.Nil(t, signers)
	})
	t.Run("no key to derive", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no key")}
		res, signers, err := newView(ip).extractDerivedSigners(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, res)
		assert.Nil(t, signers)
	})
	t.Run("not confirmed by the action", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		v, _ := newDerivedView(t, ip, listed, token.Identity("other"))
		res, signers, err := (&EndorseView{tx: v.tx}).extractDerivedSigners(t.Context(), nil)
		require.ErrorContains(t, err, "does not sign for the inputs")
		assert.Nil(t, res)
		assert.Nil(t, signers)
	})
	t.Run("deduplicates transfer signers and skips empty", func(t *testing.T) {
		s := &drivermock.Signer{}
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, _ := newDerivedView(t, ip, []driver.AuditableIdentity{
			{Identity: nil, AuditInfo: []byte("ai")},
			{Identity: id, AuditInfo: []byte("ai")},
			{Identity: id, AuditInfo: []byte("ai")},
		}, id)
		res, signers, err := (&EndorseView{tx: v.tx}).extractDerivedSigners(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, []token.Identity{id}, res)
		assert.Equal(t, map[string]token.Signer{id.UniqueID(): s}, signers)
		assert.Equal(t, int32(1), ip.deriveCalls.Load())
	})
}

type derivedTestSession struct {
	view.Session
	ch   chan *view.Message
	sent [][]byte
}

func (s *derivedTestSession) Info() view.SessionInfo { return view.SessionInfo{} }

func (s *derivedTestSession) Send(_ context.Context, payload []byte) error {
	s.sent = append(s.sent, payload)

	return nil
}

func (s *derivedTestSession) Receive() <-chan *view.Message { return s.ch }

type derivedTestViewContext struct {
	fakeViewContext
	sess view.Session
}

func (c *derivedTestViewContext) Session() view.Session { return c.sess }

func TestEndorseView_DerivedSignerDerivedOnce(t *testing.T) {
	id := token.Identity("derived-owner")
	listed := []driver.AuditableIdentity{{Identity: id, AuditInfo: []byte("ai")}}

	mustEnvelope := func(t *testing.T, msgType string, payload any) []byte {
		t.Helper()
		env, err := jsession.WrapEnvelope(payload, msgType)
		require.NoError(t, err)
		raw, err := json.Marshal(env)
		require.NoError(t, err)

		return raw
	}

	newHarness := func(t *testing.T) (*EndorseView, *derivedTestViewContext, *derivedTestSession, chan *view.Message, *derivingIP, *drivermock.Signer) {
		t.Helper()
		signer := &drivermock.Signer{}
		signer.SignReturns([]byte("derived-sigma"), nil)
		baseIP := &drivermock.IdentityProvider{}
		baseIP.IsMeReturns(false, nil)
		baseIP.GetSignerReturns(nil, errors.New("not registered"))
		ip := &derivingIP{IdentityProvider: baseIP, signer: signer}

		cv, _ := newDerivedView(t, ip, listed)
		ch := make(chan *view.Message, 4)
		sess := &derivedTestSession{ch: ch}
		vctx := &derivedTestViewContext{
			t:          t,
			getService: func(any) (any, error) { return nil, errors.New("not registered") },
			sess:       sess,
		}

		return &EndorseView{tx: cv.tx, receiveBudget: 5 * time.Second}, vctx, sess, ch, ip, signer
	}

	assertSentSignature := func(t *testing.T, sess *derivedTestSession, callIdx int, expected []byte) {
		t.Helper()
		raw := sess.sent[callIdx]
		var env jsession.Envelope
		require.NoError(t, json.Unmarshal(raw, &env))
		assert.Equal(t, TypeSignature, env.Type)
		var sig SignaturePayload
		require.NoError(t, json.Unmarshal(env.Body, &sig))
		assert.Equal(t, expected, sig.Signature)
	}

	t.Run("session signature request derives once and skips GetSigner", func(t *testing.T) {
		ev, vctx, sess, ch, ip, signer := newHarness(t)
		expectedToSign, err := ev.tx.TokenRequest.MarshalToSign()
		require.NoError(t, err)
		ch <- &view.Message{
			Payload: mustEnvelope(t, TypeSignatureRequest, &SignatureRequest{Signer: view.Identity(id)}),
		}

		require.NoError(t, ev.handleSignatureRequests(vctx))
		assert.Equal(t, int32(1), ip.deriveCalls.Load())
		assert.Equal(t, 0, ip.GetSignerCallCount())
		assert.Equal(t, 1, signer.SignCallCount())
		assert.Equal(t, expectedToSign, signer.SignArgsForCall(0))
		require.Len(t, sess.sent, 1)
		assertSentSignature(t, sess, 0, []byte("derived-sigma"))
	})

	t.Run("mixed registered and derived signers in one call", func(t *testing.T) {
		regID := token.Identity("registered-issuer")
		regSigner := &drivermock.Signer{}
		regSigner.SignReturns([]byte("registered-sigma"), nil)

		ev, vctx, sess, ch, ip, derivedSigner := newHarness(t)
		// Add an issue action whose issuer is a registered local signer.
		ev.tx.TokenRequest.Actions.Actions = append(ev.tx.TokenRequest.Actions.Actions, &driver.TypedAction{
			Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue"),
		})
		ev.tx.TokenRequest.Metadata.Actions = append(ev.tx.TokenRequest.Metadata.Actions, &driver.ActionMetadataEntry{
			IssueMetadata: &driver.IssueMetadata{Issuer: driver.AuditableIdentity{Identity: regID}},
		})
		ip.IsMeStub = func(_ context.Context, target driver.Identity) (bool, error) {
			return target.Equal(regID), nil
		}
		ip.GetSignerStub = func(_ context.Context, target driver.Identity) (driver.Signer, error) {
			if target.Equal(regID) {
				return regSigner, nil
			}

			return nil, errors.New("not registered")
		}

		ch <- &view.Message{
			Payload: mustEnvelope(t, TypeSignatureRequest, &SignatureRequest{Signer: view.Identity(regID)}),
		}
		ch <- &view.Message{
			Payload: mustEnvelope(t, TypeSignatureRequest, &SignatureRequest{Signer: view.Identity(id)}),
		}

		require.NoError(t, ev.handleSignatureRequests(vctx))
		assert.Equal(t, int32(1), ip.deriveCalls.Load())
		assert.Equal(t, 1, ip.GetSignerCallCount())
		assert.Equal(t, 1, regSigner.SignCallCount())
		assert.Equal(t, 1, derivedSigner.SignCallCount())
		require.Len(t, sess.sent, 2)
		assertSentSignature(t, sess, 0, []byte("registered-sigma"))
		assertSentSignature(t, sess, 1, []byte("derived-sigma"))
	})

	t.Run("FromSignatureRequest derives once and skips GetSigner", func(t *testing.T) {
		ev, vctx, sess, _, ip, signer := newHarness(t)
		ev.tx.FromSignatureRequest = &SignatureRequest{Signer: view.Identity(id)}

		require.NoError(t, ev.handleSignatureRequests(vctx))
		assert.Equal(t, int32(1), ip.deriveCalls.Load())
		assert.Equal(t, 0, ip.GetSignerCallCount())
		assert.Equal(t, 1, signer.SignCallCount())
		require.Len(t, sess.sent, 1)
		assertSentSignature(t, sess, 0, []byte("derived-sigma"))
	})

	t.Run("early distribution message stops collection without signing", func(t *testing.T) {
		ev, vctx, sess, ch, ip, signer := newHarness(t)
		ch <- &view.Message{
			Payload: mustEnvelope(t, TypeTransaction, []byte("tx-bytes")),
		}

		require.NoError(t, ev.handleSignatureRequests(vctx))
		assert.Equal(t, int32(1), ip.deriveCalls.Load())
		assert.Equal(t, 0, ip.GetSignerCallCount())
		assert.Equal(t, 0, signer.SignCallCount())
		assert.Empty(t, sess.sent)
		require.NotNil(t, ev.pendingMessage)
		assert.Equal(t, TypeTransaction, ev.pendingMessage.Type)
	})

	t.Run("cross-phase pending > 1 reuses derived signer and deletes on last use", func(t *testing.T) {
		ev, vctx, sess, ch, ip, signer := newHarness(t)
		ev.deadline = time.Now().Add(5 * time.Second)
		typedSession := jsession.NewTypedSessionFromContext(vctx)
		uid := id.UniqueID()
		pending := map[string]int{uid: 2}
		derivedSigners := map[string]token.Signer{uid: signer}
		toSign := []byte("request-to-sign")

		for range 2 {
			ch <- &view.Message{
				Payload: mustEnvelope(t, TypeSignatureRequest, &SignatureRequest{Signer: view.Identity(id)}),
			}
		}

		more, err := ev.handleSignatureRequestFor(vctx, typedSession, 0, pending, derivedSigners, toSign)
		require.NoError(t, err)
		assert.True(t, more)
		assert.Equal(t, 1, pending[uid])
		assert.Contains(t, derivedSigners, uid, "derived signer must stay available while pending[uid] > 0")

		more, err = ev.handleSignatureRequestFor(vctx, typedSession, 1, pending, derivedSigners, toSign)
		require.NoError(t, err)
		assert.True(t, more)
		assert.Equal(t, 0, pending[uid])
		assert.NotContains(t, derivedSigners, uid, "derived signer must be deleted once pending[uid] == 0")

		assert.Equal(t, int32(0), ip.deriveCalls.Load())
		assert.Equal(t, 0, ip.GetSignerCallCount())
		assert.Equal(t, 2, signer.SignCallCount())
		require.Len(t, sess.sent, 2)
		assertSentSignature(t, sess, 0, []byte("derived-sigma"))
		assertSentSignature(t, sess, 1, []byte("derived-sigma"))
	})

	t.Run("nil derivedSigners falls back to GetSigner then deriveOwnerSigner", func(t *testing.T) {
		ev, vctx, sess, ch, ip, signer := newHarness(t)
		ev.deadline = time.Now().Add(5 * time.Second)
		typedSession := jsession.NewTypedSessionFromContext(vctx)
		uid := id.UniqueID()
		pending := map[string]int{uid: 1}
		ch <- &view.Message{
			Payload: mustEnvelope(t, TypeSignatureRequest, &SignatureRequest{Signer: view.Identity(id)}),
		}

		more, err := ev.handleSignatureRequestFor(vctx, typedSession, 0, pending, nil, []byte("request-to-sign"))
		require.NoError(t, err)
		assert.True(t, more)
		assert.Equal(t, int32(1), ip.deriveCalls.Load())
		assert.Equal(t, 1, ip.GetSignerCallCount())
		assert.Equal(t, 1, signer.SignCallCount())
		require.Len(t, sess.sent, 1)
		assertSentSignature(t, sess, 0, []byte("derived-sigma"))
	})
}

func TestCheckNewActions_DerivedSigner(t *testing.T) {
	id := token.Identity("derived-owner")
	listed := []driver.AuditableIdentity{{Identity: id, AuditInfo: []byte("ai")}}

	newCheck := func(ip driver.IdentityProvider, confirmed ...driver.Identity) (*collectActionsView, *fakeViewContext, *token.Request) {
		ipMock, ok := ip.(*derivingIP)
		if ok {
			ipMock.GetSignerReturns(nil, errors.New("not registered"))
		}
		v, ctx := newDerivedView(t, ip, listed, confirmed...)
		ctx.getService = func(any) (any, error) { return nil, errors.New("not registered") }
		incoming := v.tx.TokenRequest
		// Existing transaction has no actions yet; incoming appends the counterparty transfer.
		existing := token.NewRequest(incoming.TokenService, incoming.Anchor)
		existingTx := &Transaction{
			Payload: &Payload{TokenRequest: existing},
			TMS:     v.tx.TMS,
		}

		return &collectActionsView{tx: existingTx}, ctx, incoming
	}

	t.Run("rejects locally derivable owner signer", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		v, ctx, incoming := newCheck(ip)
		err := v.checkNewActions(ctx, view.Identity("bob"), incoming)
		require.ErrorContains(t, err, "requires the signature of the local identity")
	})

	t.Run("fails closed when owner signer is not confirmed by action", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		v, ctx, incoming := newCheck(ip, driver.Identity("other"))
		err := v.checkNewActions(ctx, view.Identity("bob"), incoming)
		require.ErrorContains(t, err, "does not sign for the inputs")
	})

	t.Run("accepts remote owner signer that cannot be derived locally", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no local key")}
		v, ctx, incoming := newCheck(ip)
		require.NoError(t, v.checkNewActions(ctx, view.Identity("bob"), incoming))
	})

	t.Run("rejects nil existing actions", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no local key")}
		v, ctx, incoming := newCheck(ip)
		v.tx.TokenRequest.Actions = nil
		err := v.checkNewActions(ctx, view.Identity("bob"), incoming)
		require.ErrorContains(t, err, "existing token request actions are nil")
	})

	t.Run("rejects unsupported action type", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no local key")}
		v, ctx, incoming := newCheck(ip)
		incoming.Actions.Actions[0].Type = request.ActionType_ACTION_TYPE_UNSPECIFIED
		err := v.checkNewActions(ctx, view.Identity("bob"), incoming)
		require.ErrorContains(t, err, "added an unsupported action type")
	})

	t.Run("rejects nil incoming metadata", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no local key")}
		v, ctx, incoming := newCheck(ip)
		incoming.Metadata = nil
		err := v.checkNewActions(ctx, view.Identity("bob"), incoming)
		require.ErrorContains(t, err, "returned nil token request metadata")
	})

	t.Run("rejects nil incoming action", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no local key")}
		v, ctx, incoming := newCheck(ip)
		incoming.Actions.Actions[0] = nil
		err := v.checkNewActions(ctx, view.Identity("bob"), incoming)
		require.ErrorContains(t, err, "added a nil action")
	})
}
