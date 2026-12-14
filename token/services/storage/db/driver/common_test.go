/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMovementRecordString(t *testing.T) {
	// nil Amount must not panic.
	rNil := MovementRecord{
		TxID:         "tx1",
		EnrollmentID: "alice",
		TokenType:    "USD",
		Amount:       nil,
		Status:       Confirmed,
	}
	assert.Equal(t, "[tx1:alice:USD:<nil>:2]", rNil.String())

	// Arbitrary precision beyond int64 must not overflow or truncate.
	huge, ok := new(big.Int).SetString("1234567890123456789012345678901234567890", 10)
	assert.True(t, ok)
	rHuge := MovementRecord{
		TxID:         "tx2",
		EnrollmentID: "bob",
		TokenType:    "EUR",
		Amount:       huge,
		Status:       Pending,
	}
	assert.Equal(t, "[tx2:bob:EUR:1234567890123456789012345678901234567890:1]", rHuge.String())
}
