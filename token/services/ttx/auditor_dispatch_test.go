/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	gocontext "context"
	"encoding/asn1"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	fscview "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type namedView struct {
	name string
	run  func(view.Context) (any, error)
}

func (n *namedView) Call(ctx view.Context) (any, error) {
	if n.run != nil {
		return n.run(ctx)
	}

	return n.name, nil
}

var (
	auditTMSA = token.TMSID{Network: "n", Channel: "c", Namespace: "A"}
	auditTMSB = token.TMSID{Network: "n", Channel: "c", Namespace: "B"}
)

func auditRequest(t *testing.T, tmsID token.TMSID) []byte {
	t.Helper()
	ser, err := asn1.Marshal(ttx.TransactionSer{
		ID: "tx", Network: tmsID.Network, Channel: tmsID.Channel, Namespace: tmsID.Namespace,
	})
	require.NoError(t, err)
	env, err := jsession.WrapEnvelope(&ttx.TransactionPayload{Raw: ser}, ttx.TypeTransaction)
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	return raw
}

// Premise of the bug: FSC keeps only the last responder registered for an initiator.
func TestFSCRegistryKeepsLastResponder(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	require.NoError(t, reg.RegisterResponder(&namedView{name: "A"}, &ttx.AuditingViewInitiator{}))
	require.NoError(t, reg.RegisterResponder(&namedView{name: "B"}, &ttx.AuditingViewInitiator{}))

	got, err := reg.GetResponder(&ttx.AuditingViewInitiator{})
	require.NoError(t, err)
	assert.Equal(t, "B", got.(*namedView).name)
}

func TestRegisterAuditorView_PerTMSDoNotCollide(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	a, b := &namedView{name: "A"}, &namedView{name: "B"}
	require.NoError(t, ttx.RegisterAuditorViewForTest(reg, auditTMSA, a))
	require.NoError(t, ttx.RegisterAuditorViewForTest(reg, auditTMSB, b))

	// local path
	gotA, err := ttx.LocalAuditorViewForTest(reg, auditTMSA)
	require.NoError(t, err)
	assert.Same(t, a, gotA)
	gotB, err := ttx.LocalAuditorViewForTest(reg, auditTMSB)
	require.NoError(t, err)
	assert.Same(t, b, gotB)

	// unknown TMS
	_, err = ttx.LocalAuditorViewForTest(reg, token.TMSID{Network: "n", Channel: "c", Namespace: "X"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no auditor registered")
}

func TestLocalAuditorView_NothingRegistered(t *testing.T) {
	t.Parallel()
	_, err := ttx.LocalAuditorViewForTest(fscview.NewRegistry(), auditTMSA)
	require.Error(t, err)
}

func TestRegisterAuditorView_Concurrent(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	ids := []token.TMSID{auditTMSA, auditTMSB, {Network: "n", Channel: "c", Namespace: "C"}, {Network: "n", Channel: "c", Namespace: "D"}}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			assert.NoError(t, ttx.RegisterAuditorViewForTest(reg, id, &namedView{name: id.Namespace}))
		})
	}
	wg.Wait()
	for _, id := range ids {
		v, err := ttx.LocalAuditorViewForTest(reg, id)
		require.NoError(t, err)
		assert.Equal(t, id.Namespace, v.(*namedView).name)
	}
}

func TestTMSIDFromAuditRequest(t *testing.T) {
	t.Parallel()
	got, err := ttx.TMSIDFromAuditRequestForTest(auditRequest(t, auditTMSB))
	require.NoError(t, err)
	assert.Equal(t, auditTMSB, got)

	for name, raw := range map[string][]byte{
		"empty":      nil,
		"not json":   []byte("x"),
		"wrong type": mustEnvelope(t, &ttx.TransactionPayload{}, ttx.TypeSignature),
		"bad asn1":   mustEnvelope(t, &ttx.TransactionPayload{Raw: []byte("junk")}, ttx.TypeTransaction),
		"no tms":     auditRequest(t, token.TMSID{}),
	} {
		_, err := ttx.TMSIDFromAuditRequestForTest(raw)
		assert.Error(t, err, name)
	}
}

func mustEnvelope(t *testing.T, v any, typ string) []byte {
	t.Helper()
	env, err := jsession.WrapEnvelope(v, typ)
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	return raw
}

