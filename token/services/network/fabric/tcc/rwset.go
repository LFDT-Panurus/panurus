/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc

import (
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
)

type rwsWrapper struct {
	stub shim.ChaincodeStubInterface
	// reader, when set, serves the reads: used by the read-only queries to bound their response.
	reader *boundedReader
}

func (rwset *rwsWrapper) SetState(namespace string, key string, value []byte) error {
	return rwset.stub.PutState(key, value)
}

func (rwset *rwsWrapper) GetState(namespace string, key string) ([]byte, error) {
	if rwset.reader != nil {
		return rwset.reader.Get(key)
	}

	return rwset.stub.GetState(key)
}

func (rwset *rwsWrapper) DeleteState(namespace string, key string) error {
	return rwset.stub.DelState(key)
}
