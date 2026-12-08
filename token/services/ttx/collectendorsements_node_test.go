/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	mock2 "github.com/LFDT-Panurus/panurus/internal/mock/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	driver2 "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	epmock "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ghostNode names a resolver registered without an identity.
const ghostNode = "ghost_node"

// remoteNodeHarness wires remote signers that the endpoint service resolves to one node.
type remoteNodeHarness struct {
	testCtx  *TestEndorseViewContext
	view     *ttx.CollectEndorsementsView
	bindings *epmock.BindingStore

	mu       sync.Mutex
	sessions []*mock2.Session
	parties  []view.Identity
}

// newRemoteNodeHarness binds every identity to node; nodeOf, when set, overrides the binding.
func newRemoteNodeHarness(t *testing.T, node view.Identity, nodeOf ...func(view.Identity) (view.Identity, error)) *remoteNodeHarness {
	t.Helper()
	h := &remoteNodeHarness{testCtx: newTestEndorseViewContext(t, nil)}

	// no local or external signer: every signer is remote
	h.testCtx.tokenIP.GetSignerReturns(nil, errors.New("no local signer"))
	ws := &mock.WalletService{}
	ws.OwnerWalletReturns(nil, errors.New("no wallet"))
	ws.GetAuditInfoReturns([]byte("an_audit_info"), nil)
	ws.GetEnrollmentIDReturns("an_eid", nil)
	h.testCtx.tms.WalletManagerReturns(token.NewWalletManager(ws))

	// every identity is bound to node
	bs := &epmock.BindingStore{}
	bs.GetLongTermReturns(node, nil)
	if len(nodeOf) != 0 {
		bs.GetLongTermStub = func(_ context.Context, id view.Identity) (view.Identity, error) { return nodeOf[0](id) }
	}
	h.bindings = bs
	es, err := endpoint.NewService(bs)
	require.NoError(t, err)
	for i, n := range []view.Identity{node, view.Identity("another_node_identity")} {
		_, err = es.AddResolver(fmt.Sprintf("node%d", i), "", "", map[string]string{"P2P": fmt.Sprintf("localhost:%d", i+1)}, nil, n)
		require.NoError(t, err)
	}
	// a resolver without an identity: Resolve returns an empty identity and no error
	_, err = es.AddResolver(ghostNode, "", "", map[string]string{"P2P": "localhost:3"}, nil, nil)
	require.NoError(t, err)
	base := h.testCtx.ctx.GetServiceStub
	h.testCtx.ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt == reflect.TypeFor[*endpoint.Service]() {
			return es, nil
		}

		return base(v)
	}

	// each session answers every message with a signature
	h.testCtx.ctx.GetSessionStub = func(_ view.View, party view.Identity, _ ...view.View) (view.Session, error) {
		s := &mock2.Session{}
		ch := make(chan *view.Message, 8)
		s.ReceiveReturns(ch)
		s.SendStub = func(context.Context, []byte) error {
			ch <- &view.Message{Payload: mustEnvelopeBytes(t, ttx.TypeSignature, &ttx.SignaturePayload{Signature: []byte("a_sigma")})}

			return nil
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.sessions = append(h.sessions, s)
		h.parties = append(h.parties, party)

		return s, nil
	}

	h.view = ttx.NewCollectEndorsementsView(h.testCtx.tx)

	return h
}

// setLimits makes the context serve limits as the node's configured resource limits.
func (h *remoteNodeHarness) setLimits(limits utils.ResourceLimits) {
	base := h.testCtx.ctx.GetServiceStub
	h.testCtx.ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt == reflect.TypeFor[*utils.ResourceLimitsProvider]() {
			return utils.ResourceLimitsProvider(utils.StaticResourceLimits(limits)), nil
		}

		return base(v)
	}
}

func acceptAll(context.Context, token.Identity) (token.Verifier, error) {
	return &mock.Verifier{}, nil
}

