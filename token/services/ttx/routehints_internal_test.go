/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/collections/sets"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// firstOwnerStore is an endpoint.BindingStore that keeps the first owner of an identity (FSC #2446).
type firstOwnerStore struct {
	mu   sync.Mutex
	rows map[string]view.Identity
}

func newFirstOwnerStore() *firstOwnerStore { return &firstOwnerStore{rows: map[string]view.Identity{}} }

func (s *firstOwnerStore) longTerm(e view.Identity) view.Identity {
	if lt, ok := s.rows[e.UniqueID()]; ok {
		return lt
	}

	return e
}

func (s *firstOwnerStore) GetLongTerm(_ context.Context, e view.Identity) (view.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.longTerm(e), nil
}

func (s *firstOwnerStore) HaveSameBinding(_ context.Context, a, b view.Identity) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.longTerm(a).Equal(s.longTerm(b)), nil
}

func (s *firstOwnerStore) PutBindings(_ context.Context, lt view.Identity, es ...view.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range es {
		if _, ok := s.rows[e.UniqueID()]; !ok {
			s.rows[e.UniqueID()] = lt
		}
	}

	return nil
}

func (s *firstOwnerStore) ReplaceBinding(_ context.Context, lt, e view.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[e.UniqueID()] = lt

	return nil
}

func (s *firstOwnerStore) owner(e view.Identity) (view.Identity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lt, ok := s.rows[e.UniqueID()]

	return lt, ok
}

// stubSession is a view.Session that serves only Info.
type stubSession struct {
	view.Session
	id string
}

func (s *stubSession) Info() view.SessionInfo { return view.SessionInfo{ID: s.id} }

// routingContext serves the endpoint service, and records the parties sessions are opened to.
type routingContext struct {
	*fakeViewContext
	mu       sync.Mutex
	sessions []view.Identity
}

func (r *routingContext) Initiator() view.View { return nil }

func (r *routingContext) GetSession(_ view.View, party view.Identity, _ ...view.View) (view.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions = append(r.sessions, party)

	return &stubSession{id: "session-to-" + party.UniqueID()}, nil
}

type routingFixture struct {
	ctx   *routingContext
	store *firstOwnerStore
	es    *endpoint.Service
	view  *CollectEndorsementsView
	// mallory and honest are the long-term identities of two registered nodes
	mallory, honest view.Identity
}

func newRoutingFixture(t *testing.T) *routingFixture {
	t.Helper()
	f := &routingFixture{store: newFirstOwnerStore(), mallory: view.Identity("mallory-node"), honest: view.Identity("honest-node")}
	var err error
	f.es, err = endpoint.NewService(f.store)
	require.NoError(t, err)
	_, err = f.es.AddResolver(t.Context(), endpoint.ResolverSpec{Name: "mallory", ID: f.mallory})
	require.NoError(t, err)
	_, err = f.es.AddResolver(t.Context(), endpoint.ResolverSpec{Name: "honest", ID: f.honest})
	require.NoError(t, err)

	base := &fakeViewContext{t: t}
	base.getService = func(v any) (any, error) {
		if rt, ok := v.(reflect.Type); ok && rt.String() == "*endpoint.Service" {
			return f.es, nil
		}

		return nil, errors.Errorf("unexpected service request [%v]", v)
	}
	f.ctx = &routingContext{fakeViewContext: base}
	f.view = &CollectEndorsementsView{tx: &Transaction{}}

	return f
}

func (f *routingFixture) hint(node view.Identity, ids ...view.Identity) {
	tids := make([]token.Identity, len(ids))
	for i, id := range ids {
		tids[i] = token.Identity(id)
	}
	_ = f.view.tx.hints.Bind(context.Background(), token.Identity(node), tids...)
}

func TestRouteHints_ConflictFailsClosed(t *testing.T) {
	var h routeHints
	require.NoError(t, h.Bind(t.Context(), token.Identity("node-1"), token.Identity("x")))
	require.NoError(t, h.Bind(t.Context(), token.Identity("node-1"), token.Identity("x")))
	n, ok := h.get(view.Identity("x"))
	require.True(t, ok, "the same node claiming twice is not a conflict")
	assert.Equal(t, view.Identity("node-1"), n)

	require.NoError(t, h.Bind(t.Context(), token.Identity("node-2"), token.Identity("x"), token.Identity("y")))
	_, ok = h.get(view.Identity("x"))
	assert.False(t, ok, "two nodes claiming one identity must leave it unroutable")
	// a later claim must not revive a conflicted identity
	require.NoError(t, h.Bind(t.Context(), token.Identity("node-3"), token.Identity("x")))
	_, ok = h.get(view.Identity("x"))
	assert.False(t, ok)
	n, _ = h.get(view.Identity("y"))
	assert.Equal(t, view.Identity("node-2"), n)
	_, ok = h.get(view.Identity("z"))
	assert.False(t, ok)
}

func TestRouteHints_Concurrent(t *testing.T) {
	var h routeHints
	var wg sync.WaitGroup
	for i := range 32 {
		id := []byte(fmt.Sprintf("id-%d", i))
		wg.Go(func() {
			_ = h.Bind(t.Context(), token.Identity("node"), token.Identity(id))
			h.get(view.Identity(id))
		})
	}
	wg.Wait()
}

// Real endpoint service: an identity the store has no row for resolves to nothing, so the hint is used.
func TestRoute_UnresolvedUsesHint(t *testing.T) {
	f := newRoutingFixture(t)
	victim := view.Identity("victim-recipient")
	f.hint(f.mallory, victim)

	assert.Equal(t, f.mallory, f.view.route(f.ctx, victim))
	// no hint, no row: the party itself
	other := view.Identity("other")
	assert.Equal(t, other, f.view.route(f.ctx, other))
}

