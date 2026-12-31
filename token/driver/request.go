/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"crypto/sha512"
	"errors"
	"fmt"

	"github.com/LFDT-Panurus/panurus/token/driver/internal/asn1fast"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/utils"
	protosv1 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/internal/util"
	"github.com/LFDT-Panurus/panurus/token/token"
	"google.golang.org/protobuf/proto"
)

const (
	// ProtocolV1 demarks the V1 version of the protocol.
	// This version uses a structured DER ASN.1 format with explicit Request and Anchor fields,
	// signed directly by every participant.
	ProtocolV1 = 1

	// ProtocolV2 demarks the V2 version of the protocol.
	// This version pre-hashes the canonical V1 DER ASN.1 signing payload once per transaction
	// with domain-separated SHA-512 so every owner, issuer, and auditor signature scheme signs
	// and verifies a fixed 89-byte message ("panurus/token-request/v2:" || SHA-512(...)).
	ProtocolV2 = 2

	// protocolV2SigningPrefix domain-separates V2 token request signing payloads both inside
	// the SHA-512 input and as an explicit prefix on the returned message:
	//   - Byte 0 ('p' = 0x70) != 0x30 (DER ASN.1 SEQUENCE), guaranteeing V1/V2 syntactic disjointness.
	//   - Byte 2 ('n' = 0x6e, protobuf wire type 6) guarantees rejection by proto.Unmarshal.
	protocolV2SigningPrefix = "panurus/token-request/v2:"

	// MaxAnchorSize defines the maximum allowed size for anchor parameter in bytes.
	// This limit prevents potential DoS attacks through excessive memory allocation.
	MaxAnchorSize = 128 // bytes
)

// Typed errors for protocol validation
var (
	// ErrAnchorEmpty is returned when the anchor parameter is empty
	ErrAnchorEmpty = errors.New("anchor cannot be empty")

	// ErrAnchorTooLarge is returned when the anchor exceeds MaxAnchorSize
	ErrAnchorTooLarge = fmt.Errorf("anchor size exceeds maximum allowed size of %d bytes", MaxAnchorSize)

	// ErrUnsupportedVersion is returned when an unsupported protocol version is encountered
	ErrUnsupportedVersion = errors.New("unsupported token request version")

	// ErrInvalidVersion is returned when the protocol version is 0 (invalid)
	ErrInvalidVersion = errors.New("invalid token request: protocol version cannot be 0")

	// ErrVersionBelowMinimum is returned when the protocol version is below the configured minimum
	ErrVersionBelowMinimum = errors.New("token request protocol version is below minimum required version")
)

type (
	// TokenRequestAnchor models the anchor of a token request
	TokenRequestAnchor string
)

type ActionSignature struct {
	ActionID  uint32
	Signature []byte
}

func (r *ActionSignature) ToProtos() (*request.ActionSignature, error) {
	return &request.ActionSignature{
		ActionId: r.ActionID,
		Signature: &request.Signature{
			Raw: r.Signature,
		},
	}, nil
}

func (r *ActionSignature) FromProtos(tr *request.ActionSignature) error {
	r.ActionID = tr.ActionId
	if tr.Signature != nil {
		r.Signature = tr.Signature.Raw
	}

	return nil
}

type AuditorSignature struct {
	Identity  Identity
	Signature []byte
}

func (r *AuditorSignature) ToProtos() (*request.AuditorSignature, error) {
	return &request.AuditorSignature{
		Identity: &protosv1.Identity{
			Raw: r.Identity,
		},
		Signature: &request.Signature{
			Raw: r.Signature,
		},
	}, nil
}

func (r *AuditorSignature) FromProtos(tr *request.AuditorSignature) error {
	if tr.Identity != nil {
		r.Identity = tr.Identity.Raw
	}
	if tr.Signature != nil {
		r.Signature = tr.Signature.Raw
	}

	return nil
}

type RequestSignature struct {
	Action  *ActionSignature
	Auditor *AuditorSignature
}

func (r *RequestSignature) ToProtos() (*request.RequestSignature, error) {
	if r == nil {
		return nil, errors.New("nil request signature")
	}
	switch {
	case r.Action != nil && r.Auditor != nil:
		return nil, errors.New("request signature cannot contain both action and auditor signatures")
	case r.Action != nil:
		actionSignature, err := r.Action.ToProtos()
		if err != nil {
			return nil, fmt.Errorf("failed converting action signature: %w", err)
		}

		return &request.RequestSignature{
			Signature: &request.RequestSignature_ActionSignature{
				ActionSignature: actionSignature,
			},
		}, nil
	case r.Auditor != nil:
		auditorSignature, err := r.Auditor.ToProtos()
		if err != nil {
			return nil, fmt.Errorf("failed converting auditor signature: %w", err)
		}

		return &request.RequestSignature{
			Signature: &request.RequestSignature_AuditorSignature{
				AuditorSignature: auditorSignature,
			},
		}, nil
	default:
		return nil, errors.New("request signature must contain either an action or auditor signature")
	}
}

func (r *RequestSignature) FromProtos(tr *request.RequestSignature) error {
	if tr == nil {
		return errors.New("nil request signature")
	}
	if actionSignature := tr.GetActionSignature(); actionSignature != nil {
		r.Action = &ActionSignature{}

		return r.Action.FromProtos(actionSignature)
	}
	if auditorSignature := tr.GetAuditorSignature(); auditorSignature != nil {
		r.Auditor = &AuditorSignature{}

		return r.Auditor.FromProtos(auditorSignature)
	}

	return errors.New("request signature type not recognized")
}

// TypedAction represents a single token action with its type and raw bytes.
type TypedAction struct {
	Type request.ActionType // ACTION_TYPE_ISSUE or ACTION_TYPE_TRANSFER
	Raw  []byte             // Serialized action data
}

