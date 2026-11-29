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

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	mock2 "github.com/LFDT-Panurus/panurus/token/services/ttx/dep/mock"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	epmock "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// remoteNodeHarness wires remote signers that the endpoint service resolves to one node.
type remoteNodeHarness struct {
	testCtx *TestEndorseViewContext
	view    *ttx.CollectEndorsementsView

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
	es, err := endpoint.NewService(bs)
	require.NoError(t, err)
	for i, n := range []view.Identity{node, view.Identity("another_node_identity")} {
		_, err = es.AddResolver(fmt.Sprintf("node%d", i), "", map[string]string{"P2P": fmt.Sprintf("localhost:%d", i+1)}, nil, n)
		require.NoError(t, err)
	}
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
func (h *remoteNodeHarness) setLimits(limits driver.ResourceLimits) {
	base := h.testCtx.ctx.GetServiceStub
	h.testCtx.ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt == reflect.TypeFor[*driver.ResourceLimitsProvider]() {
			return driver.ResourceLimitsProvider(driver.StaticResourceLimits(limits)), nil
		}

		return base(v)
	}
}

func acceptAll(context.Context, view.Identity) (token.Verifier, error) {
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

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{alice, bob}, acceptAll)
	require.NoError(t, err)
	assert.Equal(t, []byte("a_sigma"), sigmas[alice.UniqueID()])
	assert.Equal(t, []byte("a_sigma"), sigmas[bob.UniqueID()])

	require.Len(t, h.sessions, 1, "one session per node")
	require.Equal(t, 2, h.sessions[0].SendCallCount(), "both requests on that session")
	for i, want := range []view.Identity{alice, bob} {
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
		if id.Equal(bob) {
			return view.Identity("another_node_identity"), nil
		}

		return view.Identity("a_node_identity"), nil
	})

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{alice, bob}, acceptAll)
	require.NoError(t, err)
	assert.Len(t, sigmas, 2)
	require.Len(t, h.sessions, 2)
	assert.ElementsMatch(t, []view.Identity{alice, bob}, h.parties)
	for _, s := range h.sessions {
		assert.Equal(t, 1, s.SendCallCount())
	}
}

// A signer whose node cannot be resolved is still asked, on its own session.
func TestCollectEndorsements_UnresolvedSignerGetsItsOwnSession(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		if id.Equal(bob) {
			return nil, errors.New("no binding")
		}

		return view.Identity("a_node_identity"), nil
	})

	sigmas, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{alice, bob}, acceptAll)
	require.NoError(t, err)
	assert.Len(t, sigmas, 2)
	require.Len(t, h.sessions, 2)
	assert.ElementsMatch(t, []view.Identity{alice, bob}, h.parties)
}

// A failed session to a node fails the collection and names the party.
func TestCollectEndorsements_NodeSessionFailure(t *testing.T) {
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	h.testCtx.ctx.GetSessionReturns(nil, errors.New("no route"))
	h.testCtx.ctx.GetSessionStub = nil
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{alice}, acceptAll)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed getting session for party")
	assert.Contains(t, err.Error(), "no route")
}

// The initiator bounds composite-signer recursion by the node's configured depth.
func TestCollectEndorsements_IdentityDepthBound(t *testing.T) {
	leaf := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	deep := driver.DefaultResourceLimits().MaxIdentityDepth + 1

	t.Run("default depth rejects the identity", func(t *testing.T) {
		h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
		_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{nestedMultisig(t, leaf, deep)}, acceptAll)
		require.ErrorIs(t, err, driver.ErrIdentityNestingTooDeep)
		assert.Empty(t, h.sessions, "no request is sent")
	})
	t.Run("configured depth admits the identity", func(t *testing.T) {
		limits := driver.DefaultResourceLimits()
		limits.MaxIdentityDepth = deep + 2
		h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
		h.setLimits(limits)
		_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{nestedMultisig(t, leaf, deep)}, acceptAll)
		require.NoError(t, err)
		assert.Len(t, h.sessions, 1)
	})
}

// A provider that cannot resolve the limits fails the collection before any request.
func TestCollectEndorsements_ResourceLimitsError(t *testing.T) {
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"))
	base := h.testCtx.ctx.GetServiceStub
	h.testCtx.ctx.GetServiceStub = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt == reflect.TypeFor[*driver.ResourceLimitsProvider]() {
			return driver.ResourceLimitsProvider(failingLimits{}), nil
		}

		return base(v)
	}
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{alice}, acceptAll)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed resolving resource limits")
	assert.Empty(t, h.sessions)
}

type failingLimits struct{}

func (failingLimits) ResourceLimits() (driver.ResourceLimits, error) {
	return driver.ResourceLimits{}, errors.New("bad config")
}

// Once the collection fails, a node's worker sends no further requests.
func TestCollectEndorsements_AbandonedNodeWorkerStops(t *testing.T) {
	alice := mustWrapWithType(t, driver.X509IdentityType, []byte("alice"))
	bob := mustWrapWithType(t, driver.X509IdentityType, []byte("bob"))
	carol := mustWrapWithType(t, driver.X509IdentityType, []byte("carol"))
	h := newRemoteNodeHarness(t, view.Identity("a_node_identity"), func(id view.Identity) (view.Identity, error) {
		if id.Equal(carol) {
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
		if party.Equal(carol) {
			<-firstSent

			return nil, errors.New("no route")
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

	_, err := ttx.RequestSignatures(h.view, h.testCtx.ctx, []view.Identity{alice, bob, carol}, acceptAll)
	require.ErrorContains(t, err, "no route")
	close(release)

	h.mu.Lock()
	s := nodeX
	h.mu.Unlock()
	require.NotNil(t, s)
	require.Never(t, func() bool { return s.SendCallCount() > 1 }, 500*time.Millisecond, 10*time.Millisecond,
		"bob must not be asked after the collection failed")
}
