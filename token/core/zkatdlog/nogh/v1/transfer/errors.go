/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import (
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var (
	// errMismatchedTokensOpenings is returned when the number of tokens to be spent does not match the number of openings
	errMismatchedTokensOpenings = errors.New("number of tokens to be spent does not match number of openings")
	// errMismatchedValuesRecipients is returned when the number of values does not match the number of recipients
	errMismatchedValuesRecipients = errors.New("number of values does not match number of recipients")
	// errMismatchedTokenTypes is returned when inputs of different token types are chosen for a transfer
	errMismatchedTokenTypes = errors.New("cannot generate transfer: please choose inputs of the same token type")
	// errMismatchedRecipientsOutputs is returned when the number of recipients does not match the number of outputs
	errMismatchedRecipientsOutputs = errors.New("number of recipients does not match number of outputs")
	// errMismatchedInputsTokens is returned when the number of inputs does not match the number of input tokens
	errMismatchedInputsTokens = errors.New("number of inputs does not match number of input tokens")
	// errInvalidInputs is returned when the number of token inputs is invalid
	errInvalidInputs = errors.New("invalid number of token inputs, expected at least 1")
	// ErrInvalidSameOwner is returned when the same-owner signature of a transfer action is malformed.
	ErrInvalidSameOwner = errors.New("invalid same-owner signature")
	// errEmptyInput is returned when an input is empty
	errEmptyInput = errors.New("invalid input, empty input")
	// ErrEmptyInputID is returned when an input's ID is empty
	ErrEmptyInputID = errors.New("invalid input's ID, it is empty")
	// errEmptyInputTxID is returned when an input's ID tx id is empty
	errEmptyInputTxID = errors.New("invalid input's ID, tx id is empty")
	// errEmptyInputToken is returned when an input's token is empty
	errEmptyInputToken = errors.New("invalid input's token, empty token")
	// errInvalidOutputs is returned when the number of token outputs is invalid
	errInvalidOutputs = errors.New("invalid number of token outputs, expected at least 1")
	// errEmptyOutputToken is returned when an output token is empty
	errEmptyOutputToken = errors.New("invalid output token, empty token")
	// errInvalidVersion is returned when a transfer version is invalid
	errInvalidVersion = errors.New("invalid transfer version")
	// errInvalidTransferProof is returned when a transfer proof is invalid
	errInvalidTransferProof = errors.New("invalid transfer proof")
	// errMissingTypeAndSumProof is returned when a type-and-sum proof is missing from a transfer proof
	errMissingTypeAndSumProof = errors.New("invalid transfer proof: missing type-and-sum proof")
	// errMissingRangeProof is returned when a range proof is missing from a transfer proof
	errMissingRangeProof = errors.New("invalid transfer proof: missing range proof")
	// errInvalidTokenWitness is returned when a token witness is invalid
	errInvalidTokenWitness = errors.New("invalid token witness")
	// errInvalidTokenWitnessValue is returned when a token witness value is invalid
	errInvalidTokenWitnessValue = errors.New("invalid token witness value")
	// errInvalidSumAndTypeProof is returned when a sum and type proof is invalid
	errInvalidSumAndTypeProof = errors.New("invalid sum and type proof")
	// errInvalidRangeProof is returned when the range proof is invalid
	errInvalidRangeProof = errors.New("invalid range proof")
	// errMissingSumAndTypeComponents is returned when components are missing from a sum and type proof
	errMissingSumAndTypeComponents = errors.New("invalid sum and type proof: missing components")
	// errMissingSumAndTypeInputValue is returned when an input value is missing from a sum and type proof
	errMissingSumAndTypeInputValue = errors.New("invalid sum and type proof: missing input value")
	// errSumAndTypeChallengeMismatch is returned when there is a challenge mismatch in a sum and type proof
	errSumAndTypeChallengeMismatch = errors.New("invalid sum and type proof: challenge mismatch")
	// errMissingTranscript is returned when a sub-protocol prover or verifier is used without the
	// Fiat-Shamir transcript inherited from its caller (see WithTranscript)
	errMissingTranscript = fiatshamir.ErrMissingTranscript
	// errInvalidCommitmentToType is returned when a commitment to type is invalid
	errInvalidCommitmentToType = errors.New("CommitmentToType is invalid")
	// errInvalidInputBlindingFactors is returned when input blinding factors are invalid
	errInvalidInputBlindingFactors = errors.New("InputBlindingFactors are invalid")
	// errInvalidInputValues is returned when input values are invalid
	errInvalidInputValues = errors.New("InputValues are invalid")
	// errInvalidProofType is returned when a proof type is invalid
	errInvalidProofType = errors.New("Type is invalid")
	// errProofTypeMismatch is returned when the proof type in the action refers to a range-proof
	// algorithm whose params sub-struct is not populated in PublicParams. This prevents an attacker
	// from selecting a verifier whose params sub-struct is nil (nil-deref / algorithm confusion).
	errProofTypeMismatch = errors.New("proof type in action is not available in public parameters")
	// errInvalidTypeBlindingFactor is returned when a type blinding factor is invalid
	errInvalidTypeBlindingFactor = errors.New("TypeBlindingFactor is invalid")
	// errInvalidEqualityOfSum is returned when equality of sum is invalid
	errInvalidEqualityOfSum = errors.New("EqualityOfSum is invalid")
	// errInvalidChallenge is returned when a challenge is invalid
	errInvalidChallenge = errors.New("Challenge is invalid")
	// errEmptyProof is returned when the proof is empty
	errEmptyProof = errors.New("proof cannot be empty")
)