// TokenRequest represents a collection of token actions (issuance and transfer).
// Each action within the request is logically independent, though they are processed together.
// A TokenRequest also includes the signatures (witnesses) required to authorize its actions.
type TokenRequest struct {
	// Version specifies the protocol version for this token request.
	// Defaults to ProtocolV2 (domain-separated SHA-512 pre-hashed format) for new requests.
	// ProtocolV1 (raw DER ASN.1 format) remains supported for backwards compatibility.
	Version    uint32
	Actions    []*TypedAction // Unified slice of all actions
	Signatures []*RequestSignature
}

// GetIssues returns all issue actions from the unified Actions slice
func (r *TokenRequest) GetIssues() [][]byte {
	var issues [][]byte
	for _, action := range r.Actions {
		if action.Type == request.ActionType_ACTION_TYPE_ISSUE {
			issues = append(issues, action.Raw)
		}
	}

	return issues
}

// GetTransfers returns all transfer actions from the unified Actions slice
func (r *TokenRequest) GetTransfers() [][]byte {
	var transfers [][]byte
	for _, action := range r.Actions {
		if action.Type == request.ActionType_ACTION_TYPE_TRANSFER {
			transfers = append(transfers, action.Raw)
		}
	}

	return transfers
}

// NumIssues returns the count of issue actions
func (r *TokenRequest) NumIssues() int {
	count := 0
	for _, action := range r.Actions {
		if action.Type == request.ActionType_ACTION_TYPE_ISSUE {
			count++
		}
	}

	return count
}

// NumTransfers returns the count of transfer actions
func (r *TokenRequest) NumTransfers() int {
	count := 0
	for _, action := range r.Actions {
		if action.Type == request.ActionType_ACTION_TYPE_TRANSFER {
			count++
		}
	}

	return count
}

func (r *TokenRequest) Bytes() ([]byte, error) {
	tr, err := r.ToProtos()
	if err != nil {
		return nil, err
	}

	return proto.Marshal(tr)
}

func (r *TokenRequest) FromBytes(raw []byte) error {
	tr := &request.TokenRequest{}
	err := proto.Unmarshal(raw, tr)
	if err != nil {
		return fmt.Errorf("failed unmarshalling token request: %w", err)
	}

	return r.FromProtos(tr)
}

func (r *TokenRequest) ToProtos() (*request.TokenRequest, error) {
	// Convert TypedActions to protobuf Actions
	actions := make([]*request.Action, 0, len(r.Actions))
	for _, action := range r.Actions {
		if action == nil {
			return nil, errors.New("nil action found")
		}
		actions = append(actions, &request.Action{
			Action: &request.Action_TypedAction{
				TypedAction: &request.TypedAction{
					Type: action.Type,
					Raw:  action.Raw,
				},
			},
		})
	}

	signatures, err := util.ToProtosSlice[request.RequestSignature, *RequestSignature](r.Signatures)
	if err != nil {
		return nil, fmt.Errorf("failed converting request signatures: %w", err)
	}

	// Use stored version, defaulting to V2 (pre-hashed format) for new requests
	version, err := effectiveProtocolVersion(r.Version)
	if err != nil {
		return nil, err
	}

	return &request.TokenRequest{
		Version:    version,
		Actions:    actions,
		Signatures: signatures,
	}, nil
}

// effectiveProtocolVersion resolves a TokenRequest.Version, mapping 0 to ProtocolV2
// and rejecting any version other than ProtocolV1 or ProtocolV2.
func effectiveProtocolVersion(version uint32) (uint32, error) {
	switch version {
	case 0, uint32(ProtocolV2):
		return uint32(ProtocolV2), nil
	case uint32(ProtocolV1):
		return uint32(ProtocolV1), nil
	default:
		return 0, fmt.Errorf("expected [%d] or [%d], got [%d]: %w", ProtocolV1, ProtocolV2, version, ErrUnsupportedVersion)
	}
}

// FromProtos requires a non-nil tr; FromBytes only ever passes a freshly unmarshalled message.
func (r *TokenRequest) FromProtos(tr *request.TokenRequest) error {
	// Validate version - ProtocolV1 and ProtocolV2 are supported
	if tr.Version != uint32(ProtocolV1) && tr.Version != uint32(ProtocolV2) {
		return fmt.Errorf("expected [%d] or [%d], got [%d]: %w", ProtocolV1, ProtocolV2, tr.Version, ErrUnsupportedVersion)
	}

	// Store the version from the protobuf
	r.Version = tr.Version

	// Convert protobuf Actions to TypedActions
	r.Actions = make([]*TypedAction, 0, len(tr.Actions))
	for _, action := range tr.Actions {
		typedAction, err := typedActionFromProto(action)
		if err != nil {
			return err
		}
		r.Actions = append(r.Actions, typedAction)
	}

	for _, signature := range tr.Signatures {
		requestSignature, err := requestSignatureFromProto(signature)
		if err != nil {
			return err
		}
		r.Signatures = append(r.Signatures, requestSignature)
	}

	// Validate the structural integrity of the token request
	if err := r.Validate(); err != nil {
		return fmt.Errorf("token request validation failed: %w", err)
	}

	return nil
}

// typedActionFromProto converts a protobuf Action into a TypedAction, rejecting nil actions,
// non-typed actions, and unspecified or unknown action types.
func typedActionFromProto(action *request.Action) (*TypedAction, error) {
	if action == nil {
		return nil, errors.New("nil action found")
	}

	// Handle the Action oneof - currently only TypedAction is supported
	typedAction := action.GetTypedAction()
	if typedAction == nil {
		// HashedAction is not yet supported in this implementation
		return nil, errors.New("only TypedAction is currently supported")
	}

	// Validate that action type is explicitly set (not UNSPECIFIED)
	if typedAction.Type == request.ActionType_ACTION_TYPE_UNSPECIFIED {
		return nil, errors.New("action type must be explicitly specified (ACTION_TYPE_UNSPECIFIED is not allowed)")
	}

	// Validate action type is known
	switch typedAction.Type {
	case request.ActionType_ACTION_TYPE_ISSUE, request.ActionType_ACTION_TYPE_TRANSFER:
		// Valid types
	default:
		return nil, fmt.Errorf("unknown action type [%s]", typedAction.Type)
	}

	return &TypedAction{
		Type: typedAction.Type,
		Raw:  typedAction.Raw,
	}, nil
}

