/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package session_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/utils/session/mock"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	utilsession "github.com/LFDT-Panurus/panurus/token/services/utils/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Local message-type strings for exercising the generic envelope mechanism.
// The session package no longer defines service-specific type constants, so
// the tests use neutral values; only their distinctness matters.
const (
	testTypeA = "test_type_a"
	testTypeB = "test_type_b"
	testTypeC = "test_type_c"
	testTypeD = "test_type_d"
)

// --- Envelope marshal / unmarshal ---

func TestWrapEnvelope(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	env, err := jsession.WrapEnvelope(&payload{Name: "alice"}, testTypeA)
	require.NoError(t, err)
	assert.Equal(t, jsession.CurrentVersion, env.Version)
	assert.Equal(t, testTypeA, env.Type)

	var p payload
	require.NoError(t, json.Unmarshal(env.Body, &p))
	assert.Equal(t, "alice", p.Name)
}

func TestWrapEnvelope_MarshalError(t *testing.T) {
	_, err := jsession.WrapEnvelope(make(chan int), testTypeA)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to marshal envelope body")
}

func TestUnwrapEnvelope_Valid(t *testing.T) {
	body, _ := json.Marshal(map[string]string{"key": "val"})
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeA,
		Body:    body,
	})

	env, err := jsession.UnwrapEnvelope(raw, testTypeA)
	require.NoError(t, err)
	assert.Equal(t, jsession.CurrentVersion, env.Version)
	assert.Equal(t, testTypeA, env.Type)
}

func TestUnwrapEnvelope_SkipTypeCheck(t *testing.T) {
	body, _ := json.Marshal("hello")
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeB,
		Body:    body,
	})

	env, err := jsession.UnwrapEnvelope(raw, "")
	require.NoError(t, err)
	assert.Equal(t, testTypeB, env.Type)
}

// --- Version validation ---

func TestUnwrapEnvelope_MissingVersion(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"t": "recipient_req", "b": "{}"})

	_, err := jsession.UnwrapEnvelope(raw, "")
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrMissingVersion)
}

func TestUnwrapEnvelope_FutureVersion(t *testing.T) {
	raw, _ := json.Marshal(jsession.Envelope{
		Version: 99,
		Type:    testTypeA,
		Body:    json.RawMessage(`{}`),
	})

	_, err := jsession.UnwrapEnvelope(raw, "")
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrVersionMismatch)

	var ve *jsession.VersionError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, jsession.CurrentVersion, ve.Expected)
	assert.Equal(t, uint32(99), ve.Received)
}

// --- Type validation ---

func TestUnwrapEnvelope_EmptyType(t *testing.T) {
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    "",
		Body:    json.RawMessage(`{}`),
	})

	_, err := jsession.UnwrapEnvelope(raw, "")
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrInvalidEnvelope)
	assert.Contains(t, err.Error(), "type field is empty")
}

func TestUnwrapEnvelope_TypeMismatch(t *testing.T) {
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeB,
		Body:    json.RawMessage(`{}`),
	})

	_, err := jsession.UnwrapEnvelope(raw, testTypeA)
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrTypeMismatch)
}

// --- Malformed JSON ---

func TestUnwrapEnvelope_MalformedJSON(t *testing.T) {
	_, err := jsession.UnwrapEnvelope([]byte(`not json`), "")
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrInvalidEnvelope)
}

// --- UnwrapBody ---

func TestUnwrapBody(t *testing.T) {
	type msg struct {
		Value int `json:"value"`
	}
	body, _ := json.Marshal(msg{Value: 42})
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeC,
		Body:    body,
	})

	var dst msg
	require.NoError(t, jsession.UnwrapBody(raw, testTypeC, &dst))
	assert.Equal(t, 42, dst.Value)
}

func TestUnwrapBody_VersionMismatch(t *testing.T) {
	raw, _ := json.Marshal(jsession.Envelope{
		Version: 2,
		Type:    testTypeC,
		Body:    json.RawMessage(`{}`),
	})

	var dst struct{}
	err := jsession.UnwrapBody(raw, testTypeC, &dst)
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrVersionMismatch)
}

// --- Envelope.Validate ---

func TestEnvelope_Validate(t *testing.T) {
	env := &jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeD,
	}
	require.NoError(t, env.Validate(testTypeD))
	require.Error(t, env.Validate(testTypeA))
}

// --- VersionError ---

func TestVersionError_Error(t *testing.T) {
	ve := &jsession.VersionError{Expected: 1, Received: 5}
	assert.Contains(t, ve.Error(), "expected 1")
	assert.Contains(t, ve.Error(), "received 5")
}

