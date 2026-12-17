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
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	mock2 "github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	mock3 "github.com/LFDT-Panurus/panurus/token/mock"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	driver2 "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	utilsession "github.com/LFDT-Panurus/panurus/token/services/utils/session"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type TestEndorseViewContextInput struct {
	IssuerIdentity token.Identity
	// CancelledContext replaces the test context with one that is already cancelled,
	// so that any blocking session.Receive call returns ErrContextDone immediately
	// without having to wait for the hardcoded per-phase deadline (e.g. 1 minute).
	CancelledContext bool
	// SigRequestOnly puts the signature-request message in the channel but not the
	// endorsed-transaction message.  Used to simulate the case where the initiator
	// goes silent after the responder has already signed.
	SigRequestOnly bool
	// IsMeErr makes the token IdentityProvider's IsMe return this error, simulating a
	// storage failure while resolving ownership of a required signer (issue #2066).
	IsMeErr error
	// RequestIssuer is the issuer recorded in the token request's issue action.
	// Defaults to "an_issuer".
	RequestIssuer       token.Identity
	ExtraTransferSender token.Identity
	// SignatureRequests, when set, queues one request per listed signer instead of one.
	SignatureRequests []token.Identity
	// QueueNothing leaves the session channel empty; the test feeds it via ch.
	QueueNothing bool
	// Limits are the node's configured resource limits. Defaults to token.DefaultResourceLimits.
	Limits *utils.ResourceLimits
}

type TestEndorseViewContext struct {
	ctx             *mock2.Context
	tx              *ttx.Transaction
	options         []ttx.TxOption
	storageProvider *mock2.StorageProvider
	storage         *mock2.Storage
	session         *mock2.Session
	ch              chan *view.Message
	txRaw           []byte
	tms             *mock2.TokenManagementServiceWithExtensions
	tokenIP         *mock.IdentityProvider
}