// requestSignatureFromProto converts a protobuf RequestSignature, rejecting nil signatures
// and action/auditor signatures with empty bytes.
func requestSignatureFromProto(signature *request.RequestSignature) (*RequestSignature, error) {
	if signature == nil {
		return nil, errors.New("nil signature found")
	}
	requestSignature := &RequestSignature{}
	if err := requestSignature.FromProtos(signature); err != nil {
		return nil, fmt.Errorf("failed converting request signature: %w", err)
	}
	switch {
	case requestSignature.Action != nil && len(requestSignature.Action.Signature) == 0:
		return nil, errors.New("nil action signature found")
	case requestSignature.Auditor != nil && len(requestSignature.Auditor.Signature) == 0:
		return nil, errors.New("nil auditor signature found")
	}

	return requestSignature, nil
}

// Validate checks the structural validity of the TokenRequest.
// It ensures that all required fields are present and non-empty.
// This method should be called after unmarshalling to verify the request is well-formed.
//
// Special case: Empty requests (nil Actions or empty Actions slice) are allowed
// to support test scenarios where requests are created but not yet populated.
// This is necessary because ToProtos() sets Version=ProtocolV2 even for empty requests.
//
// Returns an error if:
//   - Any action in Actions is nil
//   - Any action has empty Raw bytes
//   - Any signature in Signatures is nil
//   - Any signature has empty signature bytes
func (r *TokenRequest) Validate() error {
	// If we have actions, validate them

	for i, action := range r.Actions {
		if action == nil {
			return fmt.Errorf("action at index %d is nil", i)
		}
		if len(action.Raw) == 0 {
			return fmt.Errorf("action at index %d has empty Raw bytes", i)
		}
	}

	// Validate signatures (if present)
	for i, sig := range r.Signatures {
		if err := validateRequestSignature(i, sig); err != nil {
			return err
		}
	}

	return nil
}

// validateRequestSignature checks that the signature at index i is non-nil and carries
// either a non-empty action signature or a non-empty auditor signature.
func validateRequestSignature(i int, sig *RequestSignature) error {
	if sig == nil {
		return fmt.Errorf("signature at index %d is nil", i)
	}

	// Check that signature has either Action or Auditor signature with non-empty bytes
	switch {
	case sig.Action != nil:
		if len(sig.Action.Signature) == 0 {
			return fmt.Errorf("action signature at index %d has empty signature bytes", i)
		}
	case sig.Auditor != nil:
		if len(sig.Auditor.Signature) == 0 {
			return fmt.Errorf("auditor signature at index %d has empty signature bytes", i)
		}
	default:
		return fmt.Errorf("signature at index %d has neither action nor auditor signature", i)
	}

	return nil
}

// MarshalToMessageToSign creates a canonical byte representation of the TokenRequest
// for signature generation according to the request's protocol version:
//   - ProtocolV1: structured DER ASN.1 SignatureMessageV1 bytes
//   - ProtocolV2 (default when Version == 0): domain-separated SHA-512 digest
//     ("panurus/token-request/v2:" || SHA-512("panurus/token-request/v2:" || SignatureMessageV1))
//
// Parameters:
//   - anchor: A unique identifier (e.g., transaction ID) that binds this signature
//     to a specific context. Must be non-empty and within size limits.
//
// Security considerations:
//   - The anchor MUST be unique per transaction to prevent signature reuse
//   - Signatures are not included in the marshaled data to avoid circular dependencies
//   - ProtocolV2 pre-hashes the canonical request once per transaction so every signature
//     scheme (including pure FIPS 204 ML-DSA) signs and verifies a fixed 89-byte payload
//
// Returns the message bytes to be signed, or an error if marshaling fails.
func (r *TokenRequest) MarshalToMessageToSign(anchor []byte) ([]byte, error) {
	version, err := effectiveProtocolVersion(r.Version)
	if err != nil {
		return nil, err
	}
	switch version {
	case uint32(ProtocolV1):
		return r.marshalToMessageToSignV1(anchor)
	case uint32(ProtocolV2):
		return r.marshalToMessageToSignV2(anchor)
	default:
		return nil, fmt.Errorf("expected [%d] or [%d], got [%d]: %w", ProtocolV1, ProtocolV2, version, ErrUnsupportedVersion)
	}
}

// marshalToMessageToSignV2 implements the V2 protocol signature message construction by
// streaming the canonical V1 DER ASN.1 representation directly into a domain-separated
// SHA-512 hash without allocating intermediate request or message buffers.
func (r *TokenRequest) marshalToMessageToSignV2(anchor []byte) ([]byte, error) {
	if len(anchor) == 0 {
		return nil, ErrAnchorEmpty
	}
	if len(anchor) > MaxAnchorSize {
		return nil, ErrAnchorTooLarge
	}

	actions := make([]*asn1fast.Action, len(r.Actions))
	for i, a := range r.Actions {
		actions[i] = (*asn1fast.Action)(a)
	}

	h := sha512.New()
	_, _ = h.Write([]byte(protocolV2SigningPrefix))
	if err := asn1fast.WriteSignatureMessageV1(h, actions, anchor); err != nil {
		return nil, fmt.Errorf("audit of tx [%x] failed: error hashing token request for signature: %w", anchor, err)
	}

	out := make([]byte, len(protocolV2SigningPrefix), len(protocolV2SigningPrefix)+sha512.Size)
	copy(out, protocolV2SigningPrefix)

	return h.Sum(out), nil
}

