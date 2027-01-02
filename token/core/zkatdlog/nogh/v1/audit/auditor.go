/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package audit

import (
	"bytes"
	"context"
	"math/big"
	"slices"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/issue"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"go.opentelemetry.io/otel/trace"
)

const (
	// tokenTypeNotNeeded is used when creating inspectable tokens for validation
	// where the token type is not required (e.g., for transfer inputs)
	tokenTypeNotNeeded token2.Type = ""
)

// SigningIdentity is an alias for driver.SigningIdentity
//
//go:generate counterfeiter -test -o fake_signing_identity_test.go -fake-name SigningIdentity . SigningIdentity
type SigningIdentity = driver.SigningIdentity

// InfoMatcher deserialize audit information
//
//go:generate counterfeiter -test -o fake_info_matcher_test.go -fake-name InfoMatcher . InfoMatcher
type InfoMatcher interface {
	MatchIdentity(ctx context.Context, id driver.Identity, ai []byte) error
	Recipients(raw driver.Identity) ([]driver.Identity, error)
}

// InspectableIdentity contains the identity and its corresponding audit info.
type InspectableIdentity struct {
	Identity         driver.Identity
	IdentityFromMeta driver.Identity
	AuditInfo        []byte
}

// InspectableData contains the token data and its opening.
type InspectableData struct {
	Data      *math.G1
	TokenType token2.Type
	Value     *math.Zr
	BF        *math.Zr
}

// InspectableToken contains a zkat token and the information that allows
// an auditor to learn its content.
type InspectableToken struct {
	Identity InspectableIdentity
	Data     InspectableData
}

// NewInspectableToken creates a new InspectableToken.
func NewInspectableToken(
	token *token.Token,
	ownerAuditInfo []byte,
	tokenType token2.Type,
	value *math.Zr,
	bf *math.Zr,
) (*InspectableToken, error) {
	if token == nil {
		return nil, errors.New("cannot create inspectable token: nil token")
	}

	return &InspectableToken{
		Identity: InspectableIdentity{
			Identity:  token.Owner,
			AuditInfo: ownerAuditInfo,
		},
		Data: InspectableData{
			Data:      token.Data,
			TokenType: tokenType,
			Value:     value,
			BF:        bf,
		},
	}, nil
}

// ValidateIssueAuditFunc is a function type for validating issue actions during audit.
type ValidateIssueAuditFunc = common.ValidateIssueAuditFunc[*v1.PublicParams, *issue.Action, *transfer.Action, driver.Deserializer]

// ValidateTransferAuditFunc is a function type for validating transfer actions during audit.
type ValidateTransferAuditFunc = common.ValidateTransferAuditFunc[*v1.PublicParams, *issue.Action, *transfer.Action, driver.Deserializer]

// AuditContext is the context for zkatdlog auditing operations.
type AuditContext = common.AuditContext[*v1.PublicParams, *issue.Action, *transfer.Action, driver.Deserializer]

// ActionDeserializer deserializes zkatdlog actions.
type ActionDeserializer struct {
	// PublicParams provides the curve every decoded element must belong to.
	PublicParams *v1.PublicParams
}

// DeserializeActions deserializes issue and transfer actions from a token request.
func (a *ActionDeserializer) DeserializeActions(tr *driver.TokenRequest) ([]*issue.Action, []*transfer.Action, error) {
	if a.PublicParams == nil {
		return nil, nil, errors.New("public parameters not set")
	}
	issues := tr.GetIssues()
	issueActions := make([]*issue.Action, len(issues))
	for i := range issues {
		ia := &issue.Action{}
		if err := ia.Deserialize(issues[i], a.PublicParams.Curve); err != nil {
			return nil, nil, err
		}
		issueActions[i] = ia
	}

	transfers := tr.GetTransfers()
	transferActions := make([]*transfer.Action, len(transfers))
	for i := range transfers {
		ta := &transfer.Action{}
		if err := ta.Deserialize(transfers[i], a.PublicParams.Curve); err != nil {
			return nil, nil, err
		}
		transferActions[i] = ta
	}

	return issueActions, transferActions, nil
}

// Auditor is the generic auditor type for zkatdlog.
type Auditor = common.Auditor[*v1.PublicParams, *issue.Action, *transfer.Action, driver.Deserializer]

// NewAuditor creates a new Auditor for zkatdlog validation.
func NewAuditor(logger logging.Logger, tracer trace.Tracer, infoMatcher InfoMatcher, pp []*math.G1, c *math.Curve, precision uint64, issuers []driver.Identity) *Auditor {
	publicParams := &v1.PublicParams{
		Curve:              c.ID(),
		PedersenGenerators: pp,
		QuantityPrecision:  precision,
		IssuerIDs:          issuers,
	}

	issueValidators := []ValidateIssueAuditFunc{
		IssueAuditValidate(infoMatcher, pp, c),
	}

	transferValidators := []ValidateTransferAuditFunc{
		TransferAuditValidate(infoMatcher, pp, c),
	}

	var des driver.Deserializer
	if d, ok := infoMatcher.(driver.Deserializer); ok {
		des = d
	}

	auditor := common.NewAuditor[*v1.PublicParams, *issue.Action, *transfer.Action, driver.Deserializer](
		logger,
		tracer,
		publicParams,
		des,
		&ActionDeserializer{PublicParams: publicParams},
		issueValidators,
		transferValidators,
	)

	return auditor
}

