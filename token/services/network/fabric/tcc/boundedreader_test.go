/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc

import (
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeStub answers GetState from a function and counts the calls. Any other stub method panics
// (nil embedded interface): the bounded reader must not use it.
type fakeStub struct {
	shim.ChaincodeStubInterface
	get   func(call int, key string) ([]byte, error)
	calls int
}

func (s *fakeStub) GetState(key string) ([]byte, error) {
	s.calls++

	return s.get(s.calls-1, key)
}

func (s *fakeStub) GetStateCallCount() int { return s.calls }

func stubWith(values map[string][]byte) *fakeStub {
	return &fakeStub{get: func(_ int, k string) ([]byte, error) { return values[k], nil }}
}

func TestBoundedReader_ReadsEachDistinctKeyOnce(t *testing.T) {
	stub := stubWith(map[string][]byte{"a": []byte("12345")})
	r := newBoundedReader(stub, 1000)

	for range 10 {
		v, err := r.Get("a")
		require.NoError(t, err)
		assert.Equal(t, []byte("12345"), v)
	}
	assert.Equal(t, 1, stub.GetStateCallCount())
	assert.False(t, r.Exceeded())
}

func TestBoundedReader_ChargesEveryPosition(t *testing.T) {
	stub := stubWith(map[string][]byte{"a": []byte("12345")})
	r := newBoundedReader(stub, 15)

	for range 3 { // 3 x 5 = 15, exactly the budget
		_, err := r.Get("a")
		require.NoError(t, err)
	}
	assert.False(t, r.Exceeded())

	_, err := r.Get("a") // 20 > 15
	require.ErrorIs(t, err, ErrQueryResponseTooLarge)
	assert.True(t, r.Exceeded())
	assert.Equal(t, 1, stub.GetStateCallCount(), "a repeated key must not cost another ledger read")
}

func TestBoundedReader_ExactBoundary(t *testing.T) {
	stub := stubWith(map[string][]byte{"a": make([]byte, 10)})

	_, err := newBoundedReader(stub, 10).Get("a")
	require.NoError(t, err, "a value of exactly the budget is allowed")

	_, err = newBoundedReader(stub, 9).Get("a")
	require.ErrorIs(t, err, ErrQueryResponseTooLarge, "one byte over the budget is rejected")
}

func TestBoundedReader_StopsReadingOnceExceeded(t *testing.T) {
	stub := stubWith(map[string][]byte{"big": make([]byte, 100), "other": []byte("x")})
	r := newBoundedReader(stub, 50)

	_, err := r.Get("big")
	require.ErrorIs(t, err, ErrQueryResponseTooLarge)
	calls := stub.GetStateCallCount()

	for _, k := range []string{"big", "other", "never-seen"} {
		_, err := r.Get(k)
		require.ErrorIs(t, err, ErrQueryResponseTooLarge)
	}
	assert.Equal(t, calls, stub.GetStateCallCount(), "no ledger read after the budget is spent")
}

func TestBoundedReader_EmptyAndMissingValuesAreFree(t *testing.T) {
	stub := stubWith(nil)
	r := newBoundedReader(stub, 1)

	for range 100 {
		v, err := r.Get("missing")
		require.NoError(t, err)
		assert.Empty(t, v)
	}
	assert.False(t, r.Exceeded())
}

func TestBoundedReader_LedgerErrorIsReturnedAndNotCached(t *testing.T) {
	boom := errors.New("boom")
	stub := &fakeStub{get: func(call int, _ string) ([]byte, error) {
		if call == 0 {
			return nil, boom
		}

		return []byte("ok"), nil
	}}
	r := newBoundedReader(stub, 100)

	_, err := r.Get("k")
	require.ErrorIs(t, err, boom)
	assert.False(t, r.Exceeded())

	v, err := r.Get("k")
	require.NoError(t, err)
	assert.Equal(t, []byte("ok"), v)
	assert.Equal(t, 2, stub.GetStateCallCount())
}

func TestBoundedReader_NoOverflow(t *testing.T) {
	stub := stubWith(map[string][]byte{"a": make([]byte, 8)})
	r := newBoundedReader(stub, int(^uint(0)>>1)) // math.MaxInt

	for range 4 {
		_, err := r.Get("a")
		require.NoError(t, err)
	}
	assert.False(t, r.Exceeded())
}