// marshalToMessageToSignV1 implements the V1 protocol signature message construction
// using a secure structured ASN.1 format that prevents hash collision vulnerabilities.
//
// Security features:
//   - Structured ASN.1 format with explicit Request and Anchor fields
//   - Clear boundary separation prevents collision attacks
//   - Input validation ensures anchor meets security requirements
//   - Hex-encoded error messages prevent sensitive data exposure
//
// This implementation uses an optimized fast marshaller that avoids reflection overhead
// while maintaining full ASN.1 compatibility.
func (r *TokenRequest) marshalToMessageToSignV1(anchor []byte) ([]byte, error) {
	// Input validation with typed errors
	if len(anchor) == 0 {
		return nil, ErrAnchorEmpty
	}
	if len(anchor) > MaxAnchorSize {
		return nil, ErrAnchorTooLarge
	}

	// Marshal the request data using fast marshaller with typed actions in order
	// TypedAction and asn1fast.Action share their underlying type, so each pointer
	// converts for free; only the slice is rebuilt.
	actions := make([]*asn1fast.Action, len(r.Actions))
	for i, a := range r.Actions {
		actions[i] = (*asn1fast.Action)(a)
	}
	requestBytes, err := asn1fast.MarshalTokenRequestForSigning(actions)
	if err != nil {
		return nil, fmt.Errorf("audit of tx [%x] failed: error marshal token request for signature: %w", anchor, err)
	}

	// Marshal the complete structured message using fast marshaller
	msgBytes, err := asn1fast.MarshalSignatureMessageV1(requestBytes, anchor)
	if err != nil {
		return nil, fmt.Errorf("audit of tx [%x] failed: error marshal signature message: %w", anchor, err)
	}

	return msgBytes, nil
}

type AuditableIdentity struct {
	Identity  Identity
	AuditInfo []byte
}

func (a *AuditableIdentity) ToProtos() (*request.AuditableIdentity, error) {
	return &request.AuditableIdentity{
		Identity: &protosv1.Identity{
			Raw: a.Identity,
		},
		AuditInfo: a.AuditInfo,
	}, nil
}

// FromProtos populates this AuditableIdentity from its protobuf representation.
// A nil protobuf, which is what an absent optional field unmarshals to, decodes to the
// zero value: requiring an identity is Match's job, not the decoder's. Every field is
// written on every path, so decoding into a reused destination leaves nothing behind.
func (a *AuditableIdentity) FromProtos(auditableIdentity *request.AuditableIdentity) error {
	if auditableIdentity == nil {
		a.Identity = nil
		a.AuditInfo = nil

		return nil
	}
	a.Identity = ToIdentity(auditableIdentity.Identity)
	a.AuditInfo = auditableIdentity.AuditInfo

	return nil
}

type IssueInputMetadata struct {
	TokenID *token.ID
}

func (i *IssueInputMetadata) ToProtos() (*request.IssueInputMetadata, error) {
	tokenID, err := utils.ToTokenID(i.TokenID)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal token ID [%s]: %w", i.TokenID, err)
	}

	return &request.IssueInputMetadata{
		TokenId: tokenID,
	}, nil
}

// FromProtos requires a non-nil issueInputMetadata; util.FromProtosSlice skips nil elements.
func (i *IssueInputMetadata) FromProtos(issueInputMetadata *request.IssueInputMetadata) error {
	i.TokenID = ToTokenID(issueInputMetadata.TokenId)

	return nil
}

// IssueOutputMetadata is the metadata of an output in an issue action
type IssueOutputMetadata struct {
	OutputMetadata []byte
	// OutputAuditInfo, for each output owner we have audit info
	OutputAuditInfo []byte
	// Receivers, for each output we have a receiver
	Receivers []*AuditableIdentity
}

func (i *IssueOutputMetadata) ToProtos() (*request.OutputMetadata, error) {
	receivers, err := util.ToProtosSlice[request.AuditableIdentity, *AuditableIdentity](i.Receivers)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling receivers: %w", err)
	}

	return &request.OutputMetadata{
		Metadata:  i.OutputMetadata,
		AuditInfo: i.OutputAuditInfo,
		Receivers: receivers,
	}, nil
}

func (i *IssueOutputMetadata) FromProtos(outputsMetadata *request.OutputMetadata) error {
	if outputsMetadata == nil {
		return nil
	}
	i.OutputMetadata = outputsMetadata.Metadata
	i.OutputAuditInfo = outputsMetadata.AuditInfo
	i.Receivers = util.GenericSliceOfPointers[AuditableIdentity](len(outputsMetadata.Receivers))
	if err := util.FromProtosSlice(outputsMetadata.Receivers, i.Receivers); err != nil {
		return fmt.Errorf("failed unmarshalling receivers metadata: %w", err)
	}

	return nil
}

func (i *IssueOutputMetadata) RecipientAt(index int) *AuditableIdentity {
	if index < 0 || index >= len(i.Receivers) {
		return nil
	}

	return i.Receivers[index]
}

// IssueMetadata contains the metadata of an issue action.
// In more details, there is an issuer and a list of outputs.
// For each output, there is a token info and a list of receivers with their audit info to recover their enrollment ID.
type IssueMetadata struct {
	// Issuer is the identity of the issuer
	Issuer  AuditableIdentity
	Inputs  []*IssueInputMetadata
	Outputs []*IssueOutputMetadata
	// ExtraSigners is the list of extra identities that are not part of the issue action per se
	// but needs to sign the request
	ExtraSigners []AuditableIdentity
}

func (i *IssueMetadata) ToProtos() (*request.IssueMetadata, error) {
	issuer, err := i.Issuer.ToProtos()
	if err != nil {
		return nil, fmt.Errorf("failed marshalling issuer [%v]: %w", i.Issuer, err)
	}
	inputs, err := util.ToProtosSlice(i.Inputs)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling inputs: %w", err)
	}
	outputs, err := util.ToProtosSlice(i.Outputs)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling outputs: %w", err)
	}
	extraSigners, err := ToProtoAuditableIdentitySliceFromAuditable(i.ExtraSigners)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling extra signers: %w", err)
	}

	return &request.IssueMetadata{
		Issuer:       issuer,
		Inputs:       inputs,
		Outputs:      outputs,
		ExtraSigners: extraSigners,
	}, nil
}

