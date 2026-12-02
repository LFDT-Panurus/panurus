/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package audit

import (
	"bytes"
	"context"
	"slices"

	"github.com/LFDT-Panurus/panurus/token/core/common"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"go.opentelemetry.io/otel/trace"
)

// ValidateIssueAuditFunc is a function type for validating issue actions during audit.
type ValidateIssueAuditFunc = common.ValidateIssueAuditFunc[*setup.PublicParams, *actions.IssueAction, *actions.TransferAction, driver.Deserializer]

// ValidateTransferAuditFunc is a function type for validating transfer actions during audit.
type ValidateTransferAuditFunc = common.ValidateTransferAuditFunc[*setup.PublicParams, *actions.IssueAction, *actions.TransferAction, driver.Deserializer]

// AuditContext is the context for fabtoken auditing operations.
type AuditContext = common.AuditContext[*setup.PublicParams, *actions.IssueAction, *actions.TransferAction, driver.Deserializer]

// ActionDeserializer deserializes fabtoken actions.
type ActionDeserializer struct {
	// Limits are the configured resource limits stamped onto each action before
	// deserialization, so the audit path enforces the same policy as the validator.
	Limits utils.ResourceLimits
}

// DeserializeActions deserializes issue and transfer actions from a token request.
func (a *ActionDeserializer) DeserializeActions(tr *driver.TokenRequest) ([]*actions.IssueAction, []*actions.TransferAction, error) {
	issues := tr.GetIssues()
	issueActions := make([]*actions.IssueAction, len(issues))
	for i := range issues {
		ia := &actions.IssueAction{}
		ia.SetLimits(a.Limits)
		if err := ia.Deserialize(issues[i]); err != nil {
			return nil, nil, err
		}
		issueActions[i] = ia
	}

	transfers := tr.GetTransfers()
	transferActions := make([]*actions.TransferAction, len(transfers))
	for i := range transfers {
		ta := &actions.TransferAction{}
		ta.SetLimits(a.Limits)
		if err := ta.Deserialize(transfers[i]); err != nil {
			return nil, nil, err
		}
		transferActions[i] = ta
	}

	return issueActions, transferActions, nil
}

// Auditor is the generic auditor type for fabtoken.
type Auditor = common.Auditor[*setup.PublicParams, *actions.IssueAction, *actions.TransferAction, driver.Deserializer]

// NewAuditor creates a new Auditor for fabtoken validation.
//
// limits are the configured resource limits; they are threaded into the
// ActionDeserializer and applied to each action before deserialization so the
// audit path enforces the same policy as the validator (see validator.go).
func NewAuditor(logger logging.Logger, tracer trace.Tracer, deserializer driver.Deserializer, pp *setup.PublicParams, limits utils.ResourceLimits) *Auditor {
	issueValidators := []ValidateIssueAuditFunc{
		IssueAuditValidate(),
	}

	transferValidators := []ValidateTransferAuditFunc{
		TransferAuditValidate(),
	}

	return common.NewAuditor[*setup.PublicParams, *actions.IssueAction, *actions.TransferAction, driver.Deserializer](
		logger,
		tracer,
		pp,
		deserializer,
		&ActionDeserializer{Limits: limits},
		issueValidators,
		transferValidators,
	)
}

