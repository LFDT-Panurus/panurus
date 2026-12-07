/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc/mock"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shimMaxMessage is the gRPC message limit of the chaincode shim (fabric-chaincode-go v2). A larger
// response makes the shim's send fail, which ends the chaincode process in classic launch mode.
const shimMaxMessage = 100 << 20

// The two values of the advisory GHSA-85qc-cwp6-89j9: the zkatdlog public parameters stored under
// the setup key (32 KB on a 64-bit network), and the largest fabtoken output a holder can store
// (349,455 B).
const (
	setupValueBytes = 32301
	fatOutputBytes  = 349455
)

type repeatCase struct {
	name string
	// requestKeys returns n requests for the same key (or id).
	payload func(t *testing.T, n int) []byte
	invoke  func(cc *tcc.TokenChaincode, raw []byte, stub *mock.ChaincodeStubInterface) (int32, string, []byte)
}

func repeatCases() []repeatCase {
	return []repeatCase{
		{
			name: "queryStates",
			payload: func(t *testing.T, n int) []byte {
				t.Helper()
				keys := make([]string, n)
				for i := range keys {
					keys[i] = "\x00se\x00"
				}

				return mustMarshal(t, keys)
			},
			invoke: func(cc *tcc.TokenChaincode, raw []byte, stub *mock.ChaincodeStubInterface) (int32, string, []byte) {
				r := cc.QueryStates(raw, stub)

				return r.Status, r.Message, r.Payload
			},
		},
		{
			name: "queryTokens",
			payload: func(t *testing.T, n int) []byte {
				t.Helper()
				ids := make([]*token2.ID, n)
				for i := range ids {
					ids[i] = &token2.ID{TxId: "attacker-tx", Index: 0}
				}

				return mustMarshal(t, ids)
			},
			invoke: func(cc *tcc.TokenChaincode, raw []byte, stub *mock.ChaincodeStubInterface) (int32, string, []byte) {
				r := cc.QueryTokens(raw, stub)

				return r.Status, r.Message, r.Payload
			},
		},
		{
			name: "areTokensSpent",
			payload: func(t *testing.T, n int) []byte {
				t.Helper()
				keys := make([]string, n)
				for i := range keys {
					keys[i] = "\x00se\x00"
				}

				return mustMarshal(t, keys)
			},
			invoke: func(cc *tcc.TokenChaincode, raw []byte, stub *mock.ChaincodeStubInterface) (int32, string, []byte) {
				r := cc.AreTokensSpent(raw, stub)

				return r.Status, r.Message, r.Payload
			},
		},
	}
}

// The advisory's request: one key repeated up to MaxQueryItems times. With the default limits it
// is answered with a typed error after a single ledger read, instead of a response of 165 MB.
func TestQueryResponse_RepeatedKeyIsRejectedAfterOneRead(t *testing.T) {
	for _, size := range []int{setupValueBytes, fatOutputBytes} {
		for _, c := range repeatCases() {
			t.Run(c.name, func(t *testing.T) {
				cc, stub := newTestChaincode(t, tcc.DefaultQueryLimits())
				value := bytes.Repeat([]byte{'v'}, size)
				stub.GetStateStub = func(string) ([]byte, error) { return bytes.Clone(value), nil }

				status, msg, payload := c.invoke(cc, c.payload(t, tcc.DefaultQueryLimits().MaxQueryItems), stub)

				assert.EqualValues(t, 500, status)
				assert.Contains(t, msg, tcc.ErrQueryResponseTooLarge.Error())
				assert.Empty(t, payload)
				assert.Equal(t, 1, stub.GetStateCallCount(), "a repeated key must cost a single ledger read")
			})
		}
	}
}

// A repeated key whose total stays within the budget is still answered, in order, with one read:
// callers that legitimately repeat an id keep working.
func TestQueryResponse_RepeatedKeyWithinBudgetIsServed(t *testing.T) {
	for _, c := range repeatCases() {
		t.Run(c.name, func(t *testing.T) {
			cc, stub := newTestChaincode(t, tcc.DefaultQueryLimits())
			stub.GetStateReturns([]byte("value"), nil)

			status, msg, payload := c.invoke(cc, c.payload(t, 100), stub)

			require.EqualValues(t, 200, status, msg)
			var got []json.RawMessage
			require.NoError(t, json.Unmarshal(payload, &got))
			assert.Len(t, got, 100)
			assert.Equal(t, 1, stub.GetStateCallCount())
		})
	}
}