// FromProtos requires a non-nil issueMetadata; callers reach it via GetIssueMetadata().
func (i *IssueMetadata) FromProtos(issueMetadata *request.IssueMetadata) error {
	if err := i.Issuer.FromProtos(issueMetadata.Issuer); err != nil {
		return fmt.Errorf("failed unmarshalling issuer [%v]: %w", issueMetadata.Issuer, err)
	}
	i.Inputs = util.GenericSliceOfPointers[IssueInputMetadata](len(issueMetadata.Inputs))
	err := util.FromProtosSlice[request.IssueInputMetadata, *IssueInputMetadata](issueMetadata.Inputs, i.Inputs)
	if err != nil {
		return fmt.Errorf("failed unmarshalling input metadata: %w", err)
	}
	i.Outputs = util.GenericSliceOfPointers[IssueOutputMetadata](len(issueMetadata.Outputs))
	err = util.FromProtosSlice(issueMetadata.Outputs, i.Outputs)
	if err != nil {
		return fmt.Errorf("failed unmarshalling output metadata: %w", err)
	}
	i.ExtraSigners, err = FromProtoAuditableIdentitySliceToAuditable(issueMetadata.ExtraSigners)
	if err != nil {
		return fmt.Errorf("failed unmarshalling extra signers: %w", err)
	}

	return nil
}

func (i *IssueMetadata) Receivers() []Identity {
	res := make([]Identity, 0, len(i.Outputs))
	for _, output := range i.Outputs {
		if output == nil {
			continue
		}
		for _, receiver := range output.Receivers {
			if receiver == nil {
				res = append(res, nil)
			} else {
				res = append(res, receiver.Identity)
			}
		}
	}

	return res
}

// Match verifies that the given action matches this metadata.
// It performs a deep check of inputs, outputs, extra signers, and the issuer identity.
func (i *IssueMetadata) Match(action IssueAction) error {
	// Validate the action's structure.
	if err := action.Validate(); err != nil {
		return fmt.Errorf("failed validating issue action: %w", err)
	}

	// Check that the number of inputs matches.
	if len(i.Inputs) != action.NumInputs() {
		return fmt.Errorf("expected [%d] inputs but got [%d]", len(i.Inputs), action.NumInputs())
	}

	// Check that the number of outputs matches.
	if len(i.Outputs) != action.NumOutputs() {
		return fmt.Errorf("expected [%d] outputs but got [%d]", len(i.Outputs), action.NumOutputs())
	}

	// Check that the token IDs in the metadata, which no signature covers, match the action's inputs.
	metaIDs := make([]*token.ID, len(i.Inputs))
	for j, in := range i.Inputs {
		if in != nil {
			metaIDs[j] = in.TokenID
		}
	}
	if err := matchInputTokenIDs(action.GetInputs(), metaIDs); err != nil {
		return err
	}

	// Check that the extra signers match (exact multiset equality, independent of order).
	// The action returns []Identity, and metadata has []AuditableIdentity.
	extraSigners := action.ExtraSigners()
	if len(i.ExtraSigners) != len(extraSigners) {
		return fmt.Errorf("expected [%d] extra signers but got [%d]", len(extraSigners), len(i.ExtraSigners))
	}
	used := make([]bool, len(i.ExtraSigners))
	for _, signer := range extraSigners {
		found := false
		for idx, a := range i.ExtraSigners {
			if !used[idx] && signer.Equal(a.Identity) {
				used[idx] = true
				found = true

				break
			}
		}
		if !found {
			return fmt.Errorf("extra signer [%s] from action not found in metadata", signer)
		}
	}

	// Check that the issuer identity matches.
	// The metadata has Issuer.Identity (extracted from AuditableIdentity)
	if !i.Issuer.Identity.Equal(action.GetIssuer()) {
		return fmt.Errorf("expected issuer [%s] but got [%s]", i.Issuer.Identity, action.GetIssuer())
	}

	return nil
}

// IsOutputAbsent returns true if the j-th output's metadata is absent (e.g., filtered out).
func (i *IssueMetadata) IsOutputAbsent(j int) bool {
	if j < 0 || j >= len(i.Outputs) {
		return true
	}

	return i.Outputs[j] == nil
}

type TransferInputMetadata struct {
	TokenID *token.ID
	Senders []*AuditableIdentity
}

func (t *TransferInputMetadata) ToProtos() (*request.TransferInputMetadata, error) {
	senders, err := util.ToProtosSlice(t.Senders)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling senders: %w", err)
	}
	tokenID, err := utils.ToTokenID(t.TokenID)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling tokenID: %w", err)
	}

	return &request.TransferInputMetadata{
		TokenId: tokenID,
		Senders: senders,
	}, nil
}

func (t *TransferInputMetadata) FromProtos(transferInputMetadata *request.TransferInputMetadata) error {
	if transferInputMetadata == nil {
		return nil
	}
	t.TokenID = ToTokenID(transferInputMetadata.TokenId)
	t.Senders = util.GenericSliceOfPointers[AuditableIdentity](len(transferInputMetadata.Senders))
	if err := util.FromProtosSlice(transferInputMetadata.Senders, t.Senders); err != nil {
		return fmt.Errorf("failed unmarshalling token metadata: %w", err)
	}

	return nil
}

// TransferOutputMetadata is the metadata of an output in a transfer action
type TransferOutputMetadata struct {
	OutputMetadata []byte
	// OutputAuditInfo, for each output owner we have audit info
	OutputAuditInfo []byte
	// Receivers is the list of receivers
	Receivers []*AuditableIdentity
}

func (t *TransferOutputMetadata) ToProtos() (*request.OutputMetadata, error) {
	receivers, err := util.ToProtosSlice(t.Receivers)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling receivers: %w", err)
	}

	return &request.OutputMetadata{
		Metadata:  t.OutputMetadata,
		AuditInfo: t.OutputAuditInfo,
		Receivers: receivers,
	}, nil
}

func (t *TransferOutputMetadata) FromProtos(transferOutputMetadata *request.OutputMetadata) error {
	if transferOutputMetadata == nil {
		return nil
	}
	t.OutputMetadata = transferOutputMetadata.Metadata
	t.OutputAuditInfo = transferOutputMetadata.AuditInfo
	t.Receivers = util.GenericSliceOfPointers[AuditableIdentity](len(transferOutputMetadata.Receivers))
	if err := util.FromProtosSlice(transferOutputMetadata.Receivers, t.Receivers); err != nil {
		return fmt.Errorf("failed unmarshalling receivers metadata: %w", err)
	}

	return nil
}

