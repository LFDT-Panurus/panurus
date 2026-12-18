/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueryPublicParams_DistinguishesAbsenceFromError(t *testing.T) {
	t.Run("uninitialized ledger returns 200 with empty payload", func(t *testing.T) {
		cc := &tcc.TokenChaincode{}
		stub := &ChaincodeStubInterface{}
		stub.GetStateReturns(nil, nil)

		resp := cc.QueryPublicParams(stub)
		require.EqualValues(t, 200, resp.Status, resp.Message)
		assert.Empty(t, resp.Payload)
	})

	t.Run("ledger read failure returns 500", func(t *testing.T) {
		cc := &tcc.TokenChaincode{}
		stub := &ChaincodeStubInterface{}
		stub.GetStateReturns(nil, errors.New("state db unavailable"))

		resp := cc.QueryPublicParams(stub)
		require.EqualValues(t, 500, resp.Status)
		assert.Contains(t, resp.Message, "state db unavailable")
	})

	t.Run("initialized ledger returns 200 with stored bytes", func(t *testing.T) {
		cc := &tcc.TokenChaincode{}
		stub := &ChaincodeStubInterface{}
		want := []byte("public-params-bytes")
		stub.GetStateReturns(want, nil)

		resp := cc.QueryPublicParams(stub)
		require.EqualValues(t, 200, resp.Status, resp.Message)
		assert.Equal(t, want, resp.Payload)
	})
}
