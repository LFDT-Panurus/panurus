/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc

import (
	"encoding/hex"
)

const (
	claimPreImage = "htlc.cpi"
	lockHash      = "htlc.lh"
)

// ClaimKey returns the claim key for the passed byte array
func ClaimKey(v []byte) string {
	return claimPreImage + hex.EncodeToString(v)
}

// LockKey returns the lock key for the passed byte array
func LockKey(v []byte) string {
	return lockHash + hex.EncodeToString(v)
}

// LockValue returns the encoding of the value for a lock key
func LockValue(v []byte) []byte {
	return []byte(hex.EncodeToString(v))
}