func (t *TransferOutputMetadata) RecipientAt(index int) *AuditableIdentity {
	if index < 0 || index >= len(t.Receivers) {
		return nil
	}

	return t.Receivers[index]
}

// TransferMetadata contains the metadata of a transfer action
// For each TokenID there is a sender with its audit info to recover its enrollment ID,
// For each Output there is:
// - A OutputMetadata entry to de-obfuscate the output;
// - A Receiver identity;
// - A ReceiverAuditInfo entry to recover the enrollment ID of the receiver
// - A Flag to indicate if the receiver is a sender in this very same action
type TransferMetadata struct {
	Inputs  []*TransferInputMetadata
	Outputs []*TransferOutputMetadata
	// ExtraSigners is the list of extra identities that are not part of the transfer action per se
	// but needs to sign the request
	ExtraSigners []AuditableIdentity
	// OwnerSigners, if not empty, replaces the input senders as the owner identities
	// that must sign this transfer
	OwnerSigners []AuditableIdentity
	// Issuer contains the identity of the issuer to sign the transfer action
	Issuer AuditableIdentity
}

// TokenIDAt returns the TokenID at the given index.
// It returns nil if the index is out of bounds.
func (t *TransferMetadata) TokenIDAt(index int) *token.ID {
	if index < 0 || index >= len(t.Inputs) || t.Inputs[index] == nil {
		return nil
	}

	return t.Inputs[index].TokenID
}

func (t *TransferMetadata) ToProtos() (*request.TransferMetadata, error) {
	inputs, err := util.ToProtosSlice[request.TransferInputMetadata, *TransferInputMetadata](t.Inputs)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling inputs: %w", err)
	}
	outputs, err := util.ToProtosSlice(t.Outputs)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling outputs: %w", err)
	}
	extraSigners, err := ToProtoAuditableIdentitySliceFromAuditable(t.ExtraSigners)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling extra signers: %w", err)
	}
	ownerSigners, err := ToProtoAuditableIdentitySliceFromAuditable(t.OwnerSigners)
	if err != nil {
		return nil, fmt.Errorf("failed marshalling owner signers: %w", err)
	}

	var issuer *request.AuditableIdentity
	if t.Issuer.Identity != nil {
		issuer, err = t.Issuer.ToProtos()
		if err != nil {
			return nil, fmt.Errorf("failed marshalling issuer: %w", err)
		}
	}

	return &request.TransferMetadata{
		Inputs:       inputs,
		Outputs:      outputs,
		ExtraSigners: extraSigners,
		OwnerSigners: ownerSigners,
		Issuer:       issuer,
	}, nil
}

// FromProtos requires a non-nil transferMetadata; callers reach it via GetTransferMetadata().
func (t *TransferMetadata) FromProtos(transferMetadata *request.TransferMetadata) error {
	t.Inputs = util.GenericSliceOfPointers[TransferInputMetadata](len(transferMetadata.Inputs))
	if err := util.FromProtosSlice(transferMetadata.Inputs, t.Inputs); err != nil {
		return fmt.Errorf("failed unmarshalling inputs: %w", err)
	}
	t.Outputs = util.GenericSliceOfPointers[TransferOutputMetadata](len(transferMetadata.Outputs))
	if err := util.FromProtosSlice(transferMetadata.Outputs, t.Outputs); err != nil {
		return fmt.Errorf("failed unmarshalling outputs: %w", err)
	}
	var err error
	t.ExtraSigners, err = FromProtoAuditableIdentitySliceToAuditable(transferMetadata.ExtraSigners)
	if err != nil {
		return fmt.Errorf("failed unmarshalling extra signers: %w", err)
	}
	// keep OwnerSigners nil when absent, so that the optimization stays opt-in
	t.OwnerSigners = nil
	if len(transferMetadata.OwnerSigners) != 0 {
		t.OwnerSigners, err = FromProtoAuditableIdentitySliceToAuditable(transferMetadata.OwnerSigners)
		if err != nil {
			return fmt.Errorf("failed unmarshalling owner signers: %w", err)
		}
	}

	if err := t.Issuer.FromProtos(transferMetadata.Issuer); err != nil {
		return fmt.Errorf("failed unmarshalling issuer: %w", err)
	}

	return nil
}

func (t *TransferMetadata) Receivers() []Identity {
	res := make([]Identity, 0, len(t.Outputs))
	for _, output := range t.Outputs {
		if output == nil {
			continue
		}
		for _, receiver := range output.Receivers {
			if receiver == nil {
				res = append(res, nil)
			} else {
				res = append(res, receiver.Identity)
			}
		}
	}

	return res
}

func (t *TransferMetadata) Senders() []Identity {
	res := make([]Identity, 0, len(t.Inputs))
	for _, input := range t.Inputs {
		if input == nil {
			continue
		}
		for _, sender := range input.Senders {
			if sender == nil {
				res = append(res, nil)
			} else {
				res = append(res, sender.Identity)
			}
		}
	}

	return res
}

func (t *TransferMetadata) TokenIDs() []*token.ID {
	res := make([]*token.ID, 0, len(t.Inputs))
	for _, input := range t.Inputs {
		if input == nil {
			continue
		}
		res = append(res, input.TokenID)
	}

	return res
}

