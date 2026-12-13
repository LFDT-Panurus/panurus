/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package auditor

// Test-only aliases of unexported identifiers used by the external tests of this package.
type (
	LockConfigRaw = lockConfigRaw
)

var (
	DefaultLockConfig = defaultLockConfig
	GetByTMSID        = getByTMSID
	LoadLockConfig    = loadLockConfig
)