func newTestEndorseViewContext(t *testing.T, input *TestEndorseViewContextInput) *TestEndorseViewContext {
	t.Helper()
	if input == nil {
		input = &TestEndorseViewContextInput{}
	}
	if len(input.IssuerIdentity) == 0 {
		input.IssuerIdentity = []byte("an_issuer")
	}
	if len(input.RequestIssuer) == 0 {
		input.RequestIssuer = []byte("an_issuer")
	}

	session := &mock2.Session{}
	ch := make(chan *view.Message, 4)
	session.ReceiveReturns(ch)

	tms := &mock2.TokenManagementServiceWithExtensions{}
	tms.NetworkReturns("a_network")
	tms.ChannelReturns("a_channel")
	tmsID := token.TMSID{
		Network:   "a_network",
		Channel:   "a_channel",
		Namespace: "a_namespace",
	}
	tms.IDReturns(tmsID)
	tokenDes := &mock.Deserializer{}
	tokenIP := &mock.IdentityProvider{}
	if input.IsMeErr != nil {
		// On a storage failure the boolean is untrusted; extractRequiredSigners must
		// propagate the error rather than reading it as "not a required signer".
		tokenIP.IsMeReturns(false, input.IsMeErr)
	} else {
		tokenIP.IsMeReturns(true, nil)
	}
	tokenSigner := &mock.Signer{}
	tokenSigner.SignReturns([]byte("a_token_sigma"), nil)
	tokenIP.GetSignerReturns(tokenSigner, nil)
	tms.SigServiceReturns(token.NewSignatureService(tokenDes, tokenIP))
	tokenAPITMS := newEndorseTestManagementService(t, tmsID, input.RequestIssuer)
	tms.SetTokenManagementServiceStub = func(arg1 *token.Request) error {
		arg1.SetTokenService(tokenAPITMS)

		return nil
	}
	tmsp := &mock2.TokenManagementServiceProvider{}
	tmsp.TokenManagementServiceReturns(tms, nil)
	network := &mock2.Network{}
	network.ComputeTxIDReturns("an_anchor")
	np := &mock2.NetworkProvider{}
	np.GetNetworkReturns(network, nil)

	req := token.NewRequest(nil, "an_anchor")
	req.Actions.Actions = []*driver.TypedAction{
		{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")},
	}
	req.Metadata.Actions = []*driver.ActionMetadataEntry{
		{
			ActionID: 0,
			IssueMetadata: &driver.IssueMetadata{
				Issuer: driver.AuditableIdentity{
					Identity: input.RequestIssuer,
				},
			},
		},
	}
	if len(input.ExtraTransferSender) != 0 {
		req.Actions.Actions = append(req.Actions.Actions, &driver.TypedAction{
			Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer"),
		})
		req.Metadata.Actions = append(req.Metadata.Actions, &driver.ActionMetadataEntry{
			ActionID: 1,
			TransferMetadata: &driver.TransferMetadata{
				Inputs: []*driver.TransferInputMetadata{
					{Senders: []*driver.AuditableIdentity{{Identity: input.ExtraTransferSender}}},
				},
			},
		})
	}
	tms.NewRequestReturns(req, nil)

	storage := &mock2.Storage{}
	storage.AppendReturns(nil)
	storageProvider := &mock2.StorageProvider{}
	storageProvider.GetStorageReturns(storage, nil)

	networkIdentityProvider := &mock2.NetworkIdentityProvider{}
	nis := &mock2.NetworkIdentitySigner{}
	nis.SignReturns([]byte("an_ack_signature"), nil)
	networkIdentityProvider.GetSignerReturns(nis, nil)

	limits := utils.DefaultResourceLimits()
	if input.Limits != nil {
		limits = *input.Limits
	}
	var limitsProvider utils.ResourceLimitsProvider = utils.StaticResourceLimits(limits)

	// Resolve services by their requested type rather than by call order, so the
	// stub is robust to additional GetService lookups (e.g. envelope metrics).
	getService := func(v any) (any, error) {
		rt, ok := v.(reflect.Type)
		if !ok {
			return nil, errors.Errorf("unexpected service request [%T]", v)
		}
		switch rt.String() {
		case "*dep.TokenManagementServiceProvider":
			return tmsp, nil
		case "*dep.NetworkProvider":
			return np, nil
		case "*dep.NetworkIdentityProvider":
			return networkIdentityProvider, nil
		case "*endpoint.Service":
			return &endpoint.Service{}, nil
		case "*ttx.StorageProvider":
			return storageProvider, nil
		case "*token.ResourceLimitsProvider":
			return limitsProvider, nil
		case "*session.EnvelopeMetrics":
			return nil, errors.New("envelope metrics not registered in test")
		default:
			return nil, errors.Errorf("unexpected service request [%s]", rt.String())
		}
	}

	baseCtx := t.Context()
	if input.CancelledContext {
		var cancel context.CancelFunc
		baseCtx, cancel = context.WithCancel(baseCtx)
		cancel() // immediately cancelled
	}

	ctx := &mock2.Context{}
	ctx.SessionReturns(session)
	ctx.ContextReturns(baseCtx)
	ctx.GetServiceStub = getService
	tx, err := ttx.NewTransaction(ctx, []byte("a_signer"))
	require.NoError(t, err)

	ctx = &mock2.Context{}
	ctx.SessionReturns(session)
	ctx.ContextReturns(baseCtx)
	ctx.GetServiceStub = getService

	txRaw, err := tx.Bytes(baseCtx)
	require.NoError(t, err)

	// Whether to queue messages in the channel depends on the scenario being tested:
	//
	//  CancelledContext=true,  SigRequestOnly=false:
	//    → no messages queued; both phase-1 and phase-2 receives unblock immediately
	//      via ctx.Done() (tests phase-1 timeout / context-cancellation).
	//
	//  CancelledContext=true,  SigRequestOnly=true:
	//    → only the sig-request is queued so phase-1 reads from the buffer without
	//      blocking; phase-2 finds an empty channel + done context
	//      (tests phase-2 timeout / context-cancellation).
	//
	//  CancelledContext=false, SigRequestOnly=false  (default "success" path):
	//    → both messages queued.
	//
	//  CancelledContext=false, SigRequestOnly=true:
	//    → only sig-request queued; phase-2 blocks until timer fires (not useful in
	//      unit tests, reserved for live testing).
	if input.QueueNothing {
		// the test feeds the channel itself
	} else if len(input.SignatureRequests) != 0 {
		for _, signer := range input.SignatureRequests {
			ch <- &view.Message{
				Payload: mustEnvelopeBytes(t, ttx.TypeSignatureRequest, &ttx.SignatureRequest{Signer: view.Identity(signer)}),
			}
		}
	} else if !input.CancelledContext || input.SigRequestOnly {
		signatureRequest := &ttx.SignatureRequest{
			Signer: view.Identity(input.IssuerIdentity),
		}
		ch <- &view.Message{
			Payload: mustEnvelopeBytes(t, ttx.TypeSignatureRequest, signatureRequest),
		}
	}
	if !input.CancelledContext && !input.SigRequestOnly && !input.QueueNothing {
		// then the transaction
		ch <- &view.Message{
			Payload: mustEnvelopeBytes(t, ttx.TypeTransaction, &ttx.TransactionPayload{Raw: txRaw}),
		}
	}

	ctx.RunViewStub = func(v view.View, option ...view.RunViewOption) (any, error) {
		return v.Call(ctx)
	}

	c := &TestEndorseViewContext{
		ctx:             ctx,
		tx:              tx,
		storage:         storage,
		storageProvider: storageProvider,
		session:         session,
		ch:              ch,
		txRaw:           txRaw,
		tms:             tms,
		tokenIP:         tokenIP,
	}

	return c
}

func newEndorseTestManagementService(t *testing.T, tmsID token.TMSID, issuer token.Identity) *token.ManagementService {
	t.Helper()
	drvTMS := &mock.TokenManagerService{}
	pp := &mock.PublicParameters{}
	ppm := &mock.PublicParamsManager{}
	ppm.PublicParametersReturns(pp)
	drvTMS.PublicParamsManagerReturns(ppm)

	ia := &mock.IssueAction{}
	ia.GetIssuerReturns(issuer)
	is := &mock.IssueService{}
	is.DeserializeIssueActionReturns(ia, nil)
	drvTMS.IssueServiceReturns(is)

	ta := &mock.TransferAction{}
	ta.NumInputsReturns(1)
	ta.IsGraphHidingReturns(true)
	ts := &mock.TransferService{}
	ts.DeserializeTransferActionReturns(ta, nil)
	drvTMS.TransferServiceReturns(ts)

	ws := &mock.WalletService{}
	ws.GetEIDAndRHReturns("eid", "rh", nil)
	drvTMS.WalletServiceReturns(ws)

	vp := &mock3.VaultProvider{}
	vault := &mock.Vault{}
	qe := &mock.QueryEngine{}
	vault.QueryEngineReturns(qe)
	vp.VaultReturns(vault, nil)

	res, err := token.NewManagementService(tmsID, drvTMS, nil, vp, nil, nil)
	require.NoError(t, err)

	return res
}

type endorseViewTestCase struct {
	name          string
	prepare       func() *TestEndorseViewContext
	expectError   bool
	errorContains string
	expectErr     error
	verify        func(*TestEndorseViewContext, any)
}

func TestEndorseView(t *testing.T) {
	testCases := []endorseViewTestCase{
		{
			name: "transaction is nil",
			prepare: func() *TestEndorseViewContext {
				c := newTestEndorseViewContext(t, nil)
				c.tx = nil
				c.options = nil

				return c
			},
			expectError:   true,
			errorContains: "transaction is nil",
			expectErr:     ttx.ErrInvalidInput,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
		{
			name: "success",
			prepare: func() *TestEndorseViewContext {
				c := newTestEndorseViewContext(t, nil)

				return c
			},
			expectError: false,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 2, ctx.session.SendCallCount())
				_, msg := ctx.session.SendArgsForCall(0)
				var signaturePayload ttx.SignaturePayload
				require.NoError(t, json.Unmarshal(mustUnwrapBody(t, msg, ttx.TypeSignature), &signaturePayload))
				assert.Equal(t, []byte("a_token_sigma"), signaturePayload.Signature)
				_, msg = ctx.session.SendArgsForCall(1)
				require.NoError(t, json.Unmarshal(mustUnwrapBody(t, msg, ttx.TypeSignature), &signaturePayload))
				assert.Equal(t, []byte("an_ack_signature"), signaturePayload.Signature)
			},
		},
		{
			name: "failed storage append",
			prepare: func() *TestEndorseViewContext {
				c := newTestEndorseViewContext(t, nil)
				c.storage.AppendReturns(errors.Errorf("pineapple"))

				return c
			},
			expectError:   true,
			errorContains: "pineapple",
			expectErr:     ttx.ErrStorage,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
		{
			// Regression test for issue #2066: a storage failure while checking whether a
			// required signer is "me" must abort endorsement, not be flattened into a
			// confident "not me" that silently drops the signer from the required set.
			name: "IsMe storage failure aborts endorsement",
			prepare: func() *TestEndorseViewContext {
				return newTestEndorseViewContext(t, &TestEndorseViewContextInput{
					IsMeErr: errors.New("storage unavailable"),
				})
			},
			expectError:   true,
			errorContains: "failed checking if signer",
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
		{
			// Regression test for issue #2501: a signer typed as multisig whose body does not
			// decode must abort endorsement instead of being handled as a plain signer.
			name: "malformed multisig signer aborts endorsement",
			prepare: func() *TestEndorseViewContext {
				return newTestEndorseViewContext(t, &TestEndorseViewContextInput{
					RequestIssuer: mustWrapWithType(t, multisig.Multisig, []byte("not a multi identity")),
				})
			},
			expectError:   true,
			errorContains: "failed unwrapping multi-sig identity",
			expectErr:     ttx.ErrHandlingSignatureRequests,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
		{
			// Same as above for a policy identity (issue #2501).
			name: "malformed policy signer aborts endorsement",
			prepare: func() *TestEndorseViewContext {
				return newTestEndorseViewContext(t, &TestEndorseViewContextInput{
					RequestIssuer: mustWrapWithType(t, boolpolicy.Policy, []byte("not a policy identity")),
				})
			},
			expectError:   true,
			errorContains: "failed unwrapping policy identity",
			expectErr:     ttx.ErrHandlingSignatureRequests,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
		{
			name: "wrong identity in signature request",
			prepare: func() *TestEndorseViewContext {
				c := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
					IssuerIdentity: []byte("another_issuer"),
				})

				return c
			},
			expectError:   true,
			errorContains: "is not an outstanding required signer",
			expectErr:     ttx.ErrSignerIdentityMismatch,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
		{
			name: "received transaction is different",
			prepare: func() *TestEndorseViewContext {
				c := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
					IssuerIdentity: []byte("another_issuer"),
				})

				return c
			},
			expectError:   true,
			errorContains: "is not an outstanding required signer",
			expectErr:     ttx.ErrSignerIdentityMismatch,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
		// --- Timeout / context-cancellation tests ---
		//
		// Each of the two blocking receive points inside EndorseView is guarded by
		// a session.S select that also watches ctx.Done().  By passing an already-
		// cancelled context the tests run instantly instead of waiting the hardcoded
		// 1-minute / 4-minute per-phase deadlines.
		{
			// Phase 1: waiting for the signature request from the initiator.
			// The channel is empty and the context is cancelled → ErrContextDone.
			name: "context cancelled while waiting for signature request",
			prepare: func() *TestEndorseViewContext {
				c := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
					CancelledContext: true,
				})

				return c
			},
			expectError: true,
			// The error is wrapped as "failed reading signature request: ctx done …"
			// and joined with ErrHandlingSignatureRequests.
			expectErr: ttx.ErrHandlingSignatureRequests,
			verify: func(ctx *TestEndorseViewContext, _ any) {
				// No signature was sent back because the receive failed before signing.
				assert.Equal(t, 0, ctx.session.SendCallCount())
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			runEndorseViewTestCase(t, tc)
		})
	}
}

