/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc

import (
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
)

// boundedReader serves the ledger reads of one read-only query. It reads each distinct key once,
// so a request that repeats a key costs one GetState, and it charges the size of every value it
// returns, repeats included, to a byte budget. Once the budget is spent it stops reading.
//
// It is not safe for concurrent use: one instance serves one chaincode invocation.
type boundedReader struct {
	stub     shim.ChaincodeStubInterface
	limit    int
	used     int
	exceeded bool
	cache    map[string][]byte
}

func newBoundedReader(stub shim.ChaincodeStubInterface, limit int) *boundedReader {
	return &boundedReader{stub: stub, limit: limit, cache: map[string][]byte{}}
}

// Get returns the value of key. It returns ErrQueryResponseTooLarge once the values returned so
// far, plus this one, exceed the budget; every later call fails the same way without a ledger read.
func (r *boundedReader) Get(key string) ([]byte, error) {
	if r.exceeded {
		return nil, ErrQueryResponseTooLarge
	}
	v, ok := r.cache[key]
	if !ok {
		var err error
		v, err = r.stub.GetState(key)
		if err != nil {
			return nil, err
		}
		r.cache[key] = v
	}
	// the budget is a plain sum: len(v) <= limit-used cannot overflow
	if len(v) > r.limit-r.used {
		r.exceeded = true
		// drop what was cached: the query is over
		r.cache = nil

		return nil, errors.Wrapf(ErrQueryResponseTooLarge, "limit [%d] bytes", r.limit)
	}
	r.used += len(v)

	return v, nil
}

// Exceeded reports whether the budget was spent.
func (r *boundedReader) Exceeded() bool { return r.exceeded }