func FuzzTMSIDFromAuditRequest(f *testing.F) {
	valid := func(id token.TMSID) []byte {
		ser, _ := asn1.Marshal(ttx.TransactionSer{ID: "tx", Network: id.Network, Channel: id.Channel, Namespace: id.Namespace})
		env, _ := jsession.WrapEnvelope(&ttx.TransactionPayload{Raw: ser}, ttx.TypeTransaction)
		raw, _ := json.Marshal(env)

		return raw
	}
	f.Add(valid(auditTMSA))
	f.Add(valid(token.TMSID{}))
	f.Add([]byte{})
	f.Add([]byte(`{"v":1,"t":"transaction","b":{"Raw":"AAAA"}}`))
	f.Add(valid(auditTMSA)[:20])
	f.Fuzz(func(t *testing.T, raw []byte) {
		id, err := ttx.TMSIDFromAuditRequestForTest(raw)
		if err == nil {
			assert.NotEmpty(t, id.Network)
			assert.NotEmpty(t, id.Namespace)
		}
	})
}

// fakeSession is a view.Session whose Receive channel the test controls.
type fakeSession struct {
	view.Session
	ch chan *view.Message
}

func (f *fakeSession) Receive() <-chan *view.Message { return f.ch }

func TestReplaySession(t *testing.T) {
	t.Parallel()
	src := &fakeSession{ch: make(chan *view.Message, 1)}
	ctx := t.Context()
	r := ttx.NewReplaySessionForTest(src, &view.Message{Payload: []byte("first")}, ctx)

	src.ch <- &view.Message{Payload: []byte("second")}
	m1 := <-r.Receive()
	m2 := <-r.Receive()
	assert.Equal(t, "first", string(m1.Payload))
	assert.Equal(t, "second", string(m2.Payload))

	close(src.ch)
	select {
	case _, ok := <-r.Receive():
		assert.False(t, ok, "closing the source closes the replay channel")
	case <-time.After(2 * time.Second):
		t.Fatal("replay channel not closed")
	}
}

func TestReplaySession_StopsOnCancel(t *testing.T) {
	t.Parallel()
	src := &fakeSession{ch: make(chan *view.Message)}
	c, stop := gocontext.WithCancel(t.Context())
	r := ttx.NewReplaySessionForTest(src, &view.Message{Payload: []byte("first")}, c)
	<-r.Receive()
	stop()
	select {
	case _, ok := <-r.Receive():
		assert.False(t, ok)
	case <-time.After(2 * time.Second):
		t.Fatal("forwarding goroutine did not stop on cancel")
	}
}

func TestAuditorDispatcher_Call(t *testing.T) {
	t.Parallel()
	var sawFirst []byte
	a := &namedView{name: "A"}
	b := &namedView{name: "B", run: func(ctx view.Context) (any, error) {
		raw, err := jsession.JSON(ctx).ReceiveRawWithTimeout(time.Second)
		sawFirst = raw

		return "B", err
	}}
	d := ttx.NewAuditorDispatcherForTest(map[token.TMSID]view.View{auditTMSA: a, auditTMSB: b})

	raw := auditRequest(t, auditTMSB)
	src := &fakeSession{ch: make(chan *view.Message, 1)}
	src.ch <- &view.Message{Payload: raw, Status: view.OK}

	ctx := &mock.Context{}
	ctx.ContextReturns(t.Context())
	ctx.SessionReturns(src)
	ctx.RunViewStub = func(v view.View, opts ...view.RunViewOption) (any, error) {
		o, err := view.CompileRunViewOptions(opts...)
		require.NoError(t, err)
		child := &mock.Context{}
		child.ContextReturns(t.Context())
		child.SessionReturns(o.Session)

		return v.Call(child)
	}

	res, err := d.Call(ctx)
	require.NoError(t, err)
	assert.Equal(t, "B", res, "the view of the request's TMS runs")
	assert.Equal(t, raw, sawFirst, "the view still receives the first message")
}