// IssueAuditValidate returns a validation function for issue actions.
func IssueAuditValidate() ValidateIssueAuditFunc {
	return func(ctx context.Context, auditCtx *AuditContext) error {
		// Get the issue action and metadata
		action := auditCtx.IssueAction
		if action == nil {
			return errors.Errorf("issue action is nil")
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

		// Validate that all inputs and outputs have the same token type
		if err := common.ValidateIssueActionTokenTypes(metadata, auditCtx.AuditTokens); err != nil {
			return errors.Wrapf(err, "token type validation failed for issue action")
		}

		return nil
	}
}

// TransferAuditValidate returns a validation function for transfer actions.
func TransferAuditValidate() ValidateTransferAuditFunc {
	return func(ctx context.Context, auditCtx *AuditContext) error {
		// Get the transfer action and metadata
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

		// Validate that all inputs have the same token type.
		// For fabtoken, output types and input/output value conservation are enforced committer-side,
		// not here and not by Match() (which only checks structural correspondence). Two distinct
		// layers are involved: TransferBalanceValidate in
		// token/core/fabtoken/v1/validator/validator_transfer.go sums the action's own declared inputs
		// (ctx.InputTokens, populated at validator_transfer.go from the input token values the action's
		// author embedded) - it does not read ledger state. The binding of those declared inputs to
		// actual ledger state is done separately by the translator's checkInputs in
		// token/services/network/common/rws/translator/translator.go, which recomputes the
		// content-bound CreateOutputSNKey(txid, idx, serializedInput) and requires that key to exist.
		if err := common.ValidateTransferActionTokenTypes(metadata, auditCtx.AuditTokens); err != nil {
			return errors.Wrapf(err, "token type validation failed for transfer action")
		}

		// Bind each input's sender, and so the enrollment ID the auditor debits, to the
		// spent token's owner, as zkatdlog does.
		if auditCtx.Deserializer == nil {
			return errors.Errorf("deserializer is nil")
		}
		if err := validateTransferInputs(ctx, auditCtx.Deserializer, action.Inputs, metadata.Inputs, auditCtx.AuditTokens, auditCtx.PP.Precision()); err != nil {
			return errors.Wrapf(err, "transfer action inputs do not match metadata")
		}

		// For redeems, validate that the issuer who approved the redeem is one of the
		// issuers listed in the public parameters, mirroring the chaincode validator's own
		// membership check (TransferSignatureValidate) and the equivalent audit-time check
		// already enforced by the zkatdlog driver. Without this, an unauthorized redeem is
		// only caught once the transaction reaches the chaincode: the auditor has already
		// appended a Pending audit record and signed by that point, so the rejected
		// transaction's movement lingers until the recovery manager's NotFoundGracePeriod
		// elapses, which can be tens of minutes. Rejecting here, before the auditor signs,
		// keeps an unauthorized redeem from ever reaching that state.
		if action.IsRedeem() && len(auditCtx.PP.Issuers()) > 0 {
			issuer := action.GetIssuer()
			if issuer == nil {
				return errors.Errorf("on redeem, must have at least one issuer")
			}
			if !slices.ContainsFunc(auditCtx.PP.Issuers(), issuer.Equal) {
				return errors.Errorf("issuer [%s] is not a recognized issuer", issuer)
			}
		}

		return nil
	}
}

// validateTransferInputs checks that every input's metadata names exactly one sender. The sender
// must be the owner of the spent token, both in the action and in the auditor's own copy of the
// token, and its audit info must match that owner. The action input's type and quantity must
// equal those of the stored token.
func validateTransferInputs(
	ctx context.Context,
	des driver.Deserializer,
	inputs []*actions.TransferActionInput,
	inputsMetadata []*driver.TransferInputMetadata,
	auditTokens map[string]*token.Token,
	precision uint64,
) error {
	if len(inputs) != len(inputsMetadata) {
		return errors.Errorf("expected [%d] input metadata, got [%d]", len(inputs), len(inputsMetadata))
	}
	for i, in := range inputs {
		if in == nil || in.ID == nil || in.Input == nil {
			return errors.Errorf("input at index [%d] is nil", i)
		}
		md := inputsMetadata[i]
		if md == nil {
			return errors.Errorf("metadata for input at index [%d] is nil", i)
		}
		if len(md.Senders) != 1 {
			return errors.Errorf("input metadata at index [%d] must have exactly one sender, found [%d]", i, len(md.Senders))
		}
		sender := md.Senders[0]
		if sender == nil {
			return errors.Errorf("sender at index [%d] is nil", i)
		}
		if md.TokenID == nil || !md.TokenID.Equal(*in.ID) {
			return errors.Errorf("token ID mismatch at input [%d]", i)
		}
		owner := in.Input.Owner
		if len(owner) == 0 {
			return errors.Errorf("input at index [%d] has an empty owner", i)
		}
		if !bytes.Equal(sender.Identity, owner) {
			return errors.Errorf("sender identity at index [%d] does not match token owner", i)
		}
		auditToken, ok := auditTokens[md.TokenID.String()]
		if !ok || auditToken == nil {
			return errors.Errorf("input token at index [%d] not found in audit tokens", i)
		}
		if !bytes.Equal(auditToken.Owner, owner) {
			return errors.Errorf("token owner at index [%d] does not match the stored token owner", i)
		}
		if in.Input.Type != auditToken.Type {
			return errors.Errorf("token type at index [%d] does not match the stored token type", i)
		}
		q, err := token.ToQuantity(in.Input.Quantity, precision)
		if err != nil {
			return errors.Wrapf(err, "invalid quantity for input at index [%d]", i)
		}
		storedQ, err := token.ToQuantity(auditToken.Quantity, precision)
		if err != nil {
			return errors.Wrapf(err, "invalid stored quantity for input at index [%d]", i)
		}
		if q.Cmp(storedQ) != 0 {
			return errors.Errorf("token quantity at index [%d] does not match the stored token quantity", i)
		}
		if len(sender.AuditInfo) == 0 {
			return errors.Errorf("sender at index [%d] has empty audit info", i)
		}
		if err := des.MatchIdentity(ctx, owner, sender.AuditInfo); err != nil {
			return errors.Wrapf(err, "sender audit info at index [%d] does not match token owner", i)
		}
	}

	return nil
}
