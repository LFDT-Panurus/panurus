/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package validator

import "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/issue"

// Aliases for the external tests of this package.

type (
	ActionDeserializer = actionDeserializer
)

var (
	ErrIssuerNotAuthorized         = errIssuerNotAuthorized
	ErrMissingIssuer               = errMissingIssuer
	ErrOpenPolicyIssueWithInputs   = issue.ErrOpenPolicyIssueWithInputs
	IssueValidate                  = issueValidate
	TransferHTLCValidate           = transferHTLCValidate
	TransferSignatureValidate      = transferSignatureValidate
	TransferUpgradeWitnessValidate = transferUpgradeWitnessValidate
	TransferZKProofValidate        = transferZKProofValidate
)