// AuditorWrapper wraps the generic auditor with zkatdlog-specific helper methods.
type AuditorWrapper struct {
	*Auditor
	InfoMatcher    InfoMatcher
	PedersenParams []*math.G1
	Curve          *math.Curve
}

// NewAuditorWrapper creates a wrapper around the auditor with helper methods.
func NewAuditorWrapper(logger logging.Logger, tracer trace.Tracer, infoMatcher InfoMatcher, pp []*math.G1, c *math.Curve, precision uint64, issuers []driver.Identity) *AuditorWrapper {
	return &AuditorWrapper{
		Auditor:        NewAuditor(logger, tracer, infoMatcher, pp, c, precision, issuers),
		InfoMatcher:    infoMatcher,
		PedersenParams: pp,
		Curve:          c,
	}
}

// InspectOutput is a convenience method that wraps the standalone InspectOutput function.
func (a *AuditorWrapper) InspectOutput(ctx context.Context, output *InspectableToken, index int) error {
	return InspectOutput(ctx, a.InfoMatcher, a.PedersenParams, a.Curve, output, index)
}

// InspectIdentity is a convenience method that wraps the standalone InspectIdentity function.
func (a *AuditorWrapper) InspectIdentity(ctx context.Context, matcher InfoMatcher, identity *InspectableIdentity, index int) error {
	return InspectIdentity(ctx, matcher, identity, index)
}

// validateIssueAuditAction validates auditCtx's issue action and its metadata: structural
// correspondence, inputs, outputs, token types, and the issuer identity.
func validateIssueAuditAction(ctx context.Context, infoMatcher InfoMatcher, pedersenParams []*math.G1, curve *math.Curve, auditCtx *AuditContext) error {
	// Get the issue action
	action := auditCtx.IssueAction
	if action == nil {
		return errors.Errorf("issue action is nil")
	}

	// Reject before signing what the validator would reject anyway (GHSA-8pg9-2ph5-j563)
	if err := issue.CheckInputsPolicy(auditCtx.PP.Issuers(), len(action.Inputs)); err != nil {
		return err
	}

	// Get the metadata for this specific action using ActionIndex
	if auditCtx.ActionIndex >= len(auditCtx.TokenRequestMetadata.Actions) {
		return errors.Errorf("action index %d out of range (have %d actions)", auditCtx.ActionIndex, len(auditCtx.TokenRequestMetadata.Actions))
	}

	actionMeta := auditCtx.TokenRequestMetadata.Actions[auditCtx.ActionIndex]
	if actionMeta.IssueMetadata == nil {
		return errors.Errorf("issue metadata not found at action index %d", auditCtx.ActionIndex)
	}

	metadata := actionMeta.IssueMetadata

	// Use IssueMetadata.Match to validate structural correspondence
	if err := metadata.Match(action); err != nil {
		return errors.Wrapf(err, "issue action does not match metadata")
	}

	// Validate inputs (for token upgrades)
	if err := validateIssueInputs(action.Inputs, metadata.Inputs); err != nil {
		return err
	}

	// Validate outputs
	outputMetas, err := validateIssueOutputs(ctx, infoMatcher, pedersenParams, curve, action.Outputs, metadata.Outputs)
	if err != nil {
		return err
	}

	// Validate that all inputs have the same token type
	if err := common.ValidateIssueActionTokenTypes(metadata, auditCtx.AuditTokens); err != nil {
		return errors.Wrapf(err, "token type validation failed for issue action")
	}

	// Validate that all outputs share a single token type and match any input token type (upgrades)
	if err := validateIssueOutputTokenTypes(metadata.Inputs, outputMetas, auditCtx.AuditTokens); err != nil {
		return errors.Wrapf(err, "output token type validation failed for issue action")
	}

	// Validate issuer identity
	if err := validateIssuer(ctx, infoMatcher, auditCtx.PP.Issuers(), action.Issuer, &metadata.Issuer); err != nil {
		return err
	}

	return nil
}

// IssueAuditValidate returns a validation function for issue actions.
func IssueAuditValidate(infoMatcher InfoMatcher, pedersenParams []*math.G1, curve *math.Curve) ValidateIssueAuditFunc {
	return func(ctx context.Context, auditCtx *AuditContext) error {
		return validateIssueAuditAction(ctx, infoMatcher, pedersenParams, curve, auditCtx)
	}
}