// Distribution sends one message per node: signers on one node share a single entry.
func TestCollectEndorsements_DistributionIsPerNode(t *testing.T) {
	node := view.Identity("a_node_identity")
	h := newRemoteNodeHarness(t, node)

	longTerms, err := ttx.DistributionLongTerms(h.view, h.testCtx.ctx, []view.Identity{view.Identity("alice"), view.Identity("bob")})
	require.NoError(t, err)
	require.Len(t, longTerms, 1)
	assert.Equal(t, node, longTerms[0])
}

// Signers on one node are asked over one session, so the responder that receives
// distribution is the one that answered every request.
func TestCollectEndorsements_SignersOnOneNodeShareASession(t *testing.T) {
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice), view.Identity(bob)}, acceptAll)
	require.NoError(t, err)
	assert.Equal(t, []byte("a_sigma"), sigmas[alice.UniqueID()])
	assert.Equal(t, []byte("a_sigma"), sigmas[bob.UniqueID()])

	require.Len(t, h.sessions, 1, "one session per node")
	require.Equal(t, 2, h.sessions[0].SendCallCount(), "both requests on that session")
	for i, want := range []view.Identity{view.Identity(alice), view.Identity(bob)} {
		_, raw := h.sessions[0].SendArgsForCall(i)
		var req ttx.SignatureRequest
		require.NoError(t, json.Unmarshal(mustUnwrapBody(t, raw, ttx.TypeSignatureRequest), &req))
		assert.Equal(t, want, req.Signer, "request %d", i)
	}
}

// Signers on different nodes are asked over one session each.
func TestCollectEndorsements_SignersOnTwoNodesGetOneSessionEach(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		if id.Equal(view.Identity(bob)) {
			return view.Identity("another_node_identity"), nil
		}

		return view.Identity("a_node_identity"), nil
	})

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice), view.Identity(bob)}, acceptAll)
	require.NoError(t, err)
	assert.Len(t, sigmas, 2)
	require.Len(t, h.sessions, 2)
	assert.ElementsMatch(t, []view.Identity{view.Identity(alice), view.Identity(bob)}, h.parties)
	for _, s := range h.sessions {
		assert.Equal(t, 1, s.SendCallCount())
	}
}

// A signer whose node cannot be resolved is still asked, on its own session.
func TestCollectEndorsements_UnresolvedSignerGetsItsOwnSession(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		if id.Equal(view.Identity(bob)) {
			return nil, errors.New("no binding")
		}

		return view.Identity("a_node_identity"), nil
	})

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice), view.Identity(bob)}, acceptAll)
	require.NoError(t, err)
	assert.Len(t, sigmas, 2)
	require.Len(t, h.sessions, 2)
	assert.ElementsMatch(t, []view.Identity{view.Identity(alice), view.Identity(bob)}, h.parties)
}

// A failed session to a node fails the collection and names the party.
func TestCollectEndorsements_NodeSessionFailure(t *testing.T) {
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	h.testCtx.ctx.GetSessionReturns(nil, errors.New("no route"))
	h.testCtx.ctx.GetSessionStub = nil
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice)}, acceptAll)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed getting session for party")
	assert.Contains(t, err.Error(), "no route")
}

// The initiator bounds composite-signer recursion by the node's configured depth.
func TestCollectEndorsements_IdentityDepthBound(t *testing.T) {
	leaf := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	deep := utils.DefaultResourceLimits().MaxIdentityDepth + 1

	t.Run("default depth rejects the identity", func(t *testing.T) {
		h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
		_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(nestedMultisig(t, leaf, deep))}, acceptAll)
		require.ErrorIs(t, err, driver2.ErrIdentityNestingTooDeep)
		assert.Empty(t, h.sessions, "no request is sent")
	})
	t.Run("configured depth admits the identity", func(t *testing.T) {
		limits := utils.DefaultResourceLimits()
		limits.MaxIdentityDepth = deep + 2
		h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
		h.setLimits(limits)
		_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(nestedMultisig(t, leaf, deep))}, acceptAll)
		require.NoError(t, err)
		assert.Len(t, h.sessions, 1)
	})
}