func runEndorseViewTestCase(t *testing.T, tc endorseViewTestCase) {
	t.Helper()
	testCtx := tc.prepare()
	v := ttx.NewEndorseView(testCtx.tx)
	txBoxed, err := v.Call(testCtx.ctx)
	if tc.expectError {
		require.Error(t, err)
		if len(tc.errorContains) != 0 {
			assert.Contains(t, err.Error(), tc.errorContains)
		}
		if tc.expectErr != nil {
			require.ErrorIs(t, err, tc.expectErr)
		}

		return
	}

	require.NoError(t, err)
	if tc.verify != nil {
		tc.verify(testCtx, txBoxed)
	}
}

// TestEndorseView_EndorsedTxContextCancellation verifies phase 2 of EndorseView:
// after the responder has signed and sent back the signature, the initiator goes
// silent (never distributes the endorsed transaction).  A context that is
// cancelled while the view is blocking on the second receive must unblock the
// view and return an error.
//
// Implementation note: EndorseView.receiveTransaction calls ReceiveTransaction
// which ultimately calls session.S.ReceiveRawWithTimeout.  That helper's select
// simultaneously watches the message channel and ctx.Done(), so cancelling the
// context is sufficient to surface the error without waiting for the 4-minute
// hardcoded deadline.
//
// We cancel the context from a separate goroutine, after the sig-request
// message has been consumed from the buffered channel, to avoid the non-
// deterministic select race that would arise if ctx.Done() were already closed
// when the first receive executes.
func TestEndorseView_EndorsedTxContextCancellation(t *testing.T) {
	// Build the context with a live (non-cancelled) base context; SigRequestOnly
	// ensures only the signature-request message is placed in the channel.
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		SigRequestOnly: true,
	})

	// Replace the view context's context.Context() with one we can cancel.
	cancelCtx, cancel := context.WithCancel(t.Context())

	// Cancel after the first send (the token signature) has been recorded on the
	// mock session.  We watch the call count from a goroutine and cancel as soon
	// as phase 1 completes; phase 2 will then find a done context.
	go func() {
		for testCtx.session.SendCallCount() == 0 {
			// busy-spin with a yield so the main goroutine can progress
			// (in practice this exits after microseconds)
		}
		cancel()
	}()

	testCtx.ctx.ContextReturns(cancelCtx)

	v := ttx.NewEndorseView(testCtx.tx)
	_, err := v.Call(testCtx.ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed receiving transaction",
		"error should indicate failure during endorsed-tx receive phase")
	// Phase 1 signature was sent before the context was cancelled.
	assert.GreaterOrEqual(t, testCtx.session.SendCallCount(), 1,
		"token signature must have been sent before context cancellation")
}

