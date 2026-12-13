/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc

import (
	"encoding/json"
	"testing"

	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type errGetStateStub struct {
	shim.ChaincodeStubInterface
	err error
}

func (s *errGetStateStub) GetState(_ string) ([]byte, error) {
	return nil, s.err
}

func TestRequireAllPresent_RejectsLengthMismatchWithoutPanic(t *testing.T) {
	t.Parallel()
	ids := []*token2.ID{{TxId: "tx1", Index: 0}, {TxId: "tx2", Index: 1}}

	// Shorter response must fail rather than silently succeeding
	err := requireAllPresent(ids, [][]byte{[]byte("tok1")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected number of tokens")

	// Longer response with trailing empty element must fail without panicking on ids[i]
	err = requireAllPresent(ids, [][]byte{[]byte("tok1"), []byte("tok2"), nil})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected number of tokens")

	// Exact match with non-empty values succeeds
	require.NoError(t, requireAllPresent(ids, [][]byte{[]byte("tok1"), []byte("tok2")}))
}

func TestTokenChaincode_QueryStatesPropagatesGetStateError(t *testing.T) {
	t.Parallel()
	stub := &errGetStateStub{err: errors.New("leveldb I/O error")}

	keysRaw, err := json.Marshal([]string{"k1"})
	require.NoError(t, err)

	cc := &TokenChaincode{}
	resp := cc.QueryStates(keysRaw, stub)
	assert.Equal(t, int32(shim.ERROR), resp.Status)
	assert.Contains(t, resp.Message, "leveldb I/O error")
}