// A provider that cannot resolve the limits fails the collection before any request.
func TestCollectEndorsements_ResourceLimitsError(t *testing.T) {
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	base := h.testCtx.ctx.GetServiceStub
	h.testCtx.ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt == reflect.TypeFor[*utils.ResourceLimitsProvider]() {
			return utils.ResourceLimitsProvider(failingLimits{}), nil
		}

		return base(v)
	}
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice)}, acceptAll)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed resolving resource limits")
	assert.Empty(t, h.sessions)
}

// A signer whose node resolves to an empty identity is asked on its own session, not grouped
// with other such signers.
func TestCollectEndorsements_EmptyNodeIdentityGetsItsOwnSession(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(view.Identity) (view.Identity, error) {
		return view.Identity(ghostNode), nil
	})

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice), view.Identity(bob)}, acceptAll)
	require.NoError(t, err)
	assert.Len(t, sigmas, 2)
	require.Len(t, h.sessions, 2)
	assert.ElementsMatch(t, []view.Identity{view.Identity(alice), view.Identity(bob)}, h.parties)
	for _, s := range h.sessions {
		assert.Equal(t, 1, s.SendCallCount())
	}
}

// Groups that get the same session are asked by one worker, in turn, so no two workers
// read one session.
func TestCollectEndorsements_GroupsSharingASessionAreMerged(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		if id.Equal(view.Identity(bob)) {
			return nil, errors.New("no binding")
		}

		return view.Identity("a_node_identity"), nil
	})
	// the context hands out one session for both parties
	shared := &mock2.Session{}
	ch := make(chan *view.Message, 8)
	shared.ReceiveReturns(ch)
	shared.InfoReturns(view.SessionInfo{ID: "a_session"})
	reply := mustEnvelopeBytes(t, ttx.TypeSignature, &ttx.SignaturePayload{Signature: []byte("a_sigma")})
	var inFlight, maxInFlight int
	var mu sync.Mutex
	shared.SendStub = func(context.Context, []byte) error {
		mu.Lock()
		inFlight++
		maxInFlight = max(maxInFlight, inFlight)
		mu.Unlock()
		go func() {
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			inFlight--
			mu.Unlock()
			ch <- &view.Message{Payload: reply}
		}()

		return nil
	}
	h.testCtx.ctx.GetSessionStub = func(view.View, view.Identity, ...view.View) (view.Session, error) { return shared, nil }

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice), view.Identity(bob)}, acceptAll)
	require.NoError(t, err)
	assert.Len(t, sigmas, 2)
	assert.Equal(t, 2, shared.SendCallCount())
	assert.Equal(t, 1, maxInFlight, "requests on one session must not overlap")
}

// The initiator rejects a composite signer with more components than the configured bound,
// before sending any request.
func TestCollectEndorsements_IdentityComponentsBound(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	carol := mustWrapWithType(t, driver.X509IdentityType, []byte("carol"))
	ms, err := multisig.WrapIdentities(alice, bob, carol)
	require.NoError(t, err)
	limits := utils.DefaultResourceLimits()
	limits.MaxIdentityComponents = 2

	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	h.setLimits(limits)
	_, err = ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(ms)}, acceptAll)
	require.ErrorIs(t, err, driver2.ErrTooManyIdentityComponents)
	assert.Empty(t, h.sessions, "no request is sent")

	h = newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	_, err = ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(ms)}, acceptAll)
	require.NoError(t, err, "the default bound admits three components")
}

type failingLimits struct{}

func (failingLimits) ResourceLimits() (utils.ResourceLimits, error) {
	return utils.ResourceLimits{}, errors.New("bad config")
}