// mustWrapWithType wraps raw as a typed identity of the given type, without checking that raw is a
// valid body for that type.
func mustWrapWithType(t *testing.T, idType identity.Type, raw []byte) token.Identity {
	t.Helper()
	id, err := identity.WrapWithType(idType, raw)
	require.NoError(t, err)

	return id
}

// Two required signers are derived but only one request is sent, as WithPolicySigners does.
func TestEndorseView_InitiatorSendsFewerSignatureRequests(t *testing.T) {
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		ExtraTransferSender: token.Identity("a_sender"),
	})

	v := ttx.NewEndorseView(testCtx.tx)
	done := make(chan error, 1)
	go func() { _, err := v.Call(testCtx.ctx); done <- err }()

	select {
	case err := <-done:
		require.NoError(t, err, "endorsement must complete when the initiator sends fewer requests")
	case <-time.After(20 * time.Second):
		t.Fatal("endorsement blocked waiting for a signature request the initiator never sends")
	}

	// one token signature, then the ack
	assert.Equal(t, 2, testCtx.session.SendCallCount())
	_, msg := testCtx.session.SendArgsForCall(0)
	var signaturePayload ttx.SignaturePayload
	require.NoError(t, json.Unmarshal(mustUnwrapBody(t, msg, ttx.TypeSignature), &signaturePayload))
	assert.Equal(t, []byte("a_token_sigma"), signaturePayload.Signature)
	_, msg = testCtx.session.SendArgsForCall(1)
	require.NoError(t, json.Unmarshal(mustUnwrapBody(t, msg, ttx.TypeSignature), &signaturePayload))
	assert.Equal(t, []byte("an_ack_signature"), signaturePayload.Signature)
}

