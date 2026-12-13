/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc

// Test-only aliases of unexported identifiers used by the external tests of this package.
const (
	ClaimPreImage = claimPreImage
	LockHash      = lockHash
)

type (
	ClaimSigner   = claimSigner
	ClaimVerifier = claimVerifier
)

var (
	NewOutputStream = newOutputStream
)