func TestAuditorDispatcher_Call_UnknownTMS(t *testing.T) {
	t.Parallel()
	d := ttx.NewAuditorDispatcherForTest(map[token.TMSID]view.View{auditTMSA: &namedView{name: "A"}})
	src := &fakeSession{ch: make(chan *view.Message, 1)}
	src.ch <- &view.Message{Payload: auditRequest(t, auditTMSB), Status: view.OK}
	ctx := &mock.Context{}
	ctx.ContextReturns(t.Context())
	ctx.SessionReturns(src)

	_, err := d.Call(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no auditor registered")
	assert.Equal(t, 0, ctx.RunViewCallCount())
}

func TestRegisterAuditorView_ForeignResponder(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	require.NoError(t, reg.RegisterResponder(&namedView{name: "custom"}, &ttx.AuditingViewInitiator{}))

	err := ttx.RegisterAuditorViewForTest(reg, auditTMSA, &namedView{name: "A"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already registered")

	// the custom responder is kept
	got, err := reg.GetResponder(&ttx.AuditingViewInitiator{})
	require.NoError(t, err)
	assert.Equal(t, "custom", got.(*namedView).name)
}

type failingRegistry struct{ err error }

func (f *failingRegistry) GetResponder(any) (view.View, error)    { return nil, f.err }
func (f *failingRegistry) RegisterResponder(view.View, any) error { return nil }

func TestRegisterAuditorView_LookupErrorIsReturned(t *testing.T) {
	t.Parallel()
	err := ttx.RegisterAuditorViewForTest(&failingRegistry{err: assert.AnError}, auditTMSA, &namedView{name: "A"})
	require.ErrorIs(t, err, assert.AnError)
}

func TestRegisterAuditorView_Wildcards(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	def, exact := &namedView{name: "default"}, &namedView{name: "B"}
	require.NoError(t, ttx.RegisterAuditorViewForTest(reg, token.TMSID{}, def))

	// a view registered without a TMS ID serves any TMS
	got, err := ttx.LocalAuditorViewForTest(reg, auditTMSA)
	require.NoError(t, err)
	assert.Same(t, def, got)

	// an exact registration wins over the wildcard
	require.NoError(t, ttx.RegisterAuditorViewForTest(reg, auditTMSB, exact))
	got, err = ttx.LocalAuditorViewForTest(reg, auditTMSB)
	require.NoError(t, err)
	assert.Same(t, exact, got)

	// a partial ID (no channel) matches the full ID of the request
	reg = fscview.NewRegistry()
	require.NoError(t, ttx.RegisterAuditorViewForTest(reg, token.TMSID{Network: "n", Namespace: "A"}, def))
	got, err = ttx.LocalAuditorViewForTest(reg, auditTMSA)
	require.NoError(t, err)
	assert.Same(t, def, got)
	_, err = ttx.LocalAuditorViewForTest(reg, auditTMSB)
	require.Error(t, err)
}

func TestRegisterAuditorView_AmbiguousWildcards(t *testing.T) {
	t.Parallel()
	reg := fscview.NewRegistry()
	require.NoError(t, ttx.RegisterAuditorViewForTest(reg, token.TMSID{Network: "n"}, &namedView{name: "1"}))
	require.NoError(t, ttx.RegisterAuditorViewForTest(reg, token.TMSID{Channel: "c"}, &namedView{name: "2"}))
	_, err := ttx.LocalAuditorViewForTest(reg, auditTMSA)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "several auditors match")
}

// The dispatcher does not check the config: a view registered without a TMS ID receives
// the request of any TMS and rejects an unknown one itself.
func TestAuditorDispatcher_Call_WildcardViewGetsUnconfiguredTMS(t *testing.T) {
	t.Parallel()
	unconfigured := token.TMSID{Network: "n", Channel: "c", Namespace: "not-in-config"}
	ran := false
	def := &namedView{name: "default", run: func(view.Context) (any, error) {
		ran = true

		return nil, assert.AnError
	}}
	d := ttx.NewAuditorDispatcherForTest(map[token.TMSID]view.View{{}: def})
	src := &fakeSession{ch: make(chan *view.Message, 1)}
	src.ch <- &view.Message{Payload: auditRequest(t, unconfigured), Status: view.OK}
	ctx := &mock.Context{}
	ctx.ContextReturns(t.Context())
	ctx.SessionReturns(src)
	ctx.RunViewStub = func(v view.View, _ ...view.RunViewOption) (any, error) {
		return v.Call(ctx)
	}

	_, err := d.Call(ctx)
	require.ErrorIs(t, err, assert.AnError, "the error comes from the view")
	assert.True(t, ran, "the dispatcher ran the view without checking the config")
}
