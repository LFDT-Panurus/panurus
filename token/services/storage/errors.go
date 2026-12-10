/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package storage

import (
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var (
	ErrNotSupported = errors.New("not supported")
	// ErrTxNotFound is wrapped by the error of a recovery Handler when the ledger
	// answered that it has no such transaction. A failure to get an answer, such
	// as an unavailable committer or a timeout, does not wrap it.
	ErrTxNotFound = errors.New("transaction not found on ledger")
)