// Once the collection fails, a node's worker sends no further requests.
func TestCollectEndorsements_AbandonedNodeWorkerStops(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	carol := mustWrapWithType(t, driver.X509IdentityType, []byte("carol"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		if id.Equal(view.Identity(carol)) {
			return view.Identity("another_node_identity"), nil
		}

		return view.Identity("a_node_identity"), nil
	})

	// alice's reply waits until the collection has returned; carol's node fails at once
	reply := mustEnvelopeBytes(t, ttx.TypeSignature, &ttx.SignaturePayload{Signature: []byte("a_sigma")})
	release := make(chan struct{})
	firstSent := make(chan struct{})
	var once sync.Once
	var nodeX *mock2.Session
	h.testCtx.ctx.GetSessionStub = func(_ view.View, party view.Identity, _ ...view.View) (view.Session, error) {
		if party.Equal(view.Identity(carol)) {
			s := &mock2.Session{}
			s.SendStub = func(context.Context, []byte) error {
				<-firstSent

				return errors.New("no route")
			}

			return s, nil
		}
		s := &mock2.Session{}
		ch := make(chan *view.Message, 8)
		s.ReceiveReturns(ch)
		s.SendStub = func(context.Context, []byte) error {
			once.Do(func() { close(firstSent) })
			go func() {
				<-release
				ch <- &view.Message{Payload: reply}
			}()

			return nil
		}
		h.mu.Lock()
		nodeX = s
		h.mu.Unlock()

		return s, nil
	}

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(alice), view.Identity(bob), view.Identity(carol)}, acceptAll)
	require.ErrorContains(t, err, "no route")
	close(release)

	h.mu.Lock()
	s := nodeX
	h.mu.Unlock()
	require.NotNil(t, s)
	require.Never(t, func() bool { return s.SendCallCount() > 1 }, 500*time.Millisecond, 10*time.Millisecond,
		"bob must not be asked after the collection failed")
}

// Issue #2646: a signer the store cannot resolve is asked on the node of its routing hint, and is
// bound to that node only after its signature verifies.
func TestCollectEndorsements_HintedSignerIsBoundAfterVerifiedSignature(t *testing.T) {
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	hintedNode := view.Identity("another_node_identity")
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		return id, nil // no row: every identity resolves to itself, which is no resolver
	})
	ttx.AddRouteHint(h.testCtx.tx, hintedNode, view.Identity(bob))

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(bob)}, acceptAll)

	require.NoError(t, err)
	assert.Equal(t, []byte("a_sigma"), sigmas[bob.UniqueID()])
	assert.Equal(t, []view.Identity{hintedNode}, h.parties, "the session goes to the hinted node")
	require.Equal(t, 1, h.bindings.PutBindingsCallCount(), "bound once the signature verified")
	_, longTerm, ephemeral := h.bindings.PutBindingsArgsForCall(0)
	assert.Equal(t, hintedNode, longTerm)
	assert.Equal(t, []view.Identity{view.Identity(bob)}, ephemeral)
}

func TestCollectEndorsements_HintedSignerNotBoundWhenSignatureFails(t *testing.T) {
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		return id, nil
	})
	ttx.AddRouteHint(h.testCtx.tx, view.Identity("another_node_identity"), view.Identity(bob))
	rejectAll := func(context.Context, token.Identity) (token.Verifier, error) {
		v := &mock.Verifier{}
		v.VerifyReturns(errors.New("bad signature"))

		return v, nil
	}

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(bob)}, rejectAll)

	require.Error(t, err)
	assert.Equal(t, 0, h.bindings.PutBindingsCallCount(), "an unverified signature must not bind")
}

// A signer the store already resolves keeps its owner: a hint for it is ignored.
func TestCollectEndorsements_HintDoesNotOverrideStore(t *testing.T) {
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	ttx.AddRouteHint(h.testCtx.tx, view.Identity("another_node_identity"), view.Identity(bob))

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{view.Identity(bob)}, acceptAll)

	require.NoError(t, err)
	assert.Equal(t, []view.Identity{view.Identity(bob)}, h.parties, "the store wins over the hint")
	assert.Equal(t, 0, h.bindings.PutBindingsCallCount())
}