// A cross-phase signer is asked twice, so occurrences must be counted, not deduplicated.
func TestEndorseView_SameSignerAcrossIssueAndTransfer(t *testing.T) {
	issuer := token.Identity("an_issuer")
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		IssuerIdentity:      issuer,
		RequestIssuer:       issuer,
		ExtraTransferSender: issuer,
		SignatureRequests:   []token.Identity{issuer, issuer},
	})

	v := ttx.NewEndorseView(testCtx.tx)
	_, err := v.Call(testCtx.ctx)
	require.NoError(t, err)

	// two token signatures, then the ack
	assert.Equal(t, 3, testCtx.session.SendCallCount())
	for i := range 2 {
		_, msg := testCtx.session.SendArgsForCall(i)
		var payload ttx.SignaturePayload
		require.NoError(t, json.Unmarshal(mustUnwrapBody(t, msg, ttx.TypeSignature), &payload))
		assert.Equal(t, []byte("a_token_sigma"), payload.Signature, "signature %d", i)
	}
}

// Each request arrives within the budget, but together they exceed it: the collection must time out.
// A fake clock advances 0.6 budget per read, so the outcome does not depend on scheduling.
func TestEndorseView_SignatureCollectionSharesOneDeadline(t *testing.T) {
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		ExtraTransferSender: token.Identity("a_sender"),
		QueueNothing:        true,
	})
	for _, msg := range [][]byte{
		mustEnvelopeBytes(t, ttx.TypeSignatureRequest, &ttx.SignatureRequest{Signer: view.Identity(token.Identity("an_issuer"))}),
		mustEnvelopeBytes(t, ttx.TypeSignatureRequest, &ttx.SignatureRequest{Signer: view.Identity(token.Identity("a_sender"))}),
		mustEnvelopeBytes(t, ttx.TypeTransaction, &ttx.TransactionPayload{Raw: testCtx.txRaw}),
	} {
		testCtx.ch <- &view.Message{Payload: msg}
	}

	const budget = time.Minute
	base := time.Now()
	reads := 0
	v := ttx.NewEndorseView(testCtx.tx)
	ttx.SetEndorseViewReceiveBudget(v, budget)
	// reads: deadline set at 0, first receive at 0.6 budget, second receive at 1.2 budget
	ttx.SetEndorseViewClock(v, func() time.Time {
		now := base.Add(time.Duration(reads) * budget * 6 / 10)
		reads++

		return now
	})
	_, err := v.Call(testCtx.ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, ttx.ErrHandlingSignatureRequests)
	require.ErrorIs(t, err, utilsession.ErrTimeout)
	require.ErrorIs(t, err, ttx.ErrTimeout)
	// only the first request was answered
	assert.Equal(t, 1, testCtx.session.SendCallCount())
}

