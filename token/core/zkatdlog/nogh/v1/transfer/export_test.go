/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

// Detail sentinels re-exported for the external tests in package transfer_test.
var (
	ErrInvalidInputs               = errInvalidInputs
	ErrEmptyInput                  = errEmptyInput
	ErrEmptyInputID                = errEmptyInputID
	ErrEmptyInputTxID              = errEmptyInputTxID
	ErrEmptyInputToken             = errEmptyInputToken
	ErrInvalidOutputs              = errInvalidOutputs
	ErrEmptyOutputToken            = errEmptyOutputToken
	ErrInvalidTokenWitness         = errInvalidTokenWitness
	ErrInvalidProofType            = errInvalidProofType
	ErrEmptyProof                  = errEmptyProof
	ErrProofTypeMismatch           = errProofTypeMismatch
	ErrMissingTypeAndSumProof      = errMissingTypeAndSumProof
	ErrMissingSumAndTypeComponents = errMissingSumAndTypeComponents
	ErrSumAndTypeChallengeMismatch = errSumAndTypeChallengeMismatch
	ErrInvalidCommitmentToType     = errInvalidCommitmentToType
	ErrInvalidInputBlindingFactors = errInvalidInputBlindingFactors
	ErrInvalidInputValues          = errInvalidInputValues
	ErrInvalidTypeBlindingFactor   = errInvalidTypeBlindingFactor
	ErrInvalidEqualityOfSum        = errInvalidEqualityOfSum
	ErrInvalidChallenge            = errInvalidChallenge
	ErrMissingTranscript           = errMissingTranscript
)
