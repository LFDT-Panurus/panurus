/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement_test

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement"
	fscsession "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/comm/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/require"
)

func receiveTxContext(ctx context.Context, ch chan *view.Message) *mock.Context {
	s := &mock.Session{}
	s.ReceiveReturns(ch)
	vctx := &mock.Context{}
	vctx.SessionReturns(s)
	vctx.ContextReturns(ctx)

	return vctx
}

func TestReceiveTxReturnsRejection(t *testing.T) {
	ch := make(chan *view.Message, 1)
	ch <- &view.Message{Payload: []byte("draining: stopping"), Status: view.ERROR}

	e := endorsement.NewEndorserService(nil, nil)
	require.NotPanics(t, func() {
		_, err := e.ReceiveTx(receiveTxContext(t.Context(), ch))
		require.ErrorIs(t, err, fscsession.ErrDraining)
	})
}

func TestReceiveTxReturnsErrorOnClosedChannel(t *testing.T) {
	ch := make(chan *view.Message)
	close(ch)

	e := endorsement.NewEndorserService(nil, nil)
	require.NotPanics(t, func() {
		_, err := e.ReceiveTx(receiveTxContext(t.Context(), ch))
		require.Error(t, err)
	})
}

func TestReceiveTxReturnsErrorOnContextEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	e := endorsement.NewEndorserService(nil, nil)
	require.NotPanics(t, func() {
		_, err := e.ReceiveTx(receiveTxContext(ctx, make(chan *view.Message)))
		require.ErrorIs(t, err, context.Canceled)
	})
}
