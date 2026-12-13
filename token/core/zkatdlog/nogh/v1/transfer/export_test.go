/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import math "github.com/IBM/mathlib"

// Aliases for the external tests of this package.

type (
	CSPProof           = cspProof
	Proof              = proof
	Prover             = prover
	TypeAndSumProof    = typeAndSumProof
	TypeAndSumProver   = typeAndSumProver
	TypeAndSumVerifier = typeAndSumVerifier
	TypeAndSumWitness  = typeAndSumWitness
)

var (
	ErrEmptyInput                  = errEmptyInput
	ErrEmptyInputToken             = errEmptyInputToken
	ErrEmptyInputTxID              = errEmptyInputTxID
	ErrEmptyOutputToken            = errEmptyOutputToken
	ErrEmptyProof                  = errEmptyProof
	ErrInvalidChallenge            = errInvalidChallenge
	ErrInvalidCommitmentToType     = errInvalidCommitmentToType
	ErrInvalidEqualityOfSum        = errInvalidEqualityOfSum
	ErrInvalidInputBlindingFactors = errInvalidInputBlindingFactors
	ErrInvalidInputValues          = errInvalidInputValues
	ErrInvalidInputs               = errInvalidInputs
	ErrInvalidOutputs              = errInvalidOutputs
	ErrInvalidProofType            = errInvalidProofType
	ErrInvalidTokenWitness         = errInvalidTokenWitness
	ErrInvalidTransferProof        = errInvalidTransferProof
	ErrInvalidTypeBlindingFactor   = errInvalidTypeBlindingFactor
	ErrMetadataKeyTooLarge         = errMetadataKeyTooLarge
	ErrMetadataValueTooLarge       = errMetadataValueTooLarge
	ErrMissingSumAndTypeComponents = errMissingSumAndTypeComponents
	ErrMissingTranscript           = errMissingTranscript
	ErrMissingTypeAndSumProof      = errMissingTypeAndSumProof
	ErrProofTypeMismatch           = errProofTypeMismatch
	ErrSumAndTypeChallengeMismatch = errSumAndTypeChallengeMismatch
	ErrTooManyMetadataEntries      = errTooManyMetadataEntries
	NewAction                      = newAction
	NewActionFromProtos            = newActionFromProtos
	NewBulletProofProver           = newBulletProofProver
	NewBulletProofVerifier         = newBulletProofVerifier
	NewCSPBasedProver              = newCSPBasedProver
	NewCSPVerifier                 = newCSPVerifier
	NewProver                      = newProver
	NewTypeAndSumProver            = newTypeAndSumProver
	NewTypeAndSumVerifier          = newTypeAndSumVerifier
	NewTypeAndSumWitness           = newTypeAndSumWitness
)

// newActionFromProtos creates a new action from protos, rejecting elements not on curve.
func newActionFromProtos(raw []byte, curve math.CurveID) (*Action, error) {
	action := &Action{}
	err := action.Deserialize(raw, curve)
	if err != nil {
		return nil, err
	}

	return action, nil
}