// matchInputTokenIDs checks that each token ID in the metadata equals the ID of the action's input
// at the same position. The metadata is not signed, so its IDs must not be trusted on their own.
// Filtered copies of the metadata carry no input IDs at all (all nil); mixing nil and non-nil
// metadata IDs for action inputs that expose IDs is rejected so a peer cannot hide a single input.
// A nil action ID (graph-hiding actions) leaves nothing to compare against.
func matchInputTokenIDs(actionIDs, metaIDs []*token.ID) error {
	hasPresent, hasMissing := false, false
	missingIdx := -1
	for j, metaID := range metaIDs {
		if j >= len(actionIDs) || actionIDs[j] == nil {
			continue
		}
		if metaID == nil {
			hasMissing = true
			if missingIdx < 0 {
				missingIdx = j
			}

			continue
		}
		hasPresent = true
		if !metaID.Equal(*actionIDs[j]) {
			return fmt.Errorf("token ID mismatch at input [%d]: metadata has [%s] but action has [%s]", j, metaID, actionIDs[j])
		}
	}
	if hasPresent && hasMissing {
		return fmt.Errorf("missing token ID at input [%d]: metadata cannot omit IDs for only a subset of inputs", missingIdx)
	}

	return nil
}

// Match verifies that the given action matches this metadata.
// It performs a deep check of inputs, outputs, extra signers, the issuer identity (if present), and
// that owner signers are listed exactly when the action is same-owner signed.
func (t *TransferMetadata) Match(action TransferAction) error {
	// Validate the action's structure.
	if err := action.Validate(); err != nil {
		return fmt.Errorf("failed validating transfer action: %w", err)
	}

	// Check that the number of inputs matches.
	if len(t.Inputs) != action.NumInputs() {
		return fmt.Errorf("expected [%d] inputs but got [%d]", len(t.Inputs), action.NumInputs())
	}

	// Check that the number of outputs matches.
	if len(t.Outputs) != action.NumOutputs() {
		return fmt.Errorf("expected [%d] outputs but got [%d]", len(t.Outputs), action.NumOutputs())
	}

	// Check that the token IDs in the metadata, which no signature covers, match the action's inputs.
	metaIDs := make([]*token.ID, len(t.Inputs))
	hasSenders, hasMissingSenders := false, false
	missingSenderIdx := -1
	for j, in := range t.Inputs {
		if in != nil {
			metaIDs[j] = in.TokenID
		}
		if t.IsInputAbsent(j) {
			hasMissingSenders = true
			if missingSenderIdx < 0 {
				missingSenderIdx = j
			}
		} else {
			hasSenders = true
		}
	}
	if err := matchInputTokenIDs(action.GetInputs(), metaIDs); err != nil {
		return err
	}
	// Filtered copies either carry senders for all inputs or for none. Mixing present and absent
	// input senders lets a peer hide an additional input from Request.Inputs().
	if hasSenders && hasMissingSenders {
		return fmt.Errorf("missing input senders at input [%d]: metadata cannot omit senders for only a subset of inputs", missingSenderIdx)
	}

	// Check that the extra signers match.
	// The action returns []Identity, and metadata has []AuditableIdentity
	extraSigners := action.ExtraSigners()
	if len(t.ExtraSigners) != len(extraSigners) {
		return fmt.Errorf("expected [%d] extra signers but got [%d]", len(t.ExtraSigners), len(extraSigners))
	}
	for i, signer := range extraSigners {
		if !signer.Equal(t.ExtraSigners[i].Identity) {
			return fmt.Errorf("expected extra signer [%s] but got [%s]", t.ExtraSigners[i].Identity, signer)
		}
	}

	// Check that the issuer identity matches, if present in the metadata.
	// The metadata has Issuer as AuditableIdentity
	if !t.Issuer.Identity.Equal(action.GetIssuer()) {
		return fmt.Errorf("expected issuer [%s] but got [%s]", t.Issuer.Identity, action.GetIssuer().Bytes())
	}

	// Check that the metadata lists owner signers exactly when the action is same-owner signed.
	sameOwner := false
	if a, ok := action.(sameOwnerSignedAction); ok {
		sameOwner = a.IsSameOwnerSigned()
	}
	if sameOwner != (len(t.OwnerSigners) != 0) {
		return fmt.Errorf("expected same-owner signature [%v] but metadata lists [%d] owner signers", sameOwner, len(t.OwnerSigners))
	}
	for i, s := range t.OwnerSigners {
		if s.Identity.IsNone() {
			return fmt.Errorf("owner signer [%d] is empty", i)
		}
	}

	if p, ok := action.(TransferInputOwnersProvider); ok {
		if err := t.matchInputSenders(p.GetInputOwners()); err != nil {
			return err
		}
	}

	return nil
}

// matchInputSenders verifies that each present input metadata entry carries a single non-nil
// sender whose identity matches the corresponding signed input owner from the action.
func (t *TransferMetadata) matchInputSenders(owners []Identity) error {
	if len(t.Inputs) != len(owners) {
		return fmt.Errorf("expected [%d] input owners but got [%d]", len(t.Inputs), len(owners))
	}
	for j, owner := range owners {
		if t.IsInputAbsent(j) {
			continue
		}
		md := t.Inputs[j]
		if len(md.Senders) != 1 {
			return fmt.Errorf("input metadata at index [%d] must have exactly one sender, found [%d]", j, len(md.Senders))
		}
		if md.Senders[0] == nil {
			return fmt.Errorf("sender at index [%d] is nil", j)
		}
		if len(owner) == 0 {
			return fmt.Errorf("input at index [%d] has empty owner", j)
		}
		if !md.Senders[0].Identity.Equal(owner) {
			return fmt.Errorf("sender identity at index [%d] does not match token owner", j)
		}
	}

	return nil
}

// IsOutputAbsent returns true if the j-th output's metadata is absent (e.g., filtered out).
func (t *TransferMetadata) IsOutputAbsent(j int) bool {
	if j < 0 || j >= len(t.Outputs) {
		return true
	}

	return t.Outputs[j] == nil
}

// IsInputAbsent returns true if the j-th input's metadata is absent (e.g., filtered out).
func (t *TransferMetadata) IsInputAbsent(j int) bool {
	if j < 0 || j >= len(t.Inputs) {
		return true
	}

	return t.Inputs[j] == nil || len(t.Inputs[j].Senders) == 0
}

// ActionMetadataEntry represents metadata for a single action with its ID and type-discriminated metadata
type ActionMetadataEntry struct {
	ActionID         uint32            // Position in Actions slice
	IssueMetadata    *IssueMetadata    // Non-nil if this is an issue action
	TransferMetadata *TransferMetadata // Non-nil if this is a transfer action
}

