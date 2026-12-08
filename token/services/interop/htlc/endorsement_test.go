/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc_test

import (
	"context"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	fscsession "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/comm/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/require"
)

func newReceiveContext(ctx context.Context, ch chan *view.Message) *mock.Context {
	s := &mock.Session{}
	s.ReceiveReturns(ch)
	vctx := &mock.Context{}
	vctx.SessionReturns(s)
	vctx.ContextReturns(ctx)

	return vctx
}

func TestReceiveTransactionViewRejection(t *testing.T) {
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: []byte("busy: too many responders"), Status: view.ERROR}

	_, err := htlc.NewReceiveTransactionView("").Call(newReceiveContext(t.Context(), ch))
	require.Error(t, err)
	require.ErrorIs(t, err, fscsession.ErrRejected)
	require.ErrorIs(t, err, fscsession.ErrBusy)
	require.EqualError(t, err, "received error from remote [busy: too many responders]")
}

func TestReceiveTransactionViewHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("view cancelled")
	cancel(cause)

	type result struct{ err error }
	done := make(chan result, 1)
	go func() {
		_, err := htlc.NewReceiveTransactionView("").Call(newReceiveContext(ctx, make(chan *view.Message)))
		done <- result{err}
	}()

	select {
	case r := <-done:
		require.ErrorIs(t, r.err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("receive view ignored the cancellation of the view context")
	}
}
