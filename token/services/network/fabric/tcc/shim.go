/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc

import (
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
)

//go:generate counterfeiter -test -o fake_chaincode_stub_interface_test.go -fake-name ChaincodeStubInterface . ChaincodeStubInterface

// ChaincodeStubInterface is used by deployable chaincode apps to access and
// modify their ledgers
type ChaincodeStubInterface interface {
	shim.ChaincodeStubInterface
}
