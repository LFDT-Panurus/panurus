/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/utils/session/mock"
	utilsession "github.com/LFDT-Panurus/panurus/token/services/utils/session"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	fscsession "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/comm/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSession(t *testing.T, s utilsession.Session, m utilsession.Marshaller) *utilsession.S {
	t.Helper()

	return utilsession.New(s, t.Context(), m)
}

func TestReceiveRawWithTimeout_Timeout(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message)
	mockSession.ReceiveReturns(ch)
	mockSession.InfoReturns(view.SessionInfo{ID: "test-session"})

	m := &mock.Marshaller{}
	sess := newSession(t, mockSession, m)

	_, err := sess.ReceiveRawWithTimeout(1 * time.Millisecond)
	require.Error(t, err)
	assert.ErrorIs(t, err, utilsession.ErrTimeout)
}

func TestReceiveRawWithTimeout_NilMessage(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- nil
	mockSession.ReceiveReturns(ch)

	m := &mock.Marshaller{}
	sess := newSession(t, mockSession, m)

	_, err := sess.ReceiveRawWithTimeout(1 * time.Second)
	require.Error(t, err)
	assert.ErrorIs(t, err, utilsession.ErrNilMessage)
}

func TestReceiveRawWithTimeout_ContextDone(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message)
	mockSession.ReceiveReturns(ch)

	m := &mock.Marshaller{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	sess := utilsession.New(mockSession, ctx, m)
	_, err := sess.ReceiveRawWithTimeout(5 * time.Second)
	require.Error(t, err)
	assert.ErrorIs(t, err, utilsession.ErrContextDone)
}

func TestReceiveRawWithTimeout_Success(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	payload := []byte("hello")
	ch <- &view.Message{Payload: payload, Status: int32(view.OK)}
	mockSession.ReceiveReturns(ch)

	m := &mock.Marshaller{}
	sess := newSession(t, mockSession, m)

	raw, err := sess.ReceiveRawWithTimeout(1 * time.Second)
	require.NoError(t, err)
	assert.Equal(t, payload, raw)
}

func TestReceiveRawWithTimeout_ErrorMessage(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: []byte("remote error"), Status: int32(view.ERROR)}
	mockSession.ReceiveReturns(ch)

	m := &mock.Marshaller{}
	sess := newSession(t, mockSession, m)

	_, err := sess.ReceiveRawWithTimeout(1 * time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "remote error")
}

func TestSend_Success(t *testing.T) {
	mockSession := &mock.Session{}
	mockSession.SendReturns(nil)

	m := &mock.Marshaller{}
	m.MarshalReturns([]byte(`"data"`), nil)

	sess := newSession(t, mockSession, m)
	err := sess.Send("data")
	require.NoError(t, err)
}

func TestReceiveWithTimeout_Success(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: []byte(`"hello"`), Status: int32(view.OK)}
	mockSession.ReceiveReturns(ch)

	m := &mock.Marshaller{}
	m.UnmarshalReturns(nil)

	sess := newSession(t, mockSession, m)
	var result string
	err := sess.ReceiveWithTimeout(&result, 1*time.Second)
	require.NoError(t, err)
}

func TestReceiveRawWithTimeout_ContextCanceledKeepsCause(t *testing.T) {
	mockSession := &mock.Session{}
	mockSession.ReceiveReturns(make(chan *view.Message))

	cause := errors.New("operator stopped the view")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)

	sess := utilsession.New(mockSession, ctx, &mock.Marshaller{})
	_, err := sess.ReceiveRawWithTimeout(5 * time.Second)
	require.Error(t, err)
	require.ErrorIs(t, err, utilsession.ErrContextDone)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, cause)
	assert.Equal(t, cause, context.Cause(ctx))
}

func TestReceiveRawWithTimeout_DeadlineExceeded(t *testing.T) {
	mockSession := &mock.Session{}
	mockSession.ReceiveReturns(make(chan *view.Message))

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()

	sess := utilsession.New(mockSession, ctx, &mock.Marshaller{})
	_, err := sess.ReceiveRawWithTimeout(5 * time.Second)
	require.ErrorIs(t, err, utilsession.ErrContextDone)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestReceiveRawWithTimeout_TypedRejection(t *testing.T) {
	for name, tc := range map[string]struct {
		payload string
		is      []error
	}{
		"busy":         {payload: "busy: too many responders", is: []error{fscsession.ErrRejected, fscsession.ErrBusy}},
		"unknown view": {payload: "unknown_view: no responder", is: []error{fscsession.ErrRejected, fscsession.ErrUnknownView}},
		"draining":     {payload: "draining: stopping", is: []error{fscsession.ErrRejected, fscsession.ErrDraining}},
		"unauthorized": {payload: "unauthorized: no", is: []error{fscsession.ErrRejected, fscsession.ErrUnauthorized}},
	} {
		t.Run(name, func(t *testing.T) {
			mockSession := &mock.Session{}
			ch := make(chan *view.Message, 1)
			ch <- &view.Message{Payload: []byte(tc.payload), Status: view.ERROR}
			mockSession.ReceiveReturns(ch)

			sess := newSession(t, mockSession, &mock.Marshaller{})
			_, err := sess.ReceiveRawWithTimeout(time.Second)
			require.Error(t, err)
			require.EqualError(t, err, "received error from remote ["+tc.payload+"]")
			for _, target := range tc.is {
				require.ErrorIs(t, err, target)
			}
		})
	}
}

func TestReceiveRawWithTimeout_UntypedRemoteError(t *testing.T) {
	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: []byte("boom"), Status: view.ERROR}
	mockSession.ReceiveReturns(ch)

	sess := newSession(t, mockSession, &mock.Marshaller{})
	_, err := sess.ReceiveRawWithTimeout(time.Second)
	require.EqualError(t, err, "received error from remote [boom]")
	assert.NotErrorIs(t, err, fscsession.ErrRejected)
}

func TestReceiveRawWithTimeout_Refusal(t *testing.T) {
	refusal := fscsession.NewRefusal("panurus.test_reason")
	mockSession := &mock.Session{}
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: fscsession.ErrorPayload(errors.Wrap(refusal, "detail")), Status: view.ERROR}
	mockSession.ReceiveReturns(ch)

	sess := newSession(t, mockSession, &mock.Marshaller{})
	_, err := sess.ReceiveRawWithTimeout(time.Second)
	require.ErrorIs(t, err, refusal)
}