// TransferAuditValidate returns a validation function for transfer actions.
func TransferAuditValidate(infoMatcher InfoMatcher, pedersenParams []*math.G1, curve *math.Curve) ValidateTransferAuditFunc {
	return func(ctx context.Context, auditCtx *AuditContext) error {
		// Get the transfer action
		action := auditCtx.TransferAction
		if action == nil {
			return errors.Errorf("transfer action is nil")
		}

		// Get the metadata for this specific action using ActionIndex
		if auditCtx.ActionIndex >= len(auditCtx.TokenRequestMetadata.Actions) {
			return errors.Errorf("action index %d out of range (have %d actions)", auditCtx.ActionIndex, len(auditCtx.TokenRequestMetadata.Actions))
		}

		actionMeta := auditCtx.TokenRequestMetadata.Actions[auditCtx.ActionIndex]
		if actionMeta.TransferMetadata == nil {
			return errors.Errorf("transfer metadata not found at action index %d", auditCtx.ActionIndex)
		}

		metadata := actionMeta.TransferMetadata

		// Use TransferMetadata.Match to validate structural correspondence
		if err := metadata.Match(action); err != nil {
			return errors.Wrapf(err, "transfer action does not match metadata")
		}

		actionSigs, err := common.ExtractActionSignatures(auditCtx.TokenRequest, auditCtx.ActionIndex)
		if err != nil {
			return errors.Wrapf(err, "failed extracting action signatures for transfer action [%d]", auditCtx.ActionIndex)
		}
		var signedMsg []byte
		if len(actionSigs) > 0 {
			signedMsg, err = auditCtx.TokenRequest.MarshalToMessageToSign([]byte(auditCtx.Anchor))
			if err != nil {
				return errors.Wrapf(err, "failed marshaling token request to message to sign for transfer action [%d]", auditCtx.ActionIndex)
			}
		}

		// Validate inputs
		if err := validateTransferInputs(ctx, infoMatcher, auditCtx.Deserializer, action, metadata, auditCtx.AuditTokens, actionSigs, signedMsg); err != nil {
			return err
		}

		// Validate outputs
		outputMetas, err := validateTransferOutputs(ctx, infoMatcher, pedersenParams, curve, action.Outputs, metadata.Outputs)
		if err != nil {
			return err
		}

		// Validate that all inputs have the same token type.
		if err := common.ValidateTransferActionTokenTypes(metadata, auditCtx.AuditTokens); err != nil {
			return errors.Wrapf(err, "token type validation failed for transfer action")
		}

		// Validate that every output's opened token type matches the input token type
		// (defense-in-depth alongside the transfer proof's TypeAndSumVerifier).
		if err := validateTransferOutputTokenTypes(metadata.Inputs, outputMetas, auditCtx.AuditTokens); err != nil {
			return errors.Wrapf(err, "output token type validation failed for transfer action")
		}

		// Independent value-conservation cross-check (defense-in-depth vs. the transfer proof's
		// TypeAndSumVerifier): the auditor has already opened and verified both the input and the
		// output values, so it can confirm the sums balance from its own data.
		if err := validateTransferValueConservation(metadata, outputMetas, auditCtx.AuditTokens, auditCtx.PP.Precision()); err != nil {
			return errors.Wrapf(err, "value conservation check failed for transfer action")
		}

		// For redeems under a closed issuer policy (len(PP.Issuers()) > 0), require an issuer
		// and validate that it is listed in the public parameters (mirroring
		// verifyTransferRedeemIssuerSignature in validator_transfer.go). Under an open issuer
		// policy (len(PP.Issuers()) == 0), redeems may be approved with or without an issuer.
		if action.IsRedeem() {
			if issuers := auditCtx.PP.Issuers(); len(issuers) != 0 {
				if metadata.Issuer.Identity.IsNone() {
					return errors.New("missing issuer for redeem action")
				}
				if err := validateRedeemIssuer(issuers, metadata.Issuer.Identity); err != nil {
					return err
				}
			}
		}

		return nil
	}
}

// validateTransferValueConservation cross-checks that the sum of a transfer's input values equals
// the sum of its output values, using the cleartext openings the auditor already holds and has
// verified: input quantities come from the audit-token store (auditTokens), and output values come
// from the output metadata whose commitments validateTransferOutputs/InspectOutput have already
// confirmed open to exactly these values. It is an independent, defense-in-depth restatement of the
// guarantee the transfer proof's TypeAndSumVerifier enforces cryptographically, so a regression in
// proof wiring cannot silently let a non-conserving transfer pass audit. Redeem outputs carry a real
// committed value and are included in the output sum. precision is the public-parameter quantity
// precision used to decode the input quantity strings.
func validateTransferValueConservation(
	metadata *driver.TransferMetadata,
	outputMetas []*token.Metadata,
	auditTokens map[string]*token2.Token,
	precision uint64,
) error {
	inputSum, err := sumTransferInputValues(metadata.Inputs, auditTokens, precision)
	if err != nil {
		return err
	}
	outputSum, err := sumTransferOutputValues(outputMetas)
	if err != nil {
		return err
	}

	if inputSum.Cmp(outputSum) != 0 {
		return errors.Errorf(
			"value conservation violated: inputs sum to [%s] but outputs sum to [%s]",
			inputSum.String(), outputSum.String(),
		)
	}

	return nil
}