// TokenRequestMetadata contains the supplementary information needed to process and interpret a TokenRequest.
// It includes metadata for each issuance and transfer action, enabling de-obfuscation and identity recovery.
type TokenRequestMetadata struct {
	// Actions contains metadata for all actions in the corresponding TokenRequest.
	Actions []*ActionMetadataEntry
	// Application allows for attaching arbitrary application-level metadata to the token request.
	Application map[string][]byte
}

// GetIssueMetadata returns issue metadata at the given index (among issues only)
func (m *TokenRequestMetadata) GetIssueMetadata(index int) (*IssueMetadata, error) {
	issueCount := 0
	for _, action := range m.Actions {
		if action != nil && action.IssueMetadata != nil {
			if issueCount == index {
				return action.IssueMetadata, nil
			}
			issueCount++
		}
	}

	return nil, fmt.Errorf("issue metadata at index [%d] out of range [0:%d]", index, issueCount)
}

// GetTransferMetadata returns transfer metadata at the given index (among transfers only)
func (m *TokenRequestMetadata) GetTransferMetadata(index int) (*TransferMetadata, error) {
	transferCount := 0
	for _, action := range m.Actions {
		if action != nil && action.TransferMetadata != nil {
			if transferCount == index {
				return action.TransferMetadata, nil
			}
			transferCount++
		}
	}

	return nil, fmt.Errorf("transfer metadata at index [%d] out of range [0:%d]", index, transferCount)
}

// NumIssues returns the count of issue metadata entries
func (m *TokenRequestMetadata) NumIssues() int {
	count := 0
	for _, action := range m.Actions {
		if action != nil && action.IssueMetadata != nil {
			count++
		}
	}

	return count
}

// NumTransfers returns the count of transfer metadata entries
func (m *TokenRequestMetadata) NumTransfers() int {
	count := 0
	for _, action := range m.Actions {
		if action != nil && action.TransferMetadata != nil {
			count++
		}
	}

	return count
}

func (m *TokenRequestMetadata) Bytes() ([]byte, error) {
	trm, err := m.ToProtos()
	if err != nil {
		return nil, err
	}

	return proto.Marshal(trm)
}

func (m *TokenRequestMetadata) FromBytes(raw []byte) error {
	trm := &request.TokenRequestMetadata{}
	err := proto.Unmarshal(raw, trm)
	if err != nil {
		return fmt.Errorf("failed to unmarshal token request metadata: %w", err)
	}

	return m.FromProtos(trm)
}

func (m *TokenRequestMetadata) ToProtos() (*request.TokenRequestMetadata, error) {
	trm := &request.TokenRequestMetadata{
		Version:             ProtocolV1,
		Metadata:            nil,
		ApplicationMetadata: m.Application,
	}
	trm.Metadata = make([]*request.ActionMetadata, 0, len(m.Actions))

	for _, action := range m.Actions {
		if action == nil {
			return nil, errors.New("nil action metadata found")
		}

		if action.IssueMetadata != nil {
			metaProto, err := action.IssueMetadata.ToProtos()
			if err != nil {
				return nil, fmt.Errorf("failed marshalling issue metadata: %w", err)
			}
			trm.Metadata = append(trm.Metadata, &request.ActionMetadata{
				ActionId: action.ActionID,
				Metadata: &request.ActionMetadata_IssueMetadata{
					IssueMetadata: metaProto,
				},
			})
		} else if action.TransferMetadata != nil {
			metaProto, err := action.TransferMetadata.ToProtos()
			if err != nil {
				return nil, fmt.Errorf("failed marshalling transfer metadata: %w", err)
			}
			trm.Metadata = append(trm.Metadata, &request.ActionMetadata{
				ActionId: action.ActionID,
				Metadata: &request.ActionMetadata_TransferMetadata{
					TransferMetadata: metaProto,
				},
			})
		} else {
			return nil, errors.New("action metadata must have either IssueMetadata or TransferMetadata, but it is nil")
		}
	}

	return trm, nil
}

// FromProtos requires a non-nil trm; FromBytes only ever passes a freshly unmarshalled message.
func (m *TokenRequestMetadata) FromProtos(trm *request.TokenRequestMetadata) error {
	// assert version
	if trm.Version != ProtocolV1 {
		return fmt.Errorf("invalid token request metadata version, expected [%d], got [%d]", ProtocolV1, trm.Version)
	}

	m.Application = trm.ApplicationMetadata
	m.Actions = make([]*ActionMetadataEntry, 0, len(trm.Metadata))

	for _, meta := range trm.Metadata {
		entry := &ActionMetadataEntry{
			ActionID: meta.ActionId,
		}

		im := meta.GetIssueMetadata()
		if im != nil {
			issueMetadata := &IssueMetadata{}
			if err := issueMetadata.FromProtos(im); err != nil {
				return fmt.Errorf("failed unmarshalling issue metadata: %w", err)
			}
			entry.IssueMetadata = issueMetadata
			m.Actions = append(m.Actions, entry)

			continue
		}

		tm := meta.GetTransferMetadata()
		if tm != nil {
			transferMetadata := &TransferMetadata{}
			if err := transferMetadata.FromProtos(tm); err != nil {
				return fmt.Errorf("failed unmarshalling transfer metadata: %w", err)
			}
			entry.TransferMetadata = transferMetadata
			m.Actions = append(m.Actions, entry)

			continue
		}

		return errors.New("failed unmarshalling metadata, type not recognized")
	}

	return nil
}

// sameOwnerSignedAction is implemented by transfer actions that can carry one signature by the
// owner of all their inputs (see sameowner.SignedAction).
type sameOwnerSignedAction interface {
	IsSameOwnerSigned() bool
}

// TransferInputOwnersProvider is implemented by non-graph-hiding transfer actions that
// expose the signed owner identity of each input token, allowing TransferMetadata.Match
// to bind present metadata Senders to the action's input owners.
type TransferInputOwnersProvider interface {
	GetInputOwners() []Identity
}