func TestVersionError_Is(t *testing.T) {
	ve := &jsession.VersionError{Expected: 1, Received: 2}
	require.ErrorIs(t, ve, jsession.ErrVersionMismatch)
	assert.False(t, ve.Is(jsession.ErrInvalidEnvelope))
}

// --- SendTyped / ReceiveTyped over mock session ---

func TestSendTyped(t *testing.T) {
	mockSession := &mock.Session{}
	var captured []byte
	mockSession.SendStub = func(_ context.Context, payload []byte) error {
		captured = payload

		return nil
	}

	s := utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})

	type req struct {
		ID string `json:"id"`
	}
	err := jsession.SendTyped(s, t.Context(), &req{ID: "abc"}, testTypeA)
	require.NoError(t, err)

	var env jsession.Envelope
	require.NoError(t, json.Unmarshal(captured, &env))
	assert.Equal(t, jsession.CurrentVersion, env.Version)
	assert.Equal(t, testTypeA, env.Type)

	var body req
	require.NoError(t, json.Unmarshal(env.Body, &body))
	assert.Equal(t, "abc", body.ID)
}

func TestReceiveTypedWithTimeout_Success(t *testing.T) {
	type resp struct {
		Name string `json:"name"`
	}

	body, _ := json.Marshal(resp{Name: "bob"})
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeB,
		Body:    body,
	})

	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: raw, Status: int32(view.OK)}
	mockSession.ReceiveReturns(ch)

	s := utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})

	var dst resp
	err := jsession.ReceiveTypedWithTimeout(s, testTypeB, &dst, 1*time.Second)
	require.NoError(t, err)
	assert.Equal(t, "bob", dst.Name)
}

func TestReceiveTypedWithTimeout_VersionMismatch(t *testing.T) {
	raw, _ := json.Marshal(jsession.Envelope{
		Version: 99,
		Type:    testTypeB,
		Body:    json.RawMessage(`{}`),
	})

	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: raw, Status: int32(view.OK)}
	mockSession.ReceiveReturns(ch)

	s := utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})

	var dst struct{}
	err := jsession.ReceiveTypedWithTimeout(s, testTypeB, &dst, 1*time.Second)
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrVersionMismatch)
}

func TestReceiveTypedWithTimeout_TypeMismatch(t *testing.T) {
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeB,
		Body:    json.RawMessage(`{}`),
	})

	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: raw, Status: int32(view.OK)}
	mockSession.ReceiveReturns(ch)

	s := utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})

	var dst struct{}
	err := jsession.ReceiveTypedWithTimeout(s, testTypeA, &dst, 1*time.Second)
	require.Error(t, err)
	require.ErrorIs(t, err, jsession.ErrTypeMismatch)
}

func TestReceiveTypedWithTimeout_Timeout(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message)
	mockSession.ReceiveReturns(ch)
	mockSession.InfoReturns(view.SessionInfo{ID: "test"})

	s := utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})

	var dst struct{}
	err := jsession.ReceiveTypedWithTimeout(s, testTypeA, &dst, 1*time.Millisecond)
	require.Error(t, err)
	require.ErrorIs(t, err, utilsession.ErrTimeout)
}

func TestReceiveTyped_UsesDefaultTimeout(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message)
	mockSession.ReceiveReturns(ch)
	mockSession.InfoReturns(view.SessionInfo{ID: "test"})

	s := utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})

	var dst struct{}
	err := jsession.ReceiveTyped(s, testTypeA, &dst)
	require.Error(t, err)
	require.ErrorIs(t, err, utilsession.ErrTimeout)
}

// --- Large body ---

func TestRoundTrip_LargeBody(t *testing.T) {
	large := make([]byte, 64*1024)
	for i := range large {
		large[i] = byte(i % 256)
	}

	env, err := jsession.WrapEnvelope(large, testTypeC)
	require.NoError(t, err)

	raw, err := json.Marshal(env)
	require.NoError(t, err)

	var dst []byte
	require.NoError(t, jsession.UnwrapBody(raw, testTypeC, &dst))
	assert.Equal(t, large, dst)
}

// --- VersionError with Message ---

func TestVersionError_WithMessage(t *testing.T) {
	ve := &jsession.VersionError{Expected: 1, Received: 3, Message: "upgrade required"}
	assert.Contains(t, ve.Error(), "expected 1")
	assert.Contains(t, ve.Error(), "received 3")
	assert.Contains(t, ve.Error(), "upgrade required")
}

// --- IsCompatible ---

func TestIsCompatible(t *testing.T) {
	assert.True(t, jsession.IsCompatible(1, 1))
	assert.False(t, jsession.IsCompatible(1, 2))
	assert.False(t, jsession.IsCompatible(2, 1))
	assert.False(t, jsession.IsCompatible(0, 0))
}