// validateIssueOutputTokenTypes verifies that all issued outputs share a single token type,
// and when inputs are present (token upgrades), that it matches the input token type.
func validateIssueOutputTokenTypes(
	inputs []*driver.IssueInputMetadata,
	outputMetas []*token.Metadata,
	auditTokens map[string]*token2.Token,
) error {
	var expectedType token2.Type
	for _, in := range inputs {
		if in != nil && in.TokenID != nil {
			if at, ok := auditTokens[in.TokenID.String()]; ok && at != nil && at.Type != "" {
				expectedType = at.Type

				break
			}
		}
	}
	for i, om := range outputMetas {
		if om == nil {
			return errors.Errorf("output metadata at index [%d] is nil", i)
		}
		if expectedType == "" {
			expectedType = om.Type
		} else if om.Type != expectedType {
			return errors.Errorf("token type mismatch in issue action: output [%d] has type [%s] but expected [%s]", i, om.Type, expectedType)
		}
	}

	return nil
}

// validateTransferOutputTokenTypes verifies that every transfer output's opened token type
// matches the input token type from auditTokens.
func validateTransferOutputTokenTypes(
	inputs []*driver.TransferInputMetadata,
	outputMetas []*token.Metadata,
	auditTokens map[string]*token2.Token,
) error {
	var expectedType token2.Type
	for _, in := range inputs {
		if in != nil && in.TokenID != nil {
			if at, ok := auditTokens[in.TokenID.String()]; ok && at != nil {
				expectedType = at.Type

				break
			}
		}
	}
	for i, om := range outputMetas {
		if om == nil {
			return errors.Errorf("output metadata at index [%d] is nil", i)
		}
		if om.Type != expectedType {
			return errors.Errorf("token type mismatch in transfer action: output [%d] has type [%s] but expected [%s]", i, om.Type, expectedType)
		}
	}

	return nil
}

// sumTransferInputValues sums the input values from the audit tokens, looked up by the metadata
// input IDs. precision is used to decode the input quantity strings.
func sumTransferInputValues(
	inputs []*driver.TransferInputMetadata,
	auditTokens map[string]*token2.Token,
	precision uint64,
) (*big.Int, error) {
	inputSum := big.NewInt(0)
	for i, in := range inputs {
		if in == nil || in.TokenID == nil {
			return nil, errors.Errorf("transfer input metadata at index [%d] has no token ID", i)
		}
		at, ok := auditTokens[in.TokenID.String()]
		if !ok || at == nil {
			return nil, errors.Errorf("audit token for input [%d] [%s] not found", i, in.TokenID)
		}
		q, err := token2.ToQuantity(at.Quantity, precision)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to parse input quantity at index [%d]", i)
		}
		inputSum.Add(inputSum, q.ToBigInt())
	}

	return inputSum, nil
}

// sumTransferOutputValues sums the output values from the already deserialized and
// commitment-verified output metadata openings.
func sumTransferOutputValues(outputMetas []*token.Metadata) (*big.Int, error) {
	outputSum := big.NewInt(0)
	for i, tm := range outputMetas {
		if tm == nil {
			return nil, errors.Errorf("transfer output metadata at index [%d] is nil", i)
		}
		if tm.Value == nil {
			return nil, errors.Errorf("output metadata at index [%d] has no value", i)
		}
		v, err := tm.Value.Uint()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to read output value at index [%d]", i)
		}
		outputSum.Add(outputSum, new(big.Int).SetUint64(v))
	}

	return outputSum, nil
}

// validateRedeemIssuer checks that the issuer who approved a redeem is one of the issuers
// listed in the public parameters.
func validateRedeemIssuer(issuers []driver.Identity, issuer driver.Identity) error {
	for _, i := range issuers {
		if i.Equal(issuer) {
			return nil
		}
	}

	return errors.Errorf("issuer [%s] is not a recognized issuer", issuer)
}

// validateIssueInputs validates issue action inputs against metadata.
func validateIssueInputs(inputs []*issue.ActionInput, inputsMetadata []*driver.IssueInputMetadata) error {
	for i, input := range inputs {
		if input == nil {
			return errors.Errorf("input at index [%d] is nil", i)
		}
		if input.Token == nil {
			return errors.Errorf("input token at index [%d] is nil", i)
		}

		inputMetadata := inputsMetadata[i]
		if inputMetadata == nil {
			return errors.Errorf("input metadata at index [%d] is nil", i)
		}

		// Validate TokenID is present and matches the actual input token ID
		if inputMetadata.TokenID == nil {
			return errors.Errorf("input metadata at index [%d] has nil TokenID", i)
		}
		if !inputMetadata.TokenID.Equal(input.ID) {
			return errors.Errorf(
				"token ID mismatch at input [%d]: metadata has [%s:%d] but action has [%s:%d]",
				i,
				inputMetadata.TokenID.TxId, inputMetadata.TokenID.Index,
				input.ID.TxId, input.ID.Index,
			)
		}
	}

	return nil
}

