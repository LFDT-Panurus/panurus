/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"context"
	"testing"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	session2 "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	mock "github.com/LFDT-Panurus/panurus/x/token/services/network/evm/internal/mock/client"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldPenalizeErr(t *testing.T) {
	t.Parallel()

	bg := context.Background()
	canceled, cancel := context.WithCancel(bg)
	cancel()

	assert.False(t, shouldPenalizeErr(bg, nil))
	assert.False(t, shouldPenalizeErr(canceled, errors.Join(ErrValidation, errors.New("bad sig"))))
	assert.False(t, shouldPenalizeErr(bg, ErrStalePublicParams))
	assert.False(t, shouldPenalizeErr(bg, errors.Join(ErrValidation, errLedgerRead, errors.New("rpc down"))))
	assert.False(t, shouldPenalizeErr(bg, ErrUnauthorized))
	assert.False(t, shouldPenalizeErr(bg, errors.New("signer failed")))

	assert.True(t, shouldPenalizeErr(bg, errors.Join(ErrValidation, errors.New("invalid pqidemix proof"))))
	assert.True(t, shouldPenalizeErr(bg, errors.Join(ErrSetupUnauthorized, errors.New("bad issuer sig"))))
}

func TestResponderCall_RateLimitingPenalizesValidationFailureAndSendsResponse(t *testing.T) {
	t.Parallel()

	attacker := view.Identity("attacker-peer")
	honest := view.Identity("honest-peer")
	endorserID := view.Identity("endorser-peer")

	auth, err := NewAuthorizer([]view.Identity{attacker, honest})
	require.NoError(t, err)
	signer := newSigner(t, 1)
	dom := gateDomain(t)

	// Validator that fails with a verification error for attacker's request and succeeds for honest.
	failingValidator := &fakeValidator{err: errors.New("invalid anonymous credential proof")}
	pp := &fakePP{raw: []byte(gatePPRaw), version: gatePPVersion}
	failingFactory := NewDeltaFactory(failingValidator, pp, pp, &mock.EVMClient{}, addr(0xAA), "")
	passingFactory := gateFactory()

	rl := ratelimit.New(ratelimit.Config{
		Rate:          0.001, // effectively no refill during test
		Burst:         20,    // 1 slot at FailureWeight=20
		BaseCost:      0,
		FailureWeight: 20,
	})

	useFailing := true
	r := NewResponder(
		func(token2.TMSID) (*Authorizer, error) { return auth, nil },
		nil,
		func(token2.TMSID) (*DeltaFactory, error) {
			if useFailing {
				return failingFactory, nil
			}

			return passingFactory, nil
		},
		nil,
		signer,
		func(token2.TMSID) (eip712.Domain, error) { return dom, nil },
	)
	r.rateLimiter = rl

	callOnce := func(caller view.Identity) (*EndorseResponse, error) {
		initSess, endSess := newPipe(caller, endorserID)
		initCtx := &fakeContext{ctx: context.Background(), me: caller, own: initSess}
		initTS := session2.NewTypedSession(initCtx, initSess)
		require.NoError(t, initTS.SendTyped(context.Background(), gateRequest(), TypeEndorseRequest))

		endCtx := &fakeContext{ctx: context.Background(), me: endorserID, own: endSess}
		_, callErr := r.Call(endCtx)

		var wireResp EndorseResponse
		require.NoError(t, initTS.ReceiveTyped(TypeEndorseResponse, &wireResp))

		return &wireResp, callErr
	}

	// 1) First failing request from attacker is processed and exhausts attacker's bucket.
	resp1, err1 := callOnce(attacker)
	require.Error(t, err1)
	assert.Contains(t, resp1.Err, "invalid anonymous credential proof")

	// 2) Second request from attacker is rejected immediately with ErrRateLimited, AND
	//    Responder.Call sends a structured EndorseResponse so the initiator never hangs.
	resp2, err2 := callOnce(attacker)
	require.Error(t, err2)
	assert.Contains(t, resp2.Err, ratelimit.ErrRateLimited.Error())

	// 3) Honest peer is unaffected and succeeds repeatedly (refunding on every success).
	useFailing = false
	for range 3 {
		respH, errH := callOnce(honest)
		require.NoError(t, errH)
		assert.Empty(t, respH.Err)
		assert.NotNil(t, respH.Delta)
	}
}