// The budget binds at exactly MaxQueryResponseBytes: n values of size v fit iff n*v <= budget.
func TestQueryResponse_ExactBoundary(t *testing.T) {
	const value, n = 10, 5
	for _, c := range repeatCases() {
		t.Run(c.name, func(t *testing.T) {
			for _, tc := range []struct {
				budget int
				status int32
			}{{n * value, 200}, {n*value - 1, 500}} {
				limits := tcc.QueryLimits{MaxQueryResponseBytes: tc.budget}.WithDefaults()
				cc, stub := newTestChaincode(t, limits)
				stub.GetStateReturns(make([]byte, value), nil)

				status, msg, _ := c.invoke(cc, c.payload(t, n), stub)

				assert.Equal(t, tc.status, status, "budget %d: %s", tc.budget, msg)
			}
		})
	}
}

// Distinct keys are the other way to get a large response: the self-made fabtoken output, one per
// key. The reads stop as soon as the budget is spent, so the work and the memory are bounded by the
// budget rather than by MaxQueryItems times the value size.
func TestQueryResponse_DistinctFatValuesStopAtTheBudget(t *testing.T) {
	limits := tcc.DefaultQueryLimits()
	fat := bytes.Repeat([]byte{'v'}, fatOutputBytes)
	maxReads := limits.MaxQueryResponseBytes/fatOutputBytes + 1

	t.Run("queryStates", func(t *testing.T) {
		cc, stub := newTestChaincode(t, limits)
		stub.GetStateReturns(fat, nil)

		r := cc.QueryStates(mustMarshal(t, stateKeys(limits.MaxQueryItems)), stub)

		assert.EqualValues(t, 500, r.Status)
		assert.Contains(t, r.Message, tcc.ErrQueryResponseTooLarge.Error())
		assert.LessOrEqual(t, stub.GetStateCallCount(), maxReads)
	})
	t.Run("queryTokens", func(t *testing.T) {
		cc, stub := newTestChaincode(t, limits)
		stub.GetStateReturns(fat, nil)

		r := cc.QueryTokens(mustMarshal(t, tokenIDs(limits.MaxQueryItems)), stub)

		assert.EqualValues(t, 500, r.Status)
		assert.Contains(t, r.Message, tcc.ErrQueryResponseTooLarge.Error())
		assert.LessOrEqual(t, stub.GetStateCallCount(), maxReads)
	})
	t.Run("areTokensSpent", func(t *testing.T) {
		cc, stub := newTestChaincode(t, limits)
		stub.GetStateReturns(fat, nil)

		r := cc.AreTokensSpent(mustMarshal(t, stateKeys(limits.MaxQueryItems)), stub)

		assert.EqualValues(t, 500, r.Status)
		assert.Contains(t, r.Message, tcc.ErrQueryResponseTooLarge.Error())
		assert.LessOrEqual(t, stub.GetStateCallCount(), maxReads)
	})
}

// Whatever a query returns under the default limits fits the shim's message limit: the largest
// accepted response, built from the largest allowed budget, stays below 100 MiB.
func TestQueryResponse_AcceptedResponseFitsTheShimLimit(t *testing.T) {
	limits := tcc.DefaultQueryLimits()
	cc, stub := newTestChaincode(t, limits)
	// distinct fat values that together stay just inside the budget
	n := limits.MaxQueryResponseBytes / fatOutputBytes
	stub.GetStateReturns(bytes.Repeat([]byte{0xff}, fatOutputBytes), nil)

	r := cc.QueryStates(mustMarshal(t, stateKeys(n)), stub)

	require.EqualValues(t, 200, r.Status, r.Message)
	assert.Less(t, len(r.Payload), shimMaxMessage)
}

// A ledger read error on one key is still reported per key by queryStates (nil value), as before;
// the budget changes nothing for it.
func TestQueryStates_ReadErrorKeepsItsNilEntry(t *testing.T) {
	cc, stub := newTestChaincode(t, tcc.DefaultQueryLimits())
	stub.GetStateReturnsOnCall(0, []byte("a"), nil)
	stub.GetStateReturnsOnCall(1, nil, assert.AnError)
	stub.GetStateReturnsOnCall(2, []byte("c"), nil)

	r := cc.QueryStates(mustMarshal(t, stateKeys(3)), stub)

	require.EqualValues(t, 200, r.Status, r.Message)
	var got [][]byte
	require.NoError(t, json.Unmarshal(r.Payload, &got))
	assert.Equal(t, [][]byte{[]byte("a"), nil, []byte("c")}, got)
}
