/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/endorser"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSession struct {
	view.Session
	info view.SessionInfo
}

func (s *stubSession) Info() view.SessionInfo {
	return s.info
}

type embeddedViewContext = view.Context

type stubContext struct {
	embeddedViewContext
	ctx     context.Context //nolint:containedctx
	session view.Session
}

func (c *stubContext) Context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}

	return c.ctx
}

func (c *stubContext) ID() string {
	return "test-ctx"
}

func (c *stubContext) Session() view.Session {
	return c.session
}

type stubEndorserService struct {
	EndorserService
	receiveCalls int
	receiveErr   error
}

func (s *stubEndorserService) ReceiveTx(_ view.Context) (*endorser.Transaction, error) {
	s.receiveCalls++

	return nil, s.receiveErr
}

type stubViewRegistry struct{}

func (stubViewRegistry) RegisterResponder(_ view.View, _ any) error {
	return nil
}

func TestPeerIDFromSession(t *testing.T) {
	t.Parallel()

	assert.Empty(t, peerIDFromSession(nil))

	nilSessCtx := &stubContext{}
	assert.Empty(t, peerIDFromSession(nilSessCtx))

	anonCtx := &stubContext{session: &stubSession{info: view.SessionInfo{Caller: view.Identity{}}}}
	assert.Equal(t, anonymousPeerID, peerIDFromSession(anonCtx))

	peerID := view.Identity("peer-tls-cert-1")
	peerCtx := &stubContext{session: &stubSession{info: view.SessionInfo{Caller: peerID}}}
	assert.Equal(t, peerID.UniqueID(), peerIDFromSession(peerCtx))
}

func TestShouldPenalizeValidationErr(t *testing.T) {
	t.Parallel()

	bg := context.Background()
	canceled, cancel := context.WithCancel(bg)
	cancel()

	assert.False(t, shouldPenalizeValidationErr(bg, nil))
	assert.False(t, shouldPenalizeValidationErr(canceled, errors.Join(errVerifyTokenRequest, errors.New("bad sig"))))
	assert.False(t, shouldPenalizeValidationErr(bg, ErrAlreadyProcessed))
	assert.False(t, shouldPenalizeValidationErr(bg, errors.Join(errVerifyTokenRequest, errLedgerRead, errors.New("db down"))))
	assert.False(t, shouldPenalizeValidationErr(bg, errors.Join(ErrValidatePublicParams, errLedgerRead, errors.New("ledger err"))))
	assert.False(t, shouldPenalizeValidationErr(bg, errors.Join(ErrValidatePublicParams, errStaleLocalPP, errors.New("stale"))))
	assert.False(t, shouldPenalizeValidationErr(bg, errors.Join(ErrValidatePublicParams, errLocalInfra, errors.New("no key translator"))))
	assert.False(t, shouldPenalizeValidationErr(bg, errors.New("storage lookup failed")))

	assert.True(t, shouldPenalizeValidationErr(bg, errors.Join(errVerifyTokenRequest, errors.New("invalid pqidemix proof"))))
	assert.True(t, shouldPenalizeValidationErr(bg, errors.Join(ErrValidatePublicParams, errors.New("invalid issuer sig"))))
}

func TestResponderView_RateLimitingRejectsBeforeReceiveAndIsolatesPeers(t *testing.T) {
	t.Parallel()

	rl := ratelimit.New(ratelimit.Config{
		Rate:          0.001, // effectively no refill during test
		Burst:         20,    // 1 slot at FailureWeight=20
		BaseCost:      0,
		FailureWeight: 20,
	})

	es := &stubEndorserService{receiveErr: errors.New("receive failed")}
	rv := newResponderView(es, nil)
	rv.rateLimiter = rl

	attacker := view.Identity("attacker-tls-id")
	honest := view.Identity("honest-tls-id")

	// Exhaust attacker's bucket directly via a penalized failure.
	done, err := rl.Allow(rateLimitComponent, attacker.UniqueID())
	require.NoError(t, err)
	done(true)

	// Attacker's next call must be rejected BEFORE ReceiveTx is even invoked.
	attackerCtx := &stubContext{
		ctx:     context.Background(),
		session: &stubSession{info: view.SessionInfo{Caller: attacker}},
	}

	_, err = rv.Call(attackerCtx)
	require.ErrorIs(t, err, ratelimit.ErrRateLimited)
	require.ErrorIs(t, err, ErrValidateProposal)
	assert.Equal(t, 0, es.receiveCalls, "rate-limited peer must be rejected before receive")

	// Honest peer is NOT blocked, reaches ReceiveTx, and receive error refunds its reservation.
	honestCtx := &stubContext{
		ctx:     context.Background(),
		session: &stubSession{info: view.SessionInfo{Caller: honest}},
	}

	for range 3 {
		_, err = rv.Call(honestCtx)
		require.ErrorIs(t, err, ErrReceivedProposal)
		require.NotErrorIs(t, err, ratelimit.ErrRateLimited)
	}
	assert.Equal(t, 3, es.receiveCalls)
}

func TestResponderRegistrar_SetRateLimiterWiresResponderView(t *testing.T) {
	t.Parallel()

	rl := ratelimit.New(ratelimit.DefaultConfig())
	registrar := NewResponderRegistrar(stubViewRegistry{})
	registrar.SetRateLimiter(rl)

	var created *ResponderView
	err := registrar.Register(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}, nil, func(
		_ TMSTranslatorProviderFunc,
		_ func(token.TMSID) bool,
	) view.View {
		created = newResponderView(&stubEndorserService{}, nil)

		return created
	})
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, rl, created.rateLimiter)
}