// A message that is neither a request nor the distributed transaction is a signature-request failure.
func TestEndorseView_UnexpectedMessageTypeDuringCollection(t *testing.T) {
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{QueueNothing: true})
	testCtx.ch <- &view.Message{
		Payload: mustEnvelopeBytes(t, ttx.TypeSignature, &ttx.SignaturePayload{Signature: []byte("a_sigma")}),
	}

	_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, ttx.ErrHandlingSignatureRequests)
	require.ErrorIs(t, err, jsession.ErrTypeMismatch)
	assert.Equal(t, 0, testCtx.session.SendCallCount())
}

// Two signers on this node are asked over one session, then the transaction is distributed on it.
func TestEndorseView_TwoSignersOnOneSession(t *testing.T) {
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		ExtraTransferSender: token.Identity("a_sender"),
		SignatureRequests:   []token.Identity{token.Identity("an_issuer"), token.Identity("a_sender")},
	})

	_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
	require.NoError(t, err)
	// two token signatures, then the ack
	assert.Equal(t, 3, testCtx.session.SendCallCount())
}

// nestedMultisig wraps leaf in depth levels of multisig.
func nestedMultisig(t *testing.T, leaf token.Identity, depth int) token.Identity {
	t.Helper()
	id := leaf
	for range depth {
		var err error
		id, err = multisig.WrapIdentities(id)
		require.NoError(t, err)
	}

	return id
}

