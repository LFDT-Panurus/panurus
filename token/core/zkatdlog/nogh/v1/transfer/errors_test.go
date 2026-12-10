/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import (
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/stretchr/testify/require"
)

// TestErrorClasses checks that every sentinel of the package is in its exported class, so that
// callers can match the class instead of the unexported detail.
func TestErrorClasses(t *testing.T) {
	proofDetails := []error{
		errMissingTypeAndSumProof, errMissingRangeProof, errInvalidSumAndTypeProof,
		errInvalidRangeProof, errMissingSumAndTypeComponents, errMissingSumAndTypeInputValue,
		errSumAndTypeChallengeMismatch, errInvalidCommitmentToType, errInvalidInputBlindingFactors,
		errInvalidInputValues, errInvalidTypeBlindingFactor, errInvalidEqualityOfSum,
		errInvalidChallenge,
	}
	transferDetails := []error{
		ErrInvalidTransferProof, ErrInvalidSameOwner,
		ErrTooManyInputs, ErrTooManyOutputs, ErrTooManyMetadataEntries,
		ErrMetadataKeyTooLarge, ErrMetadataValueTooLarge, ErrProofTooLarge,
		errMismatchedTokensOpenings, errMismatchedValuesRecipients, errMismatchedTokenTypes,
		errMismatchedRecipientsOutputs, errMismatchedInputsTokens, errInvalidInputs,
		errEmptyInput, errEmptyInputID, errEmptyInputTxID, errEmptyInputToken, errInvalidOutputs,
		errEmptyOutputToken, errInvalidVersion, errInvalidTokenWitness, errInvalidTokenWitnessValue,
		errInvalidProofType, errEmptyProof, errProofTypeMismatch,
	}
	for _, detail := range append(transferDetails, proofDetails...) {
		require.ErrorIs(t, detail, ErrInvalidTransfer, "[%s] not in class [%s]", detail, ErrInvalidTransfer)
	}
	for _, detail := range proofDetails {
		require.ErrorIs(t, detail, ErrInvalidTransferProof, "[%s] not in class [%s]", detail, ErrInvalidTransferProof)
	}
	require.NotErrorIs(t, errEmptyInputID, ErrInvalidTransferProof)
	require.ErrorIs(t, errMissingTranscript, fiatshamir.ErrMissingTranscript)

	// Messages do not change: the class is not appended to the detail.
	require.EqualError(t, errEmptyInputID, "invalid input's ID, it is empty")
	require.EqualError(t, ErrInvalidTransferProof, "invalid transfer proof")
}

// TestErrorClassesReturned checks the classes on errors that the package returns.
func TestErrorClassesReturned(t *testing.T) {
	err := (&Action{Inputs: []*ActionInput{{}}}).Validate()
	require.ErrorIs(t, err, errEmptyInputID)
	require.ErrorIs(t, err, ErrInvalidTransfer)
	require.NotErrorIs(t, err, ErrInvalidTransferProof)

	err = (&Action{}).Deserialize([]byte("not a transfer action"), math.BN254)
	require.ErrorIs(t, err, ErrInvalidTransfer)
}
