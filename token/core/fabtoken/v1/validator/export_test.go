/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package validator

// The aliases below expose unexported identifiers to the package's external tests.

// ActionDeserializer exposes actionDeserializer.
type ActionDeserializer = actionDeserializer

var (
	// IssueValidate exposes issueValidate.
	IssueValidate = issueValidate
	// TransferActionValidate exposes transferActionValidate.
	TransferActionValidate = transferActionValidate
	// TransferBalanceValidate exposes transferBalanceValidate.
	TransferBalanceValidate = transferBalanceValidate
	// TransferHTLCValidate exposes transferHTLCValidate.
	TransferHTLCValidate = transferHTLCValidate
)
