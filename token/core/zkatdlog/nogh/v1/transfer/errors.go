/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import (
	"github.com/LFDT-Panurus/panurus/internal/errclass"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Error classes. Each sentinel of the package is in one of these classes, and every error that
// Action.Validate and Action.Deserialize return is in ErrInvalidTransfer. Callers match a class with
// errors.Is; the per-check detail sentinels are unexported.
var (
	// ErrInvalidTransfer is the class of the errors returned when a transfer action, or the
	// inputs and outputs given to generate one, are malformed: they fail structural validation,
	// deserialization or a resource limit, or the proof does not verify (ErrInvalidTransferProof).
	ErrInvalidTransfer = errors.New("invalid transfer action")
	// ErrInvalidTransferProof is returned when the proof of a transfer action, or one of its
	// type-and-sum or range sub-proofs, does not verify. It is in the ErrInvalidTransfer class.
	ErrInvalidTransferProof = errclass.New(ErrInvalidTransfer, "invalid transfer proof")
	// ErrInvalidSameOwner is returned when the same-owner signature of a transfer action is
	// malformed. It is in the ErrInvalidTransfer class.
	ErrInvalidSameOwner = errclass.New(ErrInvalidTransfer, "invalid same-owner signature")
)

// Details of ErrInvalidTransfer.
var (
	errMismatchedTokensOpenings    = errclass.New(ErrInvalidTransfer, "number of tokens to be spent does not match number of openings")
	errMismatchedValuesRecipients  = errclass.New(ErrInvalidTransfer, "number of values does not match number of recipients")
	errMismatchedTokenTypes        = errclass.New(ErrInvalidTransfer, "cannot generate transfer: please choose inputs of the same token type")
	errMismatchedRecipientsOutputs = errclass.New(ErrInvalidTransfer, "number of recipients does not match number of outputs")
	errMismatchedInputsTokens      = errclass.New(ErrInvalidTransfer, "number of inputs does not match number of input tokens")
	errInvalidInputs               = errclass.New(ErrInvalidTransfer, "invalid number of token inputs, expected at least 1")
	errEmptyInput                  = errclass.New(ErrInvalidTransfer, "invalid input, empty input")
	errEmptyInputID                = errclass.New(ErrInvalidTransfer, "invalid input's ID, it is empty")
	errEmptyInputTxID              = errclass.New(ErrInvalidTransfer, "invalid input's ID, tx id is empty")
	errEmptyInputToken             = errclass.New(ErrInvalidTransfer, "invalid input's token, empty token")
	errInvalidOutputs              = errclass.New(ErrInvalidTransfer, "invalid number of token outputs, expected at least 1")
	errEmptyOutputToken            = errclass.New(ErrInvalidTransfer, "invalid output token, empty token")
	errInvalidVersion              = errclass.New(ErrInvalidTransfer, "invalid transfer version")
	errInvalidTokenWitness         = errclass.New(ErrInvalidTransfer, "invalid token witness")
	errInvalidTokenWitnessValue    = errclass.New(ErrInvalidTransfer, "invalid token witness value")
	errInvalidProofType            = errclass.New(ErrInvalidTransfer, "Type is invalid")
	errEmptyProof                  = errclass.New(ErrInvalidTransfer, "proof cannot be empty")
	// errProofTypeMismatch is returned when the proof type in the action refers to a range-proof
	// algorithm whose params sub-struct is not populated in PublicParams. This prevents an attacker
	// from selecting a verifier whose params sub-struct is nil (nil-deref / algorithm confusion).
	errProofTypeMismatch = errclass.New(ErrInvalidTransfer, "proof type in action is not available in public parameters")
)

// Details of ErrInvalidTransferProof.
var (
	errMissingTypeAndSumProof      = errclass.New(ErrInvalidTransferProof, "invalid transfer proof: missing type-and-sum proof")
	errMissingRangeProof           = errclass.New(ErrInvalidTransferProof, "invalid transfer proof: missing range proof")
	errInvalidSumAndTypeProof      = errclass.New(ErrInvalidTransferProof, "invalid sum and type proof")
	errInvalidRangeProof           = errclass.New(ErrInvalidTransferProof, "invalid range proof")
	errMissingSumAndTypeComponents = errclass.New(ErrInvalidTransferProof, "invalid sum and type proof: missing components")
	errMissingSumAndTypeInputValue = errclass.New(ErrInvalidTransferProof, "invalid sum and type proof: missing input value")
	errSumAndTypeChallengeMismatch = errclass.New(ErrInvalidTransferProof, "invalid sum and type proof: challenge mismatch")
	errInvalidCommitmentToType     = errclass.New(ErrInvalidTransferProof, "CommitmentToType is invalid")
	errInvalidInputBlindingFactors = errclass.New(ErrInvalidTransferProof, "InputBlindingFactors are invalid")
	errInvalidInputValues          = errclass.New(ErrInvalidTransferProof, "InputValues are invalid")
	errInvalidTypeBlindingFactor   = errclass.New(ErrInvalidTransferProof, "TypeBlindingFactor is invalid")
	errInvalidEqualityOfSum        = errclass.New(ErrInvalidTransferProof, "EqualityOfSum is invalid")
	errInvalidChallenge            = errclass.New(ErrInvalidTransferProof, "Challenge is invalid")
)

// errMissingTranscript is returned when a sub-protocol prover or verifier is used without the
// Fiat-Shamir transcript inherited from its caller (see WithTranscript). Callers match
// fiatshamir.ErrMissingTranscript.
var errMissingTranscript = fiatshamir.ErrMissingTranscript
