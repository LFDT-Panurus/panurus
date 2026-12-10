/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	"github.com/LFDT-Panurus/panurus/internal/errclass"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Error classes. Each sentinel of the package is in one of these classes, and every error that
// Action.Validate and Action.Deserialize return is in ErrInvalidIssue. Callers match a class with
// errors.Is; the per-check detail sentinels are unexported.
var (
	// ErrInvalidIssue is the class of the errors returned when an issue action is malformed: it
	// fails structural validation, deserialization, a resource limit or the issuer policy, or its
	// proof does not verify (ErrInvalidIssueProof).
	ErrInvalidIssue = errors.New("invalid issue action")
	// ErrInvalidIssueProof is returned when the proof of an issue action does not verify. It is
	// in the ErrInvalidIssue class.
	ErrInvalidIssueProof = errclass.New(ErrInvalidIssue, "invalid issue proof")
	// ErrIssueGeneration is the class of the errors returned when an issue action or its proof
	// cannot be generated, for example because of nil public parameters, a nil signer or an
	// invalid token witness.
	ErrIssueGeneration = errors.New("cannot generate issue")
)

// Details of ErrInvalidIssue.
var (
	errNilOutput                         = errclass.New(ErrInvalidIssue, "nil output in issue action")
	errNilOutputData                     = errclass.New(ErrInvalidIssue, "nil output commitment in issue action")
	errInvalidOutput                     = errclass.New(ErrInvalidIssue, "invalid output in issue action")
	errInvalidProtocolVersion            = errclass.New(ErrInvalidIssue, "invalid protocol version")
	errIssuerNotSet                      = errclass.New(ErrInvalidIssue, "issuer is not set")
	errNilInput                          = errclass.New(ErrInvalidIssue, "nil input in issue action")
	errNilInputToken                     = errclass.New(ErrInvalidIssue, "nil input token in issue action")
	errNilInputID                        = errclass.New(ErrInvalidIssue, "nil input id in issue action")
	errNoOutputs                         = errclass.New(ErrInvalidIssue, "no outputs in issue action")
	errDeserializeIssueActionFailed      = errclass.New(ErrInvalidIssue, "failed to deserialize issue action")
	errUnmarshalReceiversMetadataFailed  = errclass.New(ErrInvalidIssue, "failed unmarshalling receivers metadata")
	errDeserializeOutputFailed           = errclass.New(ErrInvalidIssue, "failed to deserialize output")
	errUnmarshalSameTypeFailed           = errclass.New(ErrInvalidIssue, "failed to initialize unmarshaller")
	errDeserializeProofFailed            = errclass.New(ErrInvalidIssue, "failed to deserialize proof")
	errDeserializeTypeFailed             = errclass.New(ErrInvalidIssue, "failed to deserialize type")
	errDeserializeBlindingFactorFailed   = errclass.New(ErrInvalidIssue, "failed to deserialize blinding factor")
	errDeserializeChallengeFailed        = errclass.New(ErrInvalidIssue, "failed to deserialize challenge")
	errDeserializeCommitmentToTypeFailed = errclass.New(ErrInvalidIssue, "failed to deserialize commitment to type")
	errEmptyProof                        = errclass.New(ErrInvalidIssue, "proof cannot be empty")
	errInvalidProofType                  = errclass.New(ErrInvalidIssue, "invalid proof type")
	// errProofTypeMismatch is returned when the proof type in the action refers to a range-proof
	// algorithm whose params sub-struct is not populated in PublicParams. This prevents an attacker
	// from selecting a verifier whose params sub-struct is nil (nil-deref / algorithm confusion).
	errProofTypeMismatch = errclass.New(ErrInvalidIssue, "proof type in action is not available in public parameters")
)

// Details of ErrInvalidIssueProof.
var (
	errInvalidSameTypeProof      = errclass.New(ErrInvalidIssueProof, "invalid same type proof")
	errVerifySameTypeProofFailed = errclass.New(ErrInvalidIssueProof, "failed to verify same type proof")
)

// Details of ErrIssueGeneration.
var (
	errOwnerTokenMismatch        = errclass.New(ErrIssueGeneration, "number of owners does not match number of tokens")
	errNilPublicParameters       = errclass.New(ErrIssueGeneration, "failed to generate ZK Issue: nil public parameters")
	errInvalidPublicParameters   = errclass.New(ErrIssueGeneration, "failed to generate ZK Issue: please initialize public parameters with an admissible curve")
	errNilSigner                 = errclass.New(ErrIssueGeneration, "failed to generate ZK Issue: please initialize signer")
	errInvalidTokenWitness       = errclass.New(ErrIssueGeneration, "invalid token witness")
	errInvalidInputs             = errclass.New(ErrIssueGeneration, "invalid number of token witnesses, expected at least 1")
	errInvalidTokenWitnessValues = errclass.New(ErrIssueGeneration, "invalid token witness values")
	errGetRNGFailed              = errclass.New(ErrIssueGeneration, "failed to get RNG")
	errGetIssueProverFailed      = errclass.New(ErrIssueGeneration, "cannot get issue prover")
	errProveTypeFailed           = errclass.New(ErrIssueGeneration, "couldn't prove type during the issue")
	errGenerateZKProof           = errclass.New(ErrIssueGeneration, "failed to generate zero knwoledge proof for issue")
	errGenerateIssueProofFailed  = errclass.New(ErrIssueGeneration, "failed to generate issue proof")
	errGenerateRangeProofFailed  = errclass.New(ErrIssueGeneration, "failed to generate range proof for issue")
	errSignTokenActionsNilSigner = errclass.New(ErrIssueGeneration, "failed to sign Token Actions: please initialize signer")
	errSerializeInputsFailed     = errclass.New(ErrIssueGeneration, "failed to serialize inputs")
	errSerializeOutputFailed     = errclass.New(ErrIssueGeneration, "failed to serialize output")
	errSerializeOutputsFailed    = errclass.New(ErrIssueGeneration, "failed to serialize outputs")
	errGetTokensFailed           = errclass.New(ErrIssueGeneration, "failed to generate tokens")
	errSerializeSignerFailed     = errclass.New(ErrIssueGeneration, "failed to serialize signer")
	errCreateActionFailed        = errclass.New(ErrIssueGeneration, "failed to create issue action")
)

// errMissingTranscript is returned when a prover or verifier is used without the Fiat-Shamir
// transcript its caller must give it (see WithTranscript). Callers match
// fiatshamir.ErrMissingTranscript.
var errMissingTranscript = fiatshamir.ErrMissingTranscript
