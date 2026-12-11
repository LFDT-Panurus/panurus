/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/stretchr/testify/require"
)

// TestErrorClasses checks that every sentinel of the package is in its exported class, so that
// callers can match the class instead of the unexported detail.
func TestErrorClasses(t *testing.T) {
	classes := map[error][]error{
		ErrInvalidIssue: {
			ErrInvalidIssueProof,
			ErrOpenPolicyIssueWithInputs,
			ErrTooManyInputs, ErrTooManyOutputs, ErrTooManyMetadataEntries,
			ErrMetadataKeyTooLarge, ErrMetadataValueTooLarge, ErrProofTooLarge,
			errNilOutput, errNilOutputData, errInvalidOutput, errInvalidProtocolVersion,
			errIssuerNotSet, errNilInput, errNilInputToken, errNilInputID, errNoOutputs,
			errDeserializeIssueActionFailed, errUnmarshalReceiversMetadataFailed,
			errDeserializeOutputFailed, errUnmarshalSameTypeFailed, errDeserializeProofFailed,
			errDeserializeTypeFailed, errDeserializeBlindingFactorFailed,
			errDeserializeChallengeFailed, errDeserializeCommitmentToTypeFailed,
			errEmptyProof, errInvalidProofType, errProofTypeMismatch,
			errInvalidSameTypeProof, errVerifySameTypeProofFailed,
		},
		ErrInvalidIssueProof: {errInvalidSameTypeProof, errVerifySameTypeProofFailed},
		ErrIssueGeneration: {
			errOwnerTokenMismatch, errNilPublicParameters, errInvalidPublicParameters, errNilSigner,
			errInvalidTokenWitness, errInvalidInputs, errInvalidTokenWitnessValues, errGetRNGFailed,
			errGetIssueProverFailed, errProveTypeFailed, errGenerateZKProof,
			errGenerateIssueProofFailed, errGenerateRangeProofFailed, errSignTokenActionsNilSigner,
			errSerializeInputsFailed, errSerializeOutputFailed, errSerializeOutputsFailed,
			errGetTokensFailed, errSerializeSignerFailed, errCreateActionFailed,
		},
	}
	for class, details := range classes {
		for _, detail := range details {
			require.ErrorIs(t, detail, class, "[%s] not in class [%s]", detail, class)
		}
	}
	require.NotErrorIs(t, ErrIssueGeneration, ErrInvalidIssue)
	require.NotErrorIs(t, ErrInvalidIssue, ErrIssueGeneration)
	require.NotErrorIs(t, errNilSigner, ErrInvalidIssue)
	require.NotErrorIs(t, errNilOutput, ErrIssueGeneration)
	require.NotErrorIs(t, errNilOutput, ErrInvalidIssueProof)
	require.ErrorIs(t, errMissingTranscript, fiatshamir.ErrMissingTranscript)

	// Messages do not change: the class is not appended to the detail.
	require.EqualError(t, errNilOutput, "nil output in issue action")
	require.EqualError(t, ErrInvalidIssueProof, "invalid issue proof")
}

// TestErrorClassesReturned checks the classes on errors that the package returns.
func TestErrorClassesReturned(t *testing.T) {
	err := (&Action{Outputs: []*token.Token{nil}}).Validate()
	require.ErrorIs(t, err, errIssuerNotSet)
	require.ErrorIs(t, err, ErrInvalidIssue)

	err = (&Action{}).Deserialize([]byte("not an issue action"), math.BN254)
	require.ErrorIs(t, err, errDeserializeIssueActionFailed)
	require.ErrorIs(t, err, ErrInvalidIssue)

	_, err = NewAction(nil, []*math.G1{nil}, nil, nil)
	require.ErrorIs(t, err, errOwnerTokenMismatch)
	require.ErrorIs(t, err, ErrIssueGeneration)
	require.NotErrorIs(t, err, ErrInvalidIssue)
}