// --- Concurrent send/receive ---

func TestConcurrentSendReceive(t *testing.T) {
	const goroutines = 20

	mockSession := &mock.Session{}
	mockSession.SendStub = func(_ context.Context, _ []byte) error {
		return nil
	}

	body, _ := json.Marshal(map[string]string{"k": "v"})
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeA,
		Body:    body,
	})

	errs := make(chan error, goroutines*2)
	for range goroutines {
		go func() {
			s := utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})
			errs <- jsession.SendTyped(s, t.Context(), map[string]string{"k": "v"}, testTypeA)
		}()
		go func() {
			_, err := jsession.UnwrapEnvelope(raw, testTypeA)
			errs <- err
		}()
	}
	for range goroutines * 2 {
		assert.NoError(t, <-errs)
	}
}

// --- Performance benchmarks ---

func BenchmarkWrapEnvelope(b *testing.B) {
	payload := map[string]string{"name": "alice", "role": "owner"}
	for b.Loop() {
		_, _ = jsession.WrapEnvelope(payload, testTypeA)
	}
}

func BenchmarkUnwrapEnvelope(b *testing.B) {
	body, _ := json.Marshal(map[string]string{"name": "alice"})
	raw, _ := json.Marshal(jsession.Envelope{
		Version: jsession.CurrentVersion,
		Type:    testTypeA,
		Body:    body,
	})
	for b.Loop() {
		_, _ = jsession.UnwrapEnvelope(raw, testTypeA)
	}
}

func BenchmarkRoundTrip(b *testing.B) {
	type msg struct {
		Name  string `json:"name"`
		Value int    `json:"value"`
	}
	for b.Loop() {
		env, _ := jsession.WrapEnvelope(&msg{Name: "alice", Value: 42}, testTypeA)
		raw, _ := json.Marshal(env)
		var dst msg
		_ = jsession.UnwrapBody(raw, testTypeA, &dst)
	}
}

// --- ReceiveOneOfTyped ---

type countingCounter struct{ n *float64 }

func (c countingCounter) With(...string) metrics.Counter { return c }
func (c countingCounter) Add(delta float64)              { *c.n += delta }

type nopHistogram struct{}

//nolint:ireturn // implements metrics.Histogram; the interface fixes the return type
func (h nopHistogram) With(...string) metrics.Histogram { return h }
func (nopHistogram) Observe(float64)                    {}

func newCountingMetrics() (*jsession.EnvelopeMetrics, *float64, *float64) {
	received, errs := new(float64), new(float64)

	return &jsession.EnvelopeMetrics{
		Sent:     countingCounter{n: new(float64)},
		Received: countingCounter{n: received},
		Errors:   countingCounter{n: errs},
		Size:     nopHistogram{},
	}, received, errs
}

func newSessionWith(t *testing.T, raw []byte) *utilsession.S {
	t.Helper()
	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	if raw != nil {
		ch <- &view.Message{Payload: raw, Status: int32(view.OK)}
	}
	mockSession.ReceiveReturns(ch)
	mockSession.InfoReturns(view.SessionInfo{ID: "test"})

	return utilsession.New(mockSession, t.Context(), jsession.JSONMarshaller{})
}

func TestReceiveOneOfTypedWithMetrics_AcceptsAllowedTypes(t *testing.T) {
	for _, typ := range []string{testTypeA, testTypeB} {
		raw, err := json.Marshal(jsession.Envelope{Version: jsession.CurrentVersion, Type: typ, Body: json.RawMessage(`{"k":1}`)})
		require.NoError(t, err)
		m, received, errs := newCountingMetrics()

		env, err := jsession.ReceiveOneOfTypedWithMetrics(newSessionWith(t, raw), time.Second, m, testTypeA, testTypeB)
		require.NoError(t, err)
		assert.Equal(t, typ, env.Type)
		assert.JSONEq(t, `{"k":1}`, string(env.Body))
		assert.InDelta(t, 1, *received, 0)
		assert.InDelta(t, 0, *errs, 0)
	}
}

// A type outside the allowed set is rejected and counted as an error, never as a
// type-labelled receive, so a peer cannot create metric series.
func TestReceiveOneOfTypedWithMetrics_RejectsOtherType(t *testing.T) {
	raw, err := json.Marshal(jsession.Envelope{Version: jsession.CurrentVersion, Type: "peer-chosen", Body: json.RawMessage(`{}`)})
	require.NoError(t, err)
	m, received, errs := newCountingMetrics()

	env, err := jsession.ReceiveOneOfTypedWithMetrics(newSessionWith(t, raw), time.Second, m, testTypeA, testTypeB)
	require.ErrorIs(t, err, jsession.ErrTypeMismatch)
	assert.Nil(t, env)
	assert.InDelta(t, 0, *received, 0)
	assert.InDelta(t, 1, *errs, 0)
}