// validateIssueOutputs validates issue action outputs against metadata and returns
// the deserialized token metadata for each output.
func validateIssueOutputs(ctx context.Context, infoMatcher InfoMatcher, pedersenParams []*math.G1, curve *math.Curve, outputs []*token.Token, outputsMetadata []*driver.IssueOutputMetadata) ([]*token.Metadata, error) {
	result := make([]*token.Metadata, len(outputs))
	for i, output := range outputs {
		if output == nil {
			return nil, errors.Errorf("output at index [%d] is nil", i)
		}

		outputMetadata := outputsMetadata[i]
		if outputMetadata == nil {
			return nil, errors.Errorf("output metadata at index [%d] is nil", i)
		}

		// Issue actions cannot redeem tokens
		if output.IsRedeem() {
			return nil, errors.Errorf("issue action cannot redeem tokens")
		}

		// Deserialize token metadata
		tokenMetadata := &token.Metadata{}
		if err := tokenMetadata.Deserialize(outputMetadata.OutputMetadata, curve.ID()); err != nil {
			return nil, errors.Wrapf(err, "failed to deserialize token metadata at index [%d]", i)
		}
		if err := tokenMetadata.Validate(true); err != nil {
			return nil, errors.Wrapf(err, "invalid token metadata at index [%d]", i)
		}

		// Create inspectable token and validate commitment
		inspectable, err := NewInspectableToken(
			output,
			outputMetadata.OutputAuditInfo,
			tokenMetadata.Type,
			tokenMetadata.Value,
			tokenMetadata.BlindingFactor,
		)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to create inspectable token for output [%d]", i)
		}

		if err := InspectOutput(ctx, infoMatcher, pedersenParams, curve, inspectable, i); err != nil {
			return nil, errors.Wrapf(err, "failed inspecting output [%d]", i)
		}

		// Validate receivers match recipients
		if err := validateOutputReceivers(ctx, infoMatcher, output.Owner, outputMetadata.Receivers, i, true); err != nil {
			return nil, err
		}
		result[i] = tokenMetadata
	}

	return result, nil
}

// validateIssuer validates the issuer identity against metadata and confirms it is one of the
// issuers listed in the public parameters. When the public parameters do not list any issuer,
// issuance is open-policy (mirrors the validator's IssueValidate) and membership is not enforced.
func validateIssuer(ctx context.Context, infoMatcher InfoMatcher, issuers []driver.Identity, issuer driver.Identity, issuerMetadata *driver.AuditableIdentity) error {
	issuerIdentity := InspectableIdentity{
		Identity:         issuer,
		IdentityFromMeta: issuerMetadata.Identity,
		AuditInfo:        issuerMetadata.AuditInfo,
	}
	if err := InspectIdentity(ctx, infoMatcher, &issuerIdentity, 0); err != nil {
		return errors.Wrapf(err, "failed checking issuer identity")
	}

	if len(issuers) != 0 && !slices.ContainsFunc(issuers, issuer.Equal) {
		return errors.Errorf("issuer [%s] is not a recognized issuer", issuer)
	}

	return nil
}

// combinedOwnerVerifierProvider mirrors validator.CombinedOwnerVerifierProvider so the auditor
// can verify SameOwnerSignature transfers without importing the validator package.
type combinedOwnerVerifierProvider interface {
	GetCombinedOwnerVerifier(ctx context.Context, owners []driver.Identity, bind []byte) (driver.Identity, driver.Verifier, error)
}

