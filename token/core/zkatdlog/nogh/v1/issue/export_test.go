/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

// Detail sentinels re-exported for the external tests in package issue_test.
var (
	ErrNilOutputData             = errNilOutputData
	ErrUnmarshalSameTypeFailed   = errUnmarshalSameTypeFailed
	ErrProofTypeMismatch         = errProofTypeMismatch
	ErrInvalidSameTypeProof      = errInvalidSameTypeProof
	ErrNilPublicParameters       = errNilPublicParameters
	ErrInvalidPublicParameters   = errInvalidPublicParameters
	ErrNilSigner                 = errNilSigner
	ErrInvalidTokenWitness       = errInvalidTokenWitness
	ErrSignTokenActionsNilSigner = errSignTokenActionsNilSigner
	ErrMissingTranscript         = errMissingTranscript
)
