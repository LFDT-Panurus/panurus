/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var (
	// errMissingTranscript is returned when a prover or verifier is used without the
	// Fiat-Shamir transcript its caller must give it (see WithTranscript)
	errMissingTranscript = fiatshamir.ErrMissingTranscript
	// errOwnerTokenMismatch is returned when the number of owners does not match the number of tokens
	errOwnerTokenMismatch = errors.New("number of owners does not match number of tokens")
	// errNilOutput is returned when there is a nil output in an issue action
	errNilOutput = errors.New("nil output in issue action")
	// errNilOutputData is returned when an issue action output has a nil commitment
	errNilOutputData = errors.New("nil output commitment in issue action")
	// errInvalidOutput is returned when an issue action output fails structural validation
	errInvalidOutput = errors.New("invalid output in issue action")
	// errInvalidProtocolVersion is returned when the protocol version is invalid
	errInvalidProtocolVersion = errors.New("invalid protocol version")
	// errIssuerNotSet is returned when the issuer is not set
	errIssuerNotSet = errors.New("issuer is not set")
	// errNilInput is returned when there is a nil input in an issue action
	errNilInput = errors.New("nil input in issue action")
	// errNilInputToken is returned when there is a nil input token in an issue action
	errNilInputToken = errors.New("nil input token in issue action")
	// errNilInputID is returned when there is a nil input id in an issue action
	errNilInputID = errors.New("nil input id in issue action")
	// errNoOutputs is returned when there are no outputs in an issue action
	errNoOutputs = errors.New("no outputs in issue action")
	// errNilPublicParameters is returned when public parameters are nil
	errNilPublicParameters = errors.New("failed to generate ZK Issue: nil public parameters")
	// errInvalidPublicParameters is returned when public parameters are invalid
	errInvalidPublicParameters = errors.New("failed to generate ZK Issue: please initialize public parameters with an admissible curve")
	// errNilSigner is returned when the signer is nil
	errNilSigner = errors.New("failed to generate ZK Issue: please initialize signer")
	// errInvalidTokenWitness is returned when the token witness is invalid
	errInvalidTokenWitness = errors.New("invalid token witness")
	// errInvalidInputs is returned when the number of token witnesses is invalid
	errInvalidInputs = errors.New("invalid number of token witnesses, expected at least 1")
	// errInvalidTokenWitnessValues is returned when the token witness values are invalid
	errInvalidTokenWitnessValues = errors.New("invalid token witness values")
	// errGetRNGFailed is returned when the RNG cannot be obtained
	errGetRNGFailed = errors.New("failed to get RNG")
	// errGetIssueProverFailed is returned when the issue prover cannot be obtained
	errGetIssueProverFailed = errors.New("cannot get issue prover")
	// errInvalidSameTypeProof is returned when the same type proof is invalid
	errInvalidSameTypeProof = errors.New("invalid same type proof")
	// errInvalidIssueProof is returned when the issue proof is invalid
	errInvalidIssueProof = errors.New("invalid issue proof")
	// errProveTypeFailed is returned when the type proof fails
	errProveTypeFailed = errors.New("couldn't prove type during the issue")
	// errVerifySameTypeProofFailed is returned when the same type proof verification fails
	errVerifySameTypeProofFailed = errors.New("failed to verify same type proof")
	// errGenerateZKProof is returned when the ZK proof generation fails
	errGenerateZKProof = errors.New("failed to generate zero knwoledge proof for issue")
	// errGenerateIssueProofFailed is returned when the issue proof generation fails
	errGenerateIssueProofFailed = errors.New("failed to generate issue proof")
	// errGenerateRangeProofFailed is returned when the range proof generation fails
	errGenerateRangeProofFailed = errors.New("failed to generate range proof for issue")
	// errSignTokenActionsNilSigner is returned when the signer is nil while signing token actions
	errSignTokenActionsNilSigner = errors.New("failed to sign Token Actions: please initialize signer")
	// errSerializeInputsFailed is returned when inputs serialization fails
	errSerializeInputsFailed = errors.New("failed to serialize inputs")
	// errSerializeOutputFailed is returned when output serialization fails
	errSerializeOutputFailed = errors.New("failed to serialize output")
	// errSerializeOutputsFailed is returned when outputs serialization fails
	errSerializeOutputsFailed = errors.New("failed to serialize outputs")
	// errDeserializeIssueActionFailed is returned when issue action deserialization fails
	errDeserializeIssueActionFailed = errors.New("failed to deserialize issue action")
	// errDeserializeOutputFailed is returned when output deserialization fails
	errDeserializeOutputFailed = errors.New("failed to deserialize output")
	// errUnmarshalSameTypeFailed is returned when same type proof unmarshalling fails
	errUnmarshalSameTypeFailed = errors.New("failed to initialize unmarshaller")
	// errDeserializeProofFailed is returned when proof deserialization fails
	errDeserializeProofFailed = errors.New("failed to deserialize proof")
	// errGetTokensFailed is returned when token generation fails
	errGetTokensFailed = errors.New("failed to generate tokens")
	// errSerializeSignerFailed is returned when signer serialization fails
	errSerializeSignerFailed = errors.New("failed to serialize signer")
	// errCreateActionFailed is returned when action creation fails
	errCreateActionFailed = errors.New("failed to create issue action")
	// errDeserializeTypeFailed is returned when type deserialization fails
	errDeserializeTypeFailed = errors.New("failed to deserialize type")
	// errDeserializeBlindingFactorFailed is returned when blinding factor deserialization fails
	errDeserializeBlindingFactorFailed = errors.New("failed to deserialize blinding factor")
	// errDeserializeChallengeFailed is returned when challenge deserialization fails
	errDeserializeChallengeFailed = errors.New("failed to deserialize challenge")
	// errDeserializeCommitmentToTypeFailed is returned when commitment to type deserialization fails
	errDeserializeCommitmentToTypeFailed = errors.New("failed to deserialize commitment to type")
	// errEmptyProof is returned when the proof is empty
	errEmptyProof       = errors.New("proof cannot be empty")
	errInvalidProofType = errors.New("invalid proof type")
	// errProofTypeMismatch is returned when the proof type in the action refers to a range-proof
	// algorithm whose params sub-struct is not populated in PublicParams. This prevents an attacker
	// from selecting a verifier whose params sub-struct is nil (nil-deref / algorithm confusion).
	errProofTypeMismatch = errors.New("proof type in action is not available in public parameters")
)