// validateTransferInput validates the i-th transfer action input against its metadata,
// stored audit token owner, and optional spend signature.
func validateTransferInput(
	ctx context.Context,
	infoMatcher InfoMatcher,
	des driver.Deserializer,
	i int,
	actionInput *transfer.ActionInput,
	inputMetadata *driver.TransferInputMetadata,
	auditTokens map[string]*token2.Token,
	sameOwner bool,
	sig []byte,
	hasSigs bool,
	signedMsg []byte,
) error {
	if actionInput == nil || actionInput.Token == nil {
		return errors.Errorf("input at index [%d] is nil", i)
	}
	if actionInput.ID == nil {
		return errors.Errorf("input at index [%d] has nil ID", i)
	}
	if inputMetadata == nil {
		return errors.Errorf("metadata for input at index [%d] is nil", i)
	}

	// Validate exactly one sender in metadata
	if len(inputMetadata.Senders) != 1 {
		return errors.Errorf(
			"input metadata at index [%d] must have exactly one sender, found [%d]",
			i,
			len(inputMetadata.Senders),
		)
	}

	if inputMetadata.Senders[0] == nil {
		return errors.Errorf("sender at index [%d] is nil", i)
	}

	// Validate sender identity matches token owner
	if !bytes.Equal(inputMetadata.Senders[0].Identity, actionInput.Token.Owner) {
		return errors.Errorf(
			"sender identity at index [%d] does not match token owner",
			i,
		)
	}

	// Validate TokenID matches the actual input token ID
	if inputMetadata.TokenID != nil && !inputMetadata.TokenID.Equal(*actionInput.ID) {
		return errors.Errorf(
			"token ID mismatch at input [%d]: metadata has [%s:%d] but action has [%s:%d]",
			i,
			inputMetadata.TokenID.TxId, inputMetadata.TokenID.Index,
			actionInput.ID.TxId, actionInput.ID.Index,
		)
	}

	// Bind the action input's owner to the auditor's stored copy of the spent token (mirroring fabtoken).
	if auditToken, ok := auditTokens[actionInput.ID.String()]; ok && auditToken != nil && len(auditToken.Owner) > 0 {
		if !bytes.Equal(auditToken.Owner, actionInput.Token.Owner) {
			return errors.Errorf("token owner at index [%d] does not match the stored token owner", i)
		}
	}

	// Create inspectable token for input (only need audit info for sender)
	inspectable, err := NewInspectableToken(
		actionInput.Token,
		inputMetadata.Senders[0].AuditInfo,
		tokenTypeNotNeeded,
		nil, // Value not needed for input validation
		nil, // BlindingFactor not needed for input validation
	)
	if err != nil {
		return errors.Wrapf(err, "failed to create inspectable token for input at index [%d]", i)
	}

	// Validate sender identity
	if inspectable.Identity.Identity.IsNone() {
		return errors.Errorf("input at index [%d] has empty owner", i)
	}

	if sameOwner {
		// For SameOwnerSignature transfers, the single combined signature is verified and
		// spend-matched at the action level in validateTransferInputs; verify each input's
		// audit info matches its owner here.
		if err := InspectIdentity(ctx, infoMatcher, &inspectable.Identity, i); err != nil {
			return errors.Wrapf(err, "failed inspecting input sender at index [%d]", i)
		}
		if len(inputMetadata.SpendAuditInfo) > 0 {
			spendInspectable := &InspectableIdentity{
				Identity:  actionInput.Token.Owner,
				AuditInfo: inputMetadata.SpendAuditInfo,
			}
			if err := InspectIdentity(ctx, infoMatcher, spendInspectable, i); err != nil {
				return errors.Wrapf(err, "failed inspecting input spend audit info at index [%d]", i)
			}
		}

		return nil
	}

	if hasSigs {
		if des == nil {
			return errors.Errorf("deserializer is nil; cannot verify input spend signature at index [%d]", i)
		}
		verifier, err := des.GetOwnerVerifier(ctx, actionInput.Token.Owner)
		if err != nil {
			return errors.Wrapf(err, "failed getting owner verifier for input at index [%d]", i)
		}
		if err := verifier.Verify(signedMsg, sig); err != nil {
			return errors.Wrapf(err, "input spend signature at index [%d] failed verification", i)
		}
	}

	effectiveAuditInfo := inputMetadata.Senders[0].AuditInfo
	if len(inputMetadata.SpendAuditInfo) > 0 {
		if err := InspectIdentity(ctx, infoMatcher, &inspectable.Identity, i); err != nil {
			return errors.Wrapf(err, "failed inspecting input sender at index [%d]", i)
		}
		effectiveAuditInfo = inputMetadata.SpendAuditInfo
	}

	if spendMatcher, ok := infoMatcher.(driver.SpendAuditMatcher); ok {
		if len(effectiveAuditInfo) == 0 {
			return errors.Errorf("failed to inspect identity at index [%d]: audit info is nil", i)
		}
		if err := spendMatcher.MatchSpendIdentity(ctx, actionInput.Token.Owner, effectiveAuditInfo, sig); err != nil {
			return errors.Wrapf(err, "owner at index [%d] does not match the provided opening", i)
		}

		return nil
	}

	effectiveInspectable := &InspectableIdentity{
		Identity:  actionInput.Token.Owner,
		AuditInfo: effectiveAuditInfo,
	}
	if err := InspectIdentity(ctx, infoMatcher, effectiveInspectable, i); err != nil {
		return errors.Wrapf(err, "failed inspecting input sender at index [%d]", i)
	}

	return nil
}

// validateTransferInputs validates transfer action inputs against metadata and spend signatures.
func validateTransferInputs(
	ctx context.Context,
	infoMatcher InfoMatcher,
	des driver.Deserializer,
	action *transfer.Action,
	metadata *driver.TransferMetadata,
	auditTokens map[string]*token2.Token,
	actionSigs [][]byte,
	signedMsg []byte,
) error {
	inputs := action.Inputs
	inputsMetadata := metadata.Inputs
	hasSigs := len(actionSigs) > 0

	if action.SameOwnerSignature {
		for i, actionInput := range inputs {
			if err := validateTransferInput(ctx, infoMatcher, des, i, actionInput, inputsMetadata[i], auditTokens, true, nil, false, nil); err != nil {
				return err
			}
		}
		if len(metadata.OwnerSigners) != 1 {
			return errors.Errorf("same-owner transfer metadata must have exactly one owner signer, found [%d]", len(metadata.OwnerSigners))
		}
		if len(metadata.OwnerSigners[0].AuditInfo) == 0 {
			return errors.New("same-owner transfer metadata owner signer has empty audit info")
		}
		var sig []byte
		if hasSigs {
			sig = actionSigs[0]
		}
		combinedID := metadata.OwnerSigners[0].Identity
		if hasSigs && des == nil {
			return errors.New("deserializer is nil; cannot verify same-owner spend signature")
		}
		if des != nil {
			provider, ok := des.(combinedOwnerVerifierProvider)
			if !ok {
				return errors.New("deserializer does not support combined owner verification for same-owner transfer")
			}
			owners, bind, err := action.SameOwnerStatement()
			if err != nil {
				return errors.Wrap(err, "failed deriving same-owner statement")
			}
			combined, verifier, err := provider.GetCombinedOwnerVerifier(ctx, owners, bind)
			if err != nil {
				return errors.Wrap(err, "failed deriving combined owner verifier")
			}
			if !combined.Equal(metadata.OwnerSigners[0].Identity) {
				return errors.New("same-owner transfer metadata owner signer identity does not match derived combined owner")
			}
			if hasSigs {
				if err := verifier.Verify(signedMsg, sig); err != nil {
					return errors.Wrap(err, "same-owner spend signature failed verification")
				}
			}
			combinedID = combined
		}
		if spendMatcher, ok := infoMatcher.(driver.SpendAuditMatcher); ok {
			// For same-owner transfers, each individual input has already passed MatchIdentity above,
			// and the combined owner's AuditInfo may be a reference audit info (e.g., idemixnym's
			// CombinedReferenceAuditInfo) that does not pass MatchIdentity on its own. Only invoke
			// MatchSpendIdentity when the combined identity's deserializer natively implements
			// driver.SpendAuditMatcher (or when infoMatcher does not expose HasSpendAuditMatcher).
			checker, hasChecker := infoMatcher.(interface{ HasSpendAuditMatcher(driver.Identity) bool })
			if !hasChecker || checker.HasSpendAuditMatcher(combinedID) {
				if err := spendMatcher.MatchSpendIdentity(ctx, combinedID, metadata.OwnerSigners[0].AuditInfo, sig); err != nil {
					return errors.Wrap(err, "same-owner spend audit info does not match combined owner and signature")
				}
			}
		}

		return nil
	}

	if hasSigs && len(actionSigs) < len(inputs) {
		return errors.Errorf("expected at least [%d] input signatures, got [%d]", len(inputs), len(actionSigs))
	}

	for i, actionInput := range inputs {
		var sig []byte
		if hasSigs && i < len(actionSigs) {
			sig = actionSigs[i]
		}
		if err := validateTransferInput(ctx, infoMatcher, des, i, actionInput, inputsMetadata[i], auditTokens, false, sig, hasSigs, signedMsg); err != nil {
			return err
		}
	}

	return nil
}