func TestReceiveOneOfTypedWithMetrics_NoAllowedTypes(t *testing.T) {
	_, err := jsession.ReceiveOneOfTypedWithMetrics(newSessionWith(t, nil), time.Second, nil)
	require.ErrorContains(t, err, "no allowed message types")
}

func TestReceiveOneOfTypedWithMetrics_RejectsInvalidEnvelope(t *testing.T) {
	cases := map[string]struct {
		env    jsession.Envelope
		target error
	}{
		"future version": {jsession.Envelope{Version: 99, Type: testTypeA, Body: json.RawMessage(`{}`)}, jsession.ErrVersionMismatch},
		"empty type":     {jsession.Envelope{Version: jsession.CurrentVersion, Body: json.RawMessage(`{}`)}, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(tc.env)
			require.NoError(t, err)
			m, received, errs := newCountingMetrics()

			_, err = jsession.ReceiveOneOfTypedWithMetrics(newSessionWith(t, raw), time.Second, m, testTypeA)
			require.Error(t, err)
			if tc.target != nil {
				require.ErrorIs(t, err, tc.target)
			}
			assert.InDelta(t, 0, *received, 0)
			assert.InDelta(t, 1, *errs, 0)
		})
	}
}

func TestReceiveOneOfTypedWithMetrics_Timeout(t *testing.T) {
	_, err := jsession.ReceiveOneOfTypedWithMetrics(newSessionWith(t, nil), time.Millisecond, nil, testTypeA)
	require.ErrorIs(t, err, utilsession.ErrTimeout)
}

// An empty message means the session closed: report that, not an invalid envelope.
func TestReceiveOneOfTypedWithMetrics_EmptyMessageIsSessionClosed(t *testing.T) {
	m, received, errs := newCountingMetrics()

	_, err := jsession.ReceiveOneOfTypedWithMetrics(newSessionWith(t, []byte{}), time.Second, m, testTypeA)
	require.ErrorContains(t, err, "session closed")
	require.NotErrorIs(t, err, jsession.ErrInvalidEnvelope)
	assert.InDelta(t, 0, *received, 0)
	assert.InDelta(t, 0, *errs, 0)
}

func TestTypedSession_ReceiveOneOfTyped(t *testing.T) {
	raw, err := json.Marshal(jsession.Envelope{Version: jsession.CurrentVersion, Type: testTypeC, Body: json.RawMessage(`{}`)})
	require.NoError(t, err)
	ts := &jsession.TypedSession{S: newSessionWith(t, raw)}

	env, err := ts.ReceiveOneOfTyped(time.Second, testTypeA, testTypeC)
	require.NoError(t, err)
	assert.Equal(t, testTypeC, env.Type)
}

// FuzzReceiveOneOfTypedWithMetrics feeds untrusted bytes to the one-of-types receive: it must
// not panic, must return only well-formed envelopes of an allowed type, and must record exactly
// one metric for a non-empty message. An empty message is a closed session and records none.
func FuzzReceiveOneOfTypedWithMetrics(f *testing.F) {
	valid, err := json.Marshal(jsession.Envelope{Version: jsession.CurrentVersion, Type: testTypeA, Body: json.RawMessage(`{"k":"v"}`)})
	require.NoError(f, err)
	f.Add(valid)
	f.Add([]byte{})
	f.Add(valid[:len(valid)/2])
	f.Add([]byte(`{"v":99,"t":"x","b":{}}`))
	f.Add([]byte(`{"v":1,"t":"","b":{}}`))
	f.Add([]byte(`{"t":"x","b":{}}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"v":1,"t":"not-allowed","b":{}}`))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if raw == nil {
			raw = []byte{} // nil would queue no message
		}
		m, received, errs := newCountingMetrics()
		env, err := jsession.ReceiveOneOfTypedWithMetrics(newSessionWith(t, raw), time.Second, m, testTypeA, testTypeB)
		if err != nil {
			require.Nil(t, env)
			if len(raw) == 0 {
				require.ErrorContains(t, err, "session closed")
				require.InDelta(t, 0, *errs, 0)
				require.InDelta(t, 0, *received, 0)

				return
			}
			require.InDelta(t, 1, *errs, 0)
			require.InDelta(t, 0, *received, 0)

			return
		}
		require.Equal(t, jsession.CurrentVersion, env.Version)
		require.Contains(t, []string{testTypeA, testTypeB}, env.Type)
		require.InDelta(t, 1, *received, 0)
		require.InDelta(t, 0, *errs, 0)
	})
}