// The responder expands required signers under the node's configured depth, not the default.
func TestEndorseView_ConfiguredIdentityDepth(t *testing.T) {
	leaf := token.Identity("an_issuer")
	deep := utils.DefaultResourceLimits().MaxIdentityDepth + 1
	limits := utils.DefaultResourceLimits()
	limits.MaxIdentityDepth = deep + 2

	t.Run("configured depth admits the identity", func(t *testing.T) {
		testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
			RequestIssuer:     nestedMultisig(t, leaf, deep),
			SignatureRequests: []token.Identity{leaf},
			Limits:            &limits,
		})
		_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
		require.NoError(t, err)
	})
	t.Run("default depth rejects the identity", func(t *testing.T) {
		testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
			RequestIssuer:     nestedMultisig(t, leaf, deep),
			SignatureRequests: []token.Identity{leaf},
		})
		_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
		require.ErrorIs(t, err, driver2.ErrIdentityNestingTooDeep)
	})
}

// A node without a resource limits provider expands required signers under the default limits.
func TestEndorseView_MissingResourceLimitsProvider(t *testing.T) {
	withoutProvider := func(testCtx *TestEndorseViewContext) {
		base := testCtx.ctx.GetServiceStub
		testCtx.ctx.GetServiceStub = func(v any) (any, error) {
			if rt, ok := v.(reflect.Type); ok && rt == reflect.TypeFor[*utils.ResourceLimitsProvider]() {
				return nil, errors.New("not registered")
			}

			return base(v)
		}
	}

	t.Run("plain signer is endorsed", func(t *testing.T) {
		testCtx := newTestEndorseViewContext(t, nil)
		withoutProvider(testCtx)
		_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
		require.NoError(t, err)
	})
	t.Run("default depth still applies", func(t *testing.T) {
		leaf := token.Identity("an_issuer")
		testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
			RequestIssuer:     nestedMultisig(t, leaf, utils.DefaultResourceLimits().MaxIdentityDepth+1),
			SignatureRequests: []token.Identity{leaf},
		})
		withoutProvider(testCtx)
		_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
		require.ErrorIs(t, err, driver2.ErrIdentityNestingTooDeep)
	})
}