// validateTransferOutput validates the i-th transfer action output against its metadata
// and returns the deserialized token metadata.
func validateTransferOutput(ctx context.Context, infoMatcher InfoMatcher, pedersenParams []*math.G1, curve *math.Curve, i int, output *token.Token, outputMetadata *driver.TransferOutputMetadata) (*token.Metadata, error) {
	if output == nil {
		return nil, errors.Errorf("output at index [%d] is nil", i)
	}
	if outputMetadata == nil {
		return nil, errors.Errorf("output metadata at index [%d] is nil", i)
	}

	// Validate receivers for non-redeem outputs
	if !output.IsRedeem() {
		if err := validateOutputReceivers(ctx, infoMatcher, output.Owner, outputMetadata.Receivers, i, false); err != nil {
			return nil, err
		}
	}

	// Deserialize token metadata
	tokenMetadata := &token.Metadata{}
	if err := tokenMetadata.Deserialize(outputMetadata.OutputMetadata, curve.ID()); err != nil {
		return nil, errors.Wrapf(err, "failed to deserialize token metadata at index [%d]", i)
	}
	if err := tokenMetadata.Validate(false); err != nil {
		return nil, errors.Wrapf(err, "invalid token metadata at index [%d]", i)
	}

	// Create inspectable token using OutputAuditInfo (primary audit info for transfer outputs)
	inspectable, err := NewInspectableToken(
		output,
		outputMetadata.OutputAuditInfo,
		tokenMetadata.Type,
		tokenMetadata.Value,
		tokenMetadata.BlindingFactor,
	)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to create inspectable token at index [%d]", i)
	}

	// Validate output commitment and identity
	if err := InspectOutput(ctx, infoMatcher, pedersenParams, curve, inspectable, i); err != nil {
		return nil, errors.Wrapf(err, "failed inspecting output at index [%d]", i)
	}

	return tokenMetadata, nil
}

// validateTransferOutputs validates transfer action outputs against metadata and returns
// the deserialized token metadata for each output.
func validateTransferOutputs(ctx context.Context, infoMatcher InfoMatcher, pedersenParams []*math.G1, curve *math.Curve, outputs []*token.Token, outputsMetadata []*driver.TransferOutputMetadata) ([]*token.Metadata, error) {
	result := make([]*token.Metadata, len(outputs))
	for i, output := range outputs {
		tm, err := validateTransferOutput(ctx, infoMatcher, pedersenParams, curve, i, output, outputsMetadata[i])
		if err != nil {
			return nil, err
		}
		result[i] = tm
	}

	return result, nil
}

// validateOutputReceivers validates that output receivers in metadata match recipients extracted from the owner.
// The requireNonEmpty parameter controls whether empty receiver identities are allowed (issue vs transfer).
func validateOutputReceivers(
	ctx context.Context,
	infoMatcher InfoMatcher,
	owner driver.Identity,
	receivers []*driver.AuditableIdentity,
	outputIndex int,
	requireNonEmpty bool,
) error {
	// Extract recipients from the output owner
	recipients, err := infoMatcher.Recipients(owner)
	if err != nil {
		return errors.Wrapf(err, "failed to extract recipients from output owner at index [%d]", outputIndex)
	}

	// Validate that recipients slice is non-empty
	if len(recipients) == 0 {
		return errors.Errorf("output at index [%d] has no recipients", outputIndex)
	}

	// Validate that metadata provides receivers for all recipients in the action
	if len(receivers) != len(recipients) {
		return errors.Errorf(
			"output at index [%d] has [%d] recipients but metadata has [%d] receivers",
			outputIndex, len(recipients), len(receivers),
		)
	}

	// Validate all receivers and their identities
	for j, receiver := range receivers {
		if err := validateOutputReceiver(ctx, infoMatcher, receiver, recipients[j], j, outputIndex, requireNonEmpty); err != nil {
			return err
		}
	}

	return nil
}