func TestRoute_StoreWinsOverHint(t *testing.T) {
	f := newRoutingFixture(t)
	victim := view.Identity("victim-recipient")
	require.NoError(t, f.es.Bind(t.Context(), f.honest, victim)) // proven earlier, e.g. recipient exchange
	f.hint(f.mallory, victim)

	assert.Equal(t, victim, f.view.route(f.ctx, victim), "the store must win over a hint")
}

// Issue #2646: what a counterparty returns in its actions never reaches the endpoint store.
func TestBindNewActions_HintsLeaveStoreUntouched(t *testing.T) {
	f := newRoutingFixture(t)
	ms := newBindTMS(t)
	tx := &Transaction{Payload: &Payload{TokenRequest: token.NewRequest(ms, "anchor")}}

	require.NoError(t, bindNewActions(t.Context(), tx, &tx.hints, token.Identity(f.mallory), func() error {
		tx.TokenRequest.Metadata.Actions = append(tx.TokenRequest.Metadata.Actions, transferEntry("victim-sender", "victim-receiver"))

		return nil
	}))

	assert.Empty(t, f.store.rows, "no row may be written")
	f.view.tx = tx
	assert.Equal(t, f.mallory, f.view.route(f.ctx, view.Identity("victim-sender")))
	assert.Equal(t, f.mallory, f.view.route(f.ctx, view.Identity("victim-receiver")))
}

func TestBindProven(t *testing.T) {
	victim := view.Identity("victim-recipient")

	t.Run("hinted and unresolved: bound after proof", func(t *testing.T) {
		f := newRoutingFixture(t)
		f.hint(f.mallory, victim)
		require.NoError(t, f.view.bindProven(f.ctx, victim))
		owner, ok := f.store.owner(victim)
		require.True(t, ok)
		assert.Equal(t, f.mallory, owner)
	})

	t.Run("no hint: nothing bound", func(t *testing.T) {
		f := newRoutingFixture(t)
		require.NoError(t, f.view.bindProven(f.ctx, victim))
		assert.Empty(t, f.store.rows)
	})

	t.Run("existing owner is kept", func(t *testing.T) {
		f := newRoutingFixture(t)
		require.NoError(t, f.es.Bind(t.Context(), f.honest, victim))
		f.hint(f.mallory, victim)
		require.NoError(t, f.view.bindProven(f.ctx, victim))
		owner, _ := f.store.owner(victim)
		assert.Equal(t, f.honest, owner)
	})
}

func TestGroupByNode_GroupsHintedPartiesByNode(t *testing.T) {
	f := newRoutingFixture(t)
	a, b, c := view.Identity("a"), view.Identity("b"), view.Identity("c")
	f.hint(f.mallory, a, b)

	groups := f.view.groupByNode(f.ctx, []view.Identity{a, b, c})

	require.Len(t, groups, 2, "a and b share a node, c is unroutable")
	assert.Equal(t, []view.Identity{a, b}, groups[0])
	assert.Equal(t, []view.Identity{c}, groups[1])
}

func TestOpenNodeSessions_OpensSessionToHintedNode(t *testing.T) {
	f := newRoutingFixture(t)
	a := view.Identity("a")
	f.hint(f.mallory, a)

	nodes, err := f.view.openNodeSessions(f.ctx, [][]view.Identity{{a}})

	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, []view.Identity{f.mallory}, f.ctx.sessions, "the session must go to the hinted node, not to the identity")
}

func TestAddPartyToDistributionList_HintedReceiverRoutesToNode(t *testing.T) {
	d := newDistributionListTestContext(t, view.Identity("unused"))
	f := newRoutingFixture(t)
	d.ctx.getService = f.ctx.getService
	d.view.tx.hints = routeHints{}
	_ = d.view.tx.hints.Bind(t.Context(), token.Identity(f.mallory), token.Identity("carol-recipient"))
	d.eIDs["carol-recipient"] = "carol"

	list, err := d.view.addPartyToDistributionList(d.ctx, view.Identity("carol-recipient"), sets.New[string](), d.auditInfos, nil)

	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, f.mallory, list[0].ID, "the session target is the hinted node")
	assert.True(t, f.mallory.Equal(list[0].LongTerm), "the ack is verified against the hinted node")
	assert.Empty(t, f.store.rows)
}

// Issue #2646: a counterparty's response is appended with hints only. Its identities, including
// a third party's, never reach the endpoint store.
func TestAppendResponse_WritesNoRowAndHintsCounterparty(t *testing.T) {
	f := newRoutingFixture(t)
	ms := newBindTMS(t)
	f.view.tx = &Transaction{Payload: &Payload{TokenRequest: token.NewRequest(ms, "anchor")}}
	a := &collectActionsView{tx: f.view.tx}

	incoming := token.NewRequest(ms, "anchor")
	incoming.Actions.Actions = []*driver.TypedAction{{Type: 1, Raw: []byte("action")}}
	incoming.Metadata.Actions = []*driver.ActionMetadataEntry{transferEntry("victim-sender", "victim-receiver")}
	// the counterparty is mallory, who resolves to its registered node identity
	require.NoError(t, a.appendResponse(t.Context(), f.es, f.mallory, &Payload{TokenRequest: incoming, Transient: map[string][]byte{}}))

	assert.Empty(t, f.store.rows, "no row may be written for identities the counterparty supplied")
	assert.Equal(t, f.mallory, f.view.route(f.ctx, view.Identity("victim-sender")))
	assert.Equal(t, f.mallory, f.view.route(f.ctx, view.Identity("victim-receiver")))
}
