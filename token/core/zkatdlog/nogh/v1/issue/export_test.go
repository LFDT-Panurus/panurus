/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

// Aliases for the external tests of this package.

type (
	CSPProof         = cspProof
	SameTypeProver   = sameTypeProver
	SameTypeVerifier = sameTypeVerifier
)

var (
	ErrInvalidIssueProof         = errInvalidIssueProof
	ErrInvalidPublicParameters   = errInvalidPublicParameters
	ErrInvalidSameTypeProof      = errInvalidSameTypeProof
	ErrInvalidTokenWitness       = errInvalidTokenWitness
	ErrMissingTranscript         = errMissingTranscript
	ErrNilOutputData             = errNilOutputData
	ErrNilPublicParameters       = errNilPublicParameters
	ErrNilSigner                 = errNilSigner
	ErrProofTypeMismatch         = errProofTypeMismatch
	ErrSignTokenActionsNilSigner = errSignTokenActionsNilSigner
	ErrUnmarshalSameTypeFailed   = errUnmarshalSameTypeFailed
	NewBulletProofProver         = newBulletProofProver
	NewBulletProofVerifier       = newBulletProofVerifier
	NewCSPBasedProver            = newCSPBasedProver
	NewCSPVerifier               = newCSPVerifier
	NewSameTypeProver            = newSameTypeProver
	NewSameTypeVerifier          = newSameTypeVerifier
)