// validateOutputReceiver validates the j-th receiver (of output outputIndex) against the
// recipient extracted from the output owner, then inspects the receiver identity.
//
// requireNonEmpty controls whether an empty receiver identity is allowed (issue vs transfer):
// for issue actions, identity must be non-empty and match; for transfer actions, an empty
// identity is allowed (optional validation).
func validateOutputReceiver(ctx context.Context, infoMatcher InfoMatcher, receiver *driver.AuditableIdentity, recipient driver.Identity, j, outputIndex int, requireNonEmpty bool) error {
	if receiver == nil {
		return errors.Errorf("receiver at index [%d] for output [%d] is nil", j, outputIndex)
	}

	if requireNonEmpty {
		if len(receiver.Identity) == 0 || !bytes.Equal(recipient, receiver.Identity) {
			return errors.Errorf(
				"recipient at index [%d] for output [%d] does not match receiver identity in metadata",
				j, outputIndex,
			)
		}
	} else {
		if len(receiver.Identity) > 0 && !bytes.Equal(recipient, receiver.Identity) {
			return errors.Errorf(
				"recipient at index [%d] for output [%d] does not match receiver identity in metadata",
				j, outputIndex,
			)
		}
	}

	// Inspect receiver identity
	receiverInspectable := InspectableIdentity{
		Identity:  receiver.Identity,
		AuditInfo: receiver.AuditInfo,
	}
	if err := InspectIdentity(ctx, infoMatcher, &receiverInspectable, outputIndex); err != nil {
		return errors.Wrapf(err, "failed inspecting receiver [%d] at output [%d]", j, outputIndex)
	}

	return nil
}

// InspectOutput verifies that the commitments in an output token of a given index
// match the information provided in the clear.
func InspectOutput(ctx context.Context, infoMatcher InfoMatcher, pedersenParams []*math.G1, curve *math.Curve, output *InspectableToken, index int) error {
	if output == nil || output.Data.Data == nil || output.Data.Value == nil || output.Data.BF == nil {
		return errors.Errorf("invalid output at index [%d]", index)
	}
	if curve == nil {
		return errors.Errorf("cannot inspect output at index [%d]: nil curve", index)
	}
	if len(pedersenParams) < 3 || pedersenParams[0] == nil || pedersenParams[1] == nil || pedersenParams[2] == nil {
		return errors.Errorf("cannot inspect output at index [%d]: invalid pedersen parameters", index)
	}
	// Recompute commitment from provided cleartext data
	tokenComm := commit([]*math.Zr{
		curve.HashToZr([]byte(output.Data.TokenType)),
		output.Data.Value,
		output.Data.BF,
	}, pedersenParams, curve)
	// Verify it matches the commitment in the token
	if !tokenComm.Equals(output.Data.Data) {
		return errors.Errorf("output at index [%d] does not match the provided opening", index)
	}
	// Verify owner identity if it's not a redeemed output
	if !output.Identity.Identity.IsNone() { // this is not a redeemed output
		if err := InspectIdentity(ctx, infoMatcher, &output.Identity, index); err != nil {
			return errors.Wrapf(err, "failed inspecting output at index [%d]", index)
		}
	}

	return nil
}

// InspectIdentity verifies that the audit info matches the token owner.
func InspectIdentity(ctx context.Context, matcher InfoMatcher, identity *InspectableIdentity, index int) error {
	if identity == nil || identity.Identity.IsNone() {
		return errors.Errorf("identity at index [%d] is nil, cannot inspect it", index)
	}
	if len(identity.AuditInfo) == 0 {
		return errors.Errorf("failed to inspect identity at index [%d]: audit info is nil", index)
	}
	// If identity is provided in metadata, it must match the one in the action
	if len(identity.IdentityFromMeta) != 0 {
		// enforce equality
		if !bytes.Equal(identity.IdentityFromMeta, identity.Identity) {
			return errors.Errorf("failed to inspect identity at index [%d]: identity does not match the identity from metadata", index)
		}
	}
	// Use InfoMatcher to verify that AuditInfo corresponds to the Identity
	if matcher == nil {
		return errors.Errorf("failed to inspect identity at index [%d]: nil info matcher", index)
	}
	if err := matcher.MatchIdentity(ctx, identity.Identity, identity.AuditInfo); err != nil {
		return errors.Wrapf(err, "owner at index [%d] does not match the provided opening", index)
	}

	return nil
}

// commit computes a Pedersen commitment for the given vector and generators.
func commit(vector []*math.Zr, generators []*math.G1, c *math.Curve) *math.G1 {
	com := c.NewG1()
	for i := range vector {
		com.Add(generators[i].Mul(vector[i]))
	}

	return com
}
