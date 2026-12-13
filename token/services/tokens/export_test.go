/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tokens

// Test-only aliases of unexported identifiers used by the external tests of this package.
type ()

var (
	NewDBStorage           = newDBStorage
	NewService             = newService
	NewTokenProcessorEvent = newTokenProcessorEvent
	NewTransaction         = newTransaction
)