// The responder rejects a composite signer with more components than the configured bound,
// before signing anything.
func TestEndorseView_ConfiguredIdentityComponents(t *testing.T) {
	leaf := token.Identity("an_issuer")
	ms, err := multisig.WrapIdentities(leaf, token.Identity("bob"), token.Identity("carol"))
	require.NoError(t, err)
	limits := utils.DefaultResourceLimits()
	limits.MaxIdentityComponents = 2

	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		RequestIssuer:     ms,
		SignatureRequests: []token.Identity{leaf},
		Limits:            &limits,
	})
	_, err = ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
	require.ErrorIs(t, err, driver2.ErrTooManyIdentityComponents)
	assert.Equal(t, 0, testCtx.session.SendCallCount())
}

// A received request for a signer this node did not derive fails at once, instead of
// waiting for a transaction the initiator never sends.
func TestEndorseView_ReceivedRequestForNoRequiredSigner(t *testing.T) {
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{QueueNothing: true})
	testCtx.tokenIP.IsMeReturns(false, nil)
	testCtx.tx.FromSignatureRequest = &ttx.SignatureRequest{Signer: view.Identity(token.Identity("an_issuer"))}

	v := ttx.NewEndorseView(testCtx.tx)
	ttx.SetEndorseViewReceiveBudget(v, 5*time.Second)
	_, err := v.Call(testCtx.ctx)
	require.ErrorIs(t, err, ttx.ErrSignerIdentityMismatch)
	require.NotErrorIs(t, err, ttx.ErrTimeout)
	assert.Equal(t, 0, testCtx.session.SendCallCount())
}

// The mismatch error counts outstanding requests, not distinct signers.
func TestEndorseView_MismatchReportsOutstandingCount(t *testing.T) {
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		ExtraTransferSender: token.Identity("a_sender"),
		SignatureRequests:   []token.Identity{token.Identity("an_issuer"), token.Identity("a_stranger")},
	})

	_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, ttx.ErrSignerIdentityMismatch)
	assert.Contains(t, err.Error(), "[1] still pending")
}

// The wait for distribution uses the time left on the collection deadline, not a fresh budget.
func TestEndorseView_DistributionSharesCollectionDeadline(t *testing.T) {
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{SigRequestOnly: true})

	v := ttx.NewEndorseView(testCtx.tx)
	ttx.SetEndorseViewReceiveBudget(v, 500*time.Millisecond)
	done := make(chan error, 1)
	go func() { _, err := v.Call(testCtx.ctx); done <- err }()

	select {
	case err := <-done:
		require.ErrorIs(t, err, ttx.ErrTimeout)
		require.ErrorIs(t, err, utilsession.ErrTimeout)
		assert.Contains(t, err.Error(), "failed receiving transaction")
	case <-time.After(20 * time.Second):
		t.Fatal("distribution receive did not honour the collection deadline")
	}
	assert.Equal(t, 1, testCtx.session.SendCallCount(), "only the token signature is sent")
}

// A signature request beyond the derived signers is rejected, not taken for the distributed transaction.
func TestEndorseView_ExtraSignatureRequestRejected(t *testing.T) {
	issuer := token.Identity("an_issuer")
	testCtx := newTestEndorseViewContext(t, &TestEndorseViewContextInput{
		IssuerIdentity:    issuer,
		SignatureRequests: []token.Identity{issuer, issuer},
	})

	_, err := ttx.NewEndorseView(testCtx.tx).Call(testCtx.ctx)
	require.ErrorIs(t, err, ttx.ErrSignerIdentityMismatch)
	assert.Equal(t, 1, testCtx.session.SendCallCount(), "no ack for the extra request")
}

// An expired deadline times out even when a request is already queued.
func TestEndorseView_ExpiredDeadlineTimesOut(t *testing.T) {
	for range 50 {
		testCtx := newTestEndorseViewContext(t, nil)
		v := ttx.NewEndorseView(testCtx.tx)
		// a negative budget puts the deadline in the past, whatever the clock resolution
		ttx.SetEndorseViewReceiveBudget(v, -time.Second)

		_, err := v.Call(testCtx.ctx)
		require.ErrorIs(t, err, ttx.ErrTimeout)
		require.Equal(t, 0, testCtx.session.SendCallCount())
	}
}
