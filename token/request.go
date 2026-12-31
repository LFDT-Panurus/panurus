/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package token provides the Request type for building and managing token transactions.
// A Request assembles token actions (issue, transfer, redeem) and their metadata,
// handles serialization, validation, and signature collection. It supports both
// fungible and non-fungible tokens with privacy-preserving features.
package token

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/driver/sameowner"
	"github.com/LFDT-Panurus/panurus/token/token"
	"google.golang.org/protobuf/proto"
)

const (
	// TransferMetadataPrefix is the prefix for the metadata of a transfer action
	TransferMetadataPrefix = "TransferMetadataPrefix"
	// IssueMetadataPrefix is the prefix for the metadata of an issue action
	IssueMetadataPrefix = "IssueMetadataPrefix"
	// PublicMetadataPrefix is the prefix for the metadata that will be published on the ledger without further validation
	PublicMetadataPrefix = "pub."
)

// ActionMetadata models the action metadata as a map from string to byte array
type ActionMetadata = map[string][]byte

// Binder binds ephemeral identities to long-term identities for privacy-preserving transactions.
type Binder interface {
	Bind(ctx context.Context, longTerm Identity, ephemeral ...Identity) error
}

type (
	// TokensUpgradeChallenge is the challenge the issuer generates to make sure the client is not cheating
	TokensUpgradeChallenge = driver.TokensUpgradeChallenge
	// TokensUpgradeProof is the proof generated with the respect to a given challenge to prove the validity of the tokens to be upgrade
	TokensUpgradeProof = driver.TokensUpgradeProof
	// RequestAnchor models the anchor of a token request
	RequestAnchor = driver.TokenRequestAnchor
)

// RecipientData contains information about the identity of a token owner
type RecipientData = driver.RecipientData

// IssueOptions contains optional parameters for token issuance operations.
type IssueOptions struct {
	// Attributes is a container of generic options that might be driver specific
	Attributes map[string]any
}

// compileIssueOptions aggregates multiple IssueOption functions into a single IssueOptions struct.
func compileIssueOptions(opts ...IssueOption) (*IssueOptions, error) {
	txOptions := &IssueOptions{}
	for _, opt := range opts {
		if err := opt(txOptions); err != nil {
			return nil, err
		}
	}

	return txOptions, nil
}

// IssueOption is a function that modifies IssueOptions.
type IssueOption func(*IssueOptions) error

// WithIssueAttribute adds a custom attribute to an issue operation.
func WithIssueAttribute(attr string, value any) IssueOption {
	return func(o *IssueOptions) error {
		if o.Attributes == nil {
			o.Attributes = map[string]any{}
		}
		o.Attributes[attr] = value

		return nil
	}
}

// WithIssueMetadata adds metadata to an issue action (automatically prefixed).
func WithIssueMetadata(key string, value []byte) IssueOption {
	return WithIssueAttribute(IssueMetadataPrefix+key, value)
}

// TransferOptions contains optional parameters for token transfer operations.
type TransferOptions struct {
	// Attributes is a container of generic options that might be driver specific
	Attributes map[string]any
	// Selector is the custom token selector to use. If nil, the default will be used.
	Selector Selector
	// TokenIDs to transfer. If empty, the tokens will be selected.
	TokenIDs []*token.ID
	// RestRecipientIdentity is the recipient to which the transfer's leftover (change) amount is
	// assigned when the selected inputs exceed the requested output sum. If nil, the change is
	// assigned to the sender wallet's default recipient identity. Set via WithRestRecipientIdentity.
	RestRecipientIdentity *RecipientData
}

// CompileTransferOptions aggregates multiple TransferOption functions into a single TransferOptions struct.
func CompileTransferOptions(opts ...TransferOption) (*TransferOptions, error) {
	txOptions := &TransferOptions{}
	for _, opt := range opts {
		if err := opt(txOptions); err != nil {
			return nil, err
		}
	}

	return txOptions, nil
}

// TransferOption is a function that modifies TransferOptions.
type TransferOption func(*TransferOptions) error

// WithTokenSelector sets the passed token selector
func WithTokenSelector(selector Selector) TransferOption {
	return func(o *TransferOptions) error {
		o.Selector = selector

		return nil
	}
}

// WithTransferMetadata adds metadata to a transfer action (automatically prefixed).
func WithTransferMetadata(key string, value []byte) TransferOption {
	return WithTransferAttribute(TransferMetadataPrefix+key, value)
}

// WithPublicTransferMetadata adds any data to the public ledger that may be relevant to the application.
// It is also made available to the participants as part of the TransactionRecord.
// The transaction fails if the key already exists on the ledger. The value is not validated.
func WithPublicTransferMetadata(key string, value []byte) TransferOption {
	return WithTransferMetadata(PublicMetadataPrefix+key, value)
}

// WithPublicIssueMetadata adds any data to the public ledger that may be relevant to the application.
// It is also made available to the participants as part of the TransactionRecord.
// The transaction fails if the key already exists on the ledger. The value is not validated.
func WithPublicIssueMetadata(key string, value []byte) IssueOption {
	return WithIssueMetadata(PublicMetadataPrefix+key, value)
}

// WithTokenIDs sets the tokens ids to transfer
func WithTokenIDs(ids ...*token.ID) TransferOption {
	return func(o *TransferOptions) error {
		o.TokenIDs = ids

		return nil
	}
}

// WithSameOwnerSignature asks the driver to let the owner of all the inputs of the transfer sign once
// for them. If the driver does not support it, each input owner signs.
func WithSameOwnerSignature() TransferOption {
	return WithTransferAttribute(sameowner.SignatureAttribute, true)
}

// WithTransferAttribute adds a custom attribute to a transfer operation.
func WithTransferAttribute(attr string, value any) TransferOption {
	return func(o *TransferOptions) error {
		if o.Attributes == nil {
			o.Attributes = make(map[string]any)
		}
		o.Attributes[attr] = value

		return nil
	}
}

// WithRestRecipientIdentity sets the recipient data to be used to assign any rest left during a transfer operation
func WithRestRecipientIdentity(recipientData *RecipientData) TransferOption {
	return func(o *TransferOptions) error {
		o.RestRecipientIdentity = recipientData

		return nil
	}
}

// AuditRecord models the audit record returned by the audit command
// It contains the token request's anchor, inputs (with Type and Quantity), and outputs
type AuditRecord struct {
	// Anchor is used to bind the Actions to a given Transaction
	Anchor RequestAnchor
	// Inputs represent the input tokens of the transaction
	Inputs *InputStream
	// Outputs represent the output tokens of the transaction
	Outputs *OutputStream
	// Attributes are metadata which are stored on the public ledger as part of the transaction Actions.
	Attributes map[string][]byte
}

// Issue contains information about an issue operation.
// In particular, it carries the identities of the issuer and the receivers
type Issue struct {
	// Issuer is the issuer of the tokens
	Issuer Identity
	// Receivers is the list of identities of the receivers
	Receivers []Identity
	// ExtraSigners is the list of extra identities that must sign the token request to make it valid.
	// This field is to be used by the token drivers to list any additional identities that must
	// sign the token request.
	ExtraSigners []Identity
}

// Transfer contains information about a transfer operation.
// In particular, it carries the identities of the senders and the receivers
type Transfer struct {
	// Senders is the list of identities of the senders
	Senders []Identity
	// OwnerSigners, if not empty, replaces Senders as the owner identities that must sign
	OwnerSigners []Identity
	// Receivers is the list of identities of the receivers
	Receivers []Identity
	// ExtraSigners is the list of extra identities that must sign the token request to make it valid.
	// This field is to be used by the token drivers to list any additional identities that must
	// sign the token request.
	ExtraSigners []Identity
	// Issuer
	Issuer Identity
}

// ownerSigners returns the identities that must sign for the inputs.
func (t *Transfer) ownerSigners() []Identity {
	if len(t.OwnerSigners) != 0 {
		return t.OwnerSigners
	}

	return t.Senders
}

// SignerWithAction associates a signer identity with its action ID.
// This is used to preserve the action context during signature collection.
type SignerWithAction struct {
	Signer   Identity
	ActionID uint32
}

// Request aggregates token operations that must be performed atomically.
// Operations are represented in a backend agnostic way but driver specific.
type Request struct {
	// Anchor is used to bind the Actions to a given Transaction
	Anchor driver.TokenRequestAnchor
	// Actions contains the token operations.
	Actions *driver.TokenRequest
	// Metadata contains the actions' metadata used to unscramble the content of the actions, if the
	// underlying token driver requires that
	Metadata *driver.TokenRequestMetadata
	// TokenService this request refers to
	TokenService *ManagementService `json:"-"`
}

// NewRequest creates a new empty request for the given token service and anchor
func NewRequest(tokenService *ManagementService, anchor RequestAnchor) *Request {
	return &Request{
		Anchor:       anchor,
		Actions:      &driver.TokenRequest{},
		Metadata:     &driver.TokenRequestMetadata{},
		TokenService: tokenService,
	}
}

// NewRequestFromBytes creates a new request from the given anchor, and whose actions and metadata
// are unmarshalled from the given bytes
func NewRequestFromBytes(tokenService *ManagementService, anchor RequestAnchor, actions []byte, trmRaw []byte) (*Request, error) {
	tr := &driver.TokenRequest{}
	if err := tr.FromBytes(actions); err != nil {
		return nil, fmt.Errorf("failed unmarshalling token request [%d]: %w", len(actions), err)
	}
	trm := &driver.TokenRequestMetadata{}
	if len(trmRaw) != 0 {
		if err := trm.FromBytes(trmRaw); err != nil {
			return nil, fmt.Errorf("failed unmarshalling token request metadata [%d]: %w", len(trmRaw), err)
		}
	}

	return &Request{
		Anchor:       anchor,
		Actions:      tr,
		Metadata:     trm,
		TokenService: tokenService,
	}, nil
}

// NewFullRequestFromBytes creates a new request from the given byte representation
func NewFullRequestFromBytes(tokenService *ManagementService, tr []byte) (*Request, error) {
	request := NewRequest(tokenService, "")
	if err := request.FromBytes(tr); err != nil {
		return nil, fmt.Errorf("failed to unmarshal request: %w", err)
	}

	return request, nil
}

// ID returns the anchor of the request
func (r *Request) ID() RequestAnchor {
	return r.Anchor
}

// log returns the Logger of the request's management service, or a discarding one
// when the request has no management service yet.
func (r *Request) log() Logger {
	if r.TokenService == nil || r.TokenService.logger == nil {
		return noopLogger{}
	}

	return r.TokenService.logger
}

// Issue appends an issue action to the request. The action will be prepared using the provided issuer wallet.
// The action issues to the receiver a token of the passed type and quantity.
// Additional options can be passed to customize the action.
func (r *Request) Issue(ctx context.Context, wallet *IssuerWallet, receiver Identity, typ token.Type, q uint64, opts ...IssueOption) (*IssueAction, error) {
	r.log().DebugfContext(ctx, "Start issue")
	if wallet == nil {
		return nil, errors.New("wallet is nil")
	}
	if typ == "" {
		return nil, errors.New("type is empty")
	}
	if q == 0 {
		return nil, errors.New("q is zero")
	}
	maxTokenValue := r.TokenService.PublicParametersManager().PublicParameters().MaxTokenValue()
	if q > maxTokenValue {
		return nil, fmt.Errorf("q is larger than max token value [%d]", maxTokenValue)
	}

	if receiver.IsNone() {
		return nil, errors.New("all recipients should be defined")
	}

	id, err := wallet.GetIssuerIdentity(typ)
	if err != nil {
		return nil, fmt.Errorf("failed getting issuer identity for type [%s]: %w", typ, err)
	}

	opt, err := compileIssueOptions(opts...)
	if err != nil {
		return nil, fmt.Errorf("failed compiling options [%v]: %w", opts, err)
	}

	// Compute Issue
	action, metaRaw, err := r.TokenService.tms.IssueService().Issue(
		ctx,
		id,
		typ,
		[]uint64{q},
		[][]byte{receiver},
		&driver.IssueOptions{
			Attributes: opt.Attributes,
		},
	)
	if err != nil {
		return nil, err
	}

	// Append
	actionRaw, err := action.Serialize()
	if err != nil {
		return nil, err
	}
	actionID := uint32(len(r.Actions.Actions)) //nolint:gosec
	r.Actions.Actions = append(r.Actions.Actions, &driver.TypedAction{
		Type: request.ActionType_ACTION_TYPE_ISSUE,
		Raw:  actionRaw,
	})
	r.Metadata.Actions = append(r.Metadata.Actions, &driver.ActionMetadataEntry{
		ActionID:      actionID,
		IssueMetadata: metaRaw,
	})

	r.log().DebugfContext(ctx, "Done issue")

	return &IssueAction{a: action}, nil
}

// Transfer appends a transfer action to the request. The action will be prepared using the provided owner wallet.
// The action transfers tokens of the passed types to the receivers for the passed quantities.
// In other words, owners[0] will receives values[0], and so on.
// Additional options can be passed to customize the action.
func (r *Request) Transfer(ctx context.Context, wallet *OwnerWallet, typ token.Type, values []uint64, owners []Identity, opts ...TransferOption) (*TransferAction, error) {
	if slices.Contains(values, 0) {
		return nil, errors.New("value is zero")
	}
	opt, err := CompileTransferOptions(opts...)
	if err != nil {
		return nil, fmt.Errorf("failed compiling options [%v]: %w", opts, err)
	}
	tokenIDs, outputTokens, err := r.prepareTransfer(ctx, false, wallet, typ, values, owners, opt)
	if err != nil {
		return nil, fmt.Errorf("failed preparing transfer: %w", err)
	}

	r.log().DebugfContext(ctx, "Prepare Transfer Action [id:%s,ins:%d,outs:%d,attr:%d]", r.Anchor, len(tokenIDs), len(outputTokens), len(opt.Attributes))

	ts := r.TokenService.tms.TransferService()

	// Compute transfer
	transfer, transferMetadata, err := ts.Transfer(
		ctx,
		r.Anchor,
		wallet.w,
		tokenIDs,
		outputTokens,
		&driver.TransferOptions{
			Attributes: opt.Attributes,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed creating transfer action: %w", err)
	}
	if err := r.checkSingleTransferMetadataEID(ctx, transferMetadata); err != nil {
		return nil, err
	}
	if debugEnabled(r.log()) {
		// double check
		if err := ts.VerifyTransfer(ctx, transfer, transferMetadata.Outputs); err != nil {
			return nil, fmt.Errorf("failed checking generated proof: %w", err)
		}
	}

	// Append
	raw, err := transfer.Serialize()
	if err != nil {
		return nil, fmt.Errorf("failed serializing transfer action: %w", err)
	}
	actionID := uint32(len(r.Actions.Actions)) //nolint:gosec
	r.Actions.Actions = append(r.Actions.Actions, &driver.TypedAction{
		Type: request.ActionType_ACTION_TYPE_TRANSFER,
		Raw:  raw,
	})
	r.Metadata.Actions = append(r.Metadata.Actions, &driver.ActionMetadataEntry{
		ActionID:         actionID,
		TransferMetadata: transferMetadata,
	})

	return &TransferAction{TransferAction: transfer}, nil
}

// Redeem appends a redeem action to the request. The action will be prepared using the provided owner wallet.
// The action redeems tokens of the passed type for a total amount matching the passed value.
// Additional options can be passed to customize the action.
func (r *Request) Redeem(ctx context.Context, wallet *OwnerWallet, typ token.Type, value uint64, opts ...TransferOption) (*TransferAction, error) {
	opt, err := CompileTransferOptions(opts...)
	if err != nil {
		return nil, fmt.Errorf("failed compiling options [%v]: %w", opts, err)
	}
	tokenIDs, outputTokens, err := r.prepareTransfer(ctx, true, wallet, typ, []uint64{value}, []Identity{nil}, opt)
	if err != nil {
		return nil, fmt.Errorf("failed preparing transfer: %w", err)
	}

	r.log().DebugfContext(ctx, "Prepare Redeem Action [ins:%d,outs:%d]", len(tokenIDs), len(outputTokens))

	ts := r.TokenService.tms.TransferService()

	// Compute redeem, it is a transfer with owner set to nil
	transfer, transferMetadata, err := ts.Transfer(
		ctx,
		r.Anchor,
		wallet.w,
		tokenIDs,
		outputTokens,
		&driver.TransferOptions{
			Attributes: opt.Attributes,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed creating transfer action: %w", err)
	}
	if err := r.checkSingleTransferMetadataEID(ctx, transferMetadata); err != nil {
		return nil, err
	}

	if debugEnabled(r.log()) {
		// double check
		if err := ts.VerifyTransfer(ctx, transfer, transferMetadata.Outputs); err != nil {
			return nil, fmt.Errorf("failed checking generated proof: %w", err)
		}
	}

	// Append
	raw, err := transfer.Serialize()
	if err != nil {
		return nil, fmt.Errorf("failed serializing transfer action: %w", err)
	}

	actionID := uint32(len(r.Actions.Actions)) //nolint:gosec
	r.Actions.Actions = append(r.Actions.Actions, &driver.TypedAction{
		Type: request.ActionType_ACTION_TYPE_TRANSFER,
		Raw:  raw,
	})
	r.Metadata.Actions = append(r.Metadata.Actions, &driver.ActionMetadataEntry{
		ActionID:         actionID,
		TransferMetadata: transferMetadata,
	})

	return &TransferAction{transfer}, nil
}

// Upgrade performs an upgrade operation of the passed ledger tokens.
// A proof and its challenge will be used to verify that the request of upgrade is legit.
// If the proof verifies then the passed wallet will be used to issue a new amount of tokens
// matching those whose upgrade has been requested.
func (r *Request) Upgrade(
	ctx context.Context,
	wallet *IssuerWallet,
	receiver Identity,
	challenge TokensUpgradeChallenge,
	tokens []token.LedgerToken,
	proof TokensUpgradeProof,
	opts ...IssueOption,
) (*IssueAction, error) {
	if wallet == nil {
		return nil, errors.New("wallet is nil")
	}
	if len(tokens) == 0 {
		return nil, errors.New("tokens is empty")
	}

	opt, err := compileIssueOptions(opts...)
	if err != nil {
		return nil, fmt.Errorf("failed compiling options [%v]: %w", opts, err)
	}

	// Compute Issue
	action, meta, err := r.TokenService.tms.IssueService().Issue(
		ctx,
		nil,
		"",
		nil,
		[][]byte{receiver},
		&driver.IssueOptions{
			Attributes: opt.Attributes,
			TokensUpgradeRequest: &driver.TokenUpgradeRequest{
				Challenge: challenge,
				Tokens:    tokens,
				Proof:     proof,
			},
			Wallet: wallet.w,
		},
	)
	if err != nil {
		return nil, err
	}

	// Append
	raw, err := action.Serialize()
	if err != nil {
		return nil, err
	}
	actionID := uint32(len(r.Actions.Actions)) //nolint:gosec
	r.Actions.Actions = append(r.Actions.Actions, &driver.TypedAction{
		Type: request.ActionType_ACTION_TYPE_ISSUE,
		Raw:  raw,
	})
	r.Metadata.Actions = append(r.Metadata.Actions, &driver.ActionMetadataEntry{
		ActionID:      actionID,
		IssueMetadata: meta,
	})

	return &IssueAction{a: action}, nil
}

// Outputs returns all token outputs created by this request's actions.
func (r *Request) Outputs(ctx context.Context) (*OutputStream, error) {
	return r.outputs(ctx, false)
}

func (r *Request) outputs(ctx context.Context, failOnMissing bool) (*OutputStream, error) {
	tms := r.TokenService.tms
	pp := tms.PublicParamsManager().PublicParameters()
	if pp == nil {
		return nil, errors.New("public paramenters not set")
	}
	if err := checkActionMetadataCounts(r.Actions, r.Metadata); err != nil {
		return nil, err
	}

	meta, err := r.GetMetadata()
	if err != nil {
		return nil, err
	}
	var outputs []*Output
	counter := uint64(0)
	is := tms.IssueService()
	for i, issue := range r.Actions.GetIssues() {
		issueAction, issueMeta, err := issueActionWithMetadata(is, meta, i, issue)
		if err != nil {
			return nil, err
		}

		extractedOutputs, newCounter, err := r.extractIssueOutputs(ctx, i, counter, issueAction, issueMeta, failOnMissing, false)
		if err != nil {
			return nil, err
		}
		outputs = append(outputs, extractedOutputs...)
		counter = newCounter
	}

	ts := tms.TransferService()
	for i, transfer := range r.Actions.GetTransfers() {
		transferAction, transferMeta, err := transferActionWithMetadata(ctx, ts, meta, i, transfer)
		if err != nil {
			return nil, err
		}
		if len(transferAction.GetOutputs()) != len(transferMeta.Outputs) {
			return nil, fmt.Errorf("failed matching transfer action with its metadata [%d]: invalid metadata", i)
		}
		extractedOutputs, newCounter, err := r.extractTransferOutputs(ctx, i, counter, transferAction, transferMeta, failOnMissing, false)
		if err != nil {
			return nil, err
		}
		outputs = append(outputs, extractedOutputs...)
		counter = newCounter
	}

	return NewOutputStream(outputs, tms.PublicParamsManager().PublicParameters().Precision()), nil
}

// issueActionWithMetadata deserializes the i-th issue action and matches it against its metadata.
func issueActionWithMetadata(is driver.IssueService, meta *Metadata, i int, raw []byte) (driver.IssueAction, *IssueMetadata, error) {
	issueAction, err := is.DeserializeIssueAction(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("failed deserializing issue action [%d]: %w", i, err)
	}
	issueMeta, err := meta.Issue(i)
	if err != nil {
		return nil, nil, fmt.Errorf("failed getting issue metadata [%d]: %w", i, err)
	}
	if err := issueMeta.Match(&IssueAction{a: issueAction}); err != nil {
		return nil, nil, fmt.Errorf("failed matching issue action with its metadata [%d]: %w", i, err)
	}

	return issueAction, issueMeta, nil
}

// transferActionWithMetadata deserializes the i-th transfer action and matches it against its metadata,
// including binding any listed OwnerSigners to the action's resolved owner signers.
func transferActionWithMetadata(ctx context.Context, ts driver.TransferService, meta *Metadata, i int, raw []byte) (driver.TransferAction, *TransferMetadata, error) {
	transferAction, err := ts.DeserializeTransferAction(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("failed deserializing transfer action [%d]: %w", i, err)
	}
	transferMeta, err := meta.Transfer(i)
	if err != nil {
		return nil, nil, fmt.Errorf("failed getting transfer metadata [%d]: %w", i, err)
	}
	if err := transferMeta.Match(&TransferAction{transferAction}); err != nil {
		return nil, nil, fmt.Errorf("failed matching transfer action with its metadata [%d]: %w", i, err)
	}
	if len(transferMeta.OwnerSigners) != 0 {
		if err := matchTransferOwnerSigners(ctx, ts, i, transferAction, transferMeta.OwnerSigners); err != nil {
			return nil, nil, fmt.Errorf("failed matching transfer action owner signers [%d]: %w", i, err)
		}
	}

	return transferAction, transferMeta, nil
}

// matchTransferOwnerSigners verifies that the metadata's OwnerSigners exactly match the
// identities resolved from the signed transfer action by the transfer service.
func matchTransferOwnerSigners(ctx context.Context, ts driver.TransferService, i int, action driver.TransferAction, listed []driver.AuditableIdentity) error {
	resolver, ok := ts.(sameowner.OwnerSignersResolver)
	if !ok {
		return fmt.Errorf("transfer [%d] lists owner signers, but its driver does not support them", i)
	}
	expected, err := resolver.OwnerSigners(ctx, action)
	if err != nil {
		return fmt.Errorf("failed resolving owner signers of transfer [%d]: %w", i, err)
	}
	if len(listed) != len(expected) {
		return fmt.Errorf("expected [%d] owner signers for transfer [%d] but got [%d]", len(expected), i, len(listed))
	}
	for k, exp := range expected {
		if !listed[k].Identity.Equal(exp) {
			return fmt.Errorf("owner signer [%d] of transfer [%d] does not match action owner signer", k, i)
		}
	}

	return nil
}

// checkRecipient checks that a recipient of the j-th output of the i-th action matches its metadata.
func checkRecipient(i, j int, recipient Identity, metaRecipient *driver.AuditableIdentity) error {
	if metaRecipient == nil {
		return fmt.Errorf("missing recipient metadata for output [%d,%d]", i, j)
	}
	if !recipient.Equal(metaRecipient.Identity) {
		return fmt.Errorf("invalid recipient [%d,%d] [%s:%s]", i, j, recipient, metaRecipient.Identity)
	}

	return nil
}

func (r *Request) extractIssueOutputs(ctx context.Context, i int, counter uint64, issueAction driver.IssueAction, issueMeta *IssueMetadata, failOnMissing, noOutputForRecipient bool) ([]*Output, uint64, error) {
	if len(issueAction.GetOutputs()) != len(issueMeta.Outputs) {
		return nil, 0, fmt.Errorf("failed matching issue action with its metadata [%d]: invalid metadata, the number of outputs does not match", i)
	}
	// extract outputs for this action
	tms := r.TokenService.tms
	pp := tms.PublicParamsManager().PublicParameters()
	if pp == nil {
		return nil, 0, errors.New("public paramenters not set")
	}
	precision := pp.Precision()
	var outputs []*Output
	for j, output := range issueAction.GetOutputs() {
		if output == nil {
			return nil, 0, fmt.Errorf("%d^th output in issue action [%d] is nil", j, i)
		}

		raw, err := output.Serialize()
		if err != nil {
			return nil, 0, fmt.Errorf("failed deserializing issue action output [%d,%d]: %w", i, j, err)
		}

		// is the j-th meta present? It might have been filtered out
		if issueMeta.IsOutputAbsent(j) {
			r.log().Debugf("Issue Action Output [%d,%d] is absent", i, j)
			if failOnMissing {
				return nil, 0, fmt.Errorf("missing token info for output [%d,%d]", i, j)
			}
			// // check the recipients anyway
			// recipients, err := tms.TokensService().Recipients(raw)
			// if err != nil {
			// 	return nil, 0, fmt.Errorf("failed getting recipients [%d,%d]: %w", i, j, err)
			// }
			// for k, recipient := range recipients {
			// 	metaRecipient := issueMeta.Outputs[j].RecipientAt(k)
			// 	if metaRecipient == nil {
			// 		return nil, 0, fmt.Errorf("missing recipient metadata for output [%d,%d]", i, j)
			// 	}
			// 	if !recipient.Equal(metaRecipient.Identity) {
			// 		return nil, 0, fmt.Errorf("invalid recipient [%d,%d] [%s:%s]", i, j, recipient, metaRecipient.Identity)
			// 	}
			// }
			counter++

			continue
		}

		// is the j-th meta present? Yes
		extracted, err := r.issueOutputsAt(ctx, i, j, counter, raw, issueAction, issueMeta.Outputs[j], precision, noOutputForRecipient)
		if err != nil {
			return nil, 0, err
		}
		outputs = append(outputs, extracted...)
		counter++
	}

	return outputs, counter, nil
}

// issueOutputsAt returns the outputs for the j-th output of the i-th issue action: one per recipient,
// or a single one owned by the token owner if noOutputForRecipient is set.
func (r *Request) issueOutputsAt(ctx context.Context, i, j int, index uint64, raw []byte, issueAction driver.IssueAction, outMeta *driver.IssueOutputMetadata, precision uint64, noOutputForRecipient bool) ([]*Output, error) {
	tms := r.TokenService.tms
	tok, issuer, recipients, format, err := tms.TokensService().Deobfuscate(ctx, raw, outMeta.OutputMetadata)
	if err != nil {
		return nil, fmt.Errorf("failed getting issue action output in the clear [%d,%d]: %w", i, j, err)
	}
	if !issuer.Equal(issueAction.GetIssuer()) {
		return nil, fmt.Errorf("invalid issuer [%d,%d]", i, j)
	}
	if len(recipients) == 0 {
		return nil, fmt.Errorf("missing recipients [%d,%d]", i, j)
	}
	q, err := token.ToQuantity(tok.Quantity, precision)
	if err != nil {
		return nil, fmt.Errorf("failed getting quantity [%d,%d]: %w", i, j, err)
	}
	base := Output{
		Token:                *tok,
		ActionType:           request.ActionType_ACTION_TYPE_ISSUE,
		ActionIndex:          i,
		Index:                index,
		Owner:                tok.Owner,
		Type:                 tok.Type,
		Quantity:             q,
		Issuer:               issuer,
		LedgerOutput:         raw,
		LedgerOutputFormat:   format,
		LedgerOutputMetadata: outMeta.OutputMetadata,
	}
	if noOutputForRecipient {
		return []*Output{&base}, nil
	}

	deserializer := tms.Deserializer()
	outputs := make([]*Output, 0, len(recipients))
	for k, recipient := range recipients {
		metaRecipient := outMeta.RecipientAt(k)
		if err := checkRecipient(i, j, recipient, metaRecipient); err != nil {
			return nil, err
		}
		if deserializer != nil {
			if err := deserializer.MatchIdentity(ctx, recipient, metaRecipient.AuditInfo); err != nil {
				return nil, fmt.Errorf("recipient audit info does not match identity [%d,%d]: %w", i, j, err)
			}
		}
		eID, rID, err := tms.WalletService().GetEIDAndRH(ctx, recipient, metaRecipient.AuditInfo)
		if err != nil {
			return nil, fmt.Errorf("failed getting enrollment id and revocation handle [%d,%d]: %w", i, j, err)
		}

		out := base
		out.Owner = recipient
		out.OwnerAuditInfo = metaRecipient.AuditInfo
		out.EnrollmentID = eID
		out.RevocationHandler = rID
		outputs = append(outputs, &out)
	}

	return outputs, nil
}

func (r *Request) extractTransferOutputs(ctx context.Context, i int, counter uint64, transferAction driver.TransferAction, transferMeta *TransferMetadata, failOnMissing, noOutputForRecipient bool) ([]*Output, uint64, error) {
	tms := r.TokenService.tms
	if tms.PublicParamsManager() == nil || tms.PublicParamsManager().PublicParameters() == nil {
		return nil, 0, errors.New("can't get inputs: invalid token service in request")
	}
	precision := tms.PublicParamsManager().PublicParameters().Precision()
	var outputs []*Output
	recipientCounter := 0
	for j, output := range transferAction.GetOutputs() {
		if output == nil {
			return nil, 0, fmt.Errorf("%d^th output in transfer action [%d] is nil", j, i)
		}
		ledgerOutput, err := output.Serialize()
		if err != nil {
			return nil, 0, fmt.Errorf("failed deserializing transfer action output [%d,%d]: %w", i, j, err)
		}
		// is the j-th meta present? It might have been filtered out
		if transferMeta.IsOutputAbsent(j) || len(transferMeta.Outputs[j].OutputMetadata) == 0 {
			r.log().Debugf("Transfer Action Output [%d,%d] is absent", i, j)
			if failOnMissing {
				return nil, 0, fmt.Errorf("missing token info for output [%d,%d]", i, j)
			}
			// check the recipients anyway
			// recipients, err := tms.TokensService().Recipients(ledgerOutput)
			// if err != nil {
			// 	return nil, 0, fmt.Errorf("failed getting recipients [%d,%d]: %w", i, j, err)
			// }
			// for k, recipient := range recipients {
			// 	metaRecipient := transferMeta.Outputs[j].RecipientAt(k)
			// 	if metaRecipient == nil {
			// 		return nil, 0, fmt.Errorf("missing recipient metadata for output [%d,%d]", i, j)
			// 	}
			// 	if !recipient.Equal(metaRecipient.Identity) {
			// 		return nil, 0, fmt.Errorf("invalid recipient [%d,%d] [%s:%s]", i, j, recipient, metaRecipient.Identity)
			// 	}
			// }
			counter++

			continue
		}
		// is the j-th meta present? Yes
		extracted, err := r.transferOutputsAt(ctx, i, j, counter, recipientCounter, output, ledgerOutput, transferAction, transferMeta.Outputs[j], precision, noOutputForRecipient)
		if err != nil {
			return nil, 0, err
		}
		outputs = append(outputs, extracted...)
		// recipientCounter is only read when outputs are extracted per recipient,
		// in which case there is one extracted output per recipient.
		recipientCounter += len(extracted)
		counter++
	}

	return outputs, counter, nil
}

// transferOutputsAt returns the outputs for the j-th output of the i-th transfer action: one per recipient,
// or a single one owned by the token owner if noOutputForRecipient is set.
// recipientIndex is the number of recipient outputs already extracted from the action.
func (r *Request) transferOutputsAt(
	ctx context.Context,
	i, j int,
	index uint64,
	recipientIndex int,
	output driver.Output,
	ledgerOutput []byte,
	transferAction driver.TransferAction,
	outMeta *driver.TransferOutputMetadata,
	precision uint64,
	noOutputForRecipient bool,
) ([]*Output, error) {
	tok, issuer, recipients, ledgerOutputFormat, err := r.TokenService.tms.TokensService().Deobfuscate(ctx, ledgerOutput, outMeta.OutputMetadata)
	if err != nil {
		return nil, fmt.Errorf("failed getting transfer action output in the clear [%d,%d]: %w", i, j, err)
	}
	// For a redeem output (empty owner), the per-output metadata does not carry the
	// issuer identity: it is only available at the transfer action level. Recover it
	// so that downstream processing can attribute the redeem to its issuer.
	if len(tok.Owner) == 0 && issuer.IsNone() {
		issuer = transferAction.GetIssuer()
	}
	if len(recipients) == 0 {
		// Add an empty recipient
		recipients = append(recipients, Identity{})
	}
	if len(issuer) == 0 && output.IsRedeem() {
		issuer = transferAction.GetIssuer()
	}

	q, err := token.ToQuantity(tok.Quantity, precision)
	if err != nil {
		return nil, fmt.Errorf("failed getting quantity [%d,%d]: %w", i, j, err)
	}
	base := Output{
		Token:                *tok,
		ActionType:           request.ActionType_ACTION_TYPE_TRANSFER,
		ActionIndex:          i,
		Index:                index,
		Type:                 tok.Type,
		Quantity:             q,
		LedgerOutputFormat:   ledgerOutputFormat,
		LedgerOutputMetadata: outMeta.OutputMetadata,
		Issuer:               issuer,
	}
	if noOutputForRecipient {
		return transferOwnerOutput(i, j, base, ledgerOutput, recipients, outMeta)
	}

	return r.transferRecipientOutputs(ctx, i, j, recipientIndex, base, ledgerOutput, recipients, outMeta)
}

// transferOwnerOutput returns a single output owned by the token owner, after checking the recipients against their metadata.
// Enrollment ID and revocation handle are not available here.
func transferOwnerOutput(i, j int, base Output, ledgerOutput []byte, recipients []Identity, outMeta *driver.TransferOutputMetadata) ([]*Output, error) {
	for k, recipient := range recipients {
		if err := checkRecipient(i, j, recipient, outMeta.RecipientAt(k)); err != nil {
			return nil, err
		}
	}
	base.Owner = base.Token.Owner
	base.OwnerAuditInfo = outMeta.OutputAuditInfo
	base.LedgerOutput = ledgerOutput

	return []*Output{&base}, nil
}

// transferRecipientOutputs returns one output per recipient. Redeem outputs (empty owner) carry
// neither the ledger output nor the owner's audit info, enrollment ID, and revocation handle.
func (r *Request) transferRecipientOutputs(ctx context.Context, i, j, recipientIndex int, base Output, ledgerOutput []byte, recipients []Identity, outMeta *driver.TransferOutputMetadata) ([]*Output, error) {
	deserializer := r.TokenService.tms.Deserializer()
	outputs := make([]*Output, 0, len(recipients))
	for k, recipient := range recipients {
		metaRecipient := outMeta.RecipientAt(k)
		if err := checkRecipient(i, j, recipient, metaRecipient); err != nil {
			return nil, err
		}
		out := base
		out.Owner = recipient
		if len(base.Token.Owner) != 0 {
			if deserializer != nil {
				if err := deserializer.MatchIdentity(ctx, recipient, metaRecipient.AuditInfo); err != nil {
					return nil, fmt.Errorf("recipient audit info does not match identity [%d,%d]: %w", i, recipientIndex+k, err)
				}
			}
			eID, rID, err := r.TokenService.tms.WalletService().GetEIDAndRH(ctx, recipient, metaRecipient.AuditInfo)
			if err != nil {
				return nil, fmt.Errorf("failed getting enrollment id and revocation handle [%d,%d]: %w", i, recipientIndex+k, err)
			}
			out.OwnerAuditInfo = metaRecipient.AuditInfo
			out.EnrollmentID = eID
			out.RevocationHandler = rID
			out.LedgerOutput = ledgerOutput
		}
		r.log().Debugf("Transfer Action Output [%d,%d][%s:%d] is present, extract [%s]", i, j, r.Anchor, base.Index, Hashable(ledgerOutput))
		outputs = append(outputs, &out)
	}

	return outputs, nil
}

// Inputs returns all token inputs consumed by this request's transfer actions.
// It fails if any transfer action omits input sender metadata (or omits input token ID
// metadata on a non-graph-hiding action) so that callers (such as co-owner spend checks)
// never silently miss an input or receive a nil token ID.
// Note: Type and Quantity are not included (use AuditRecord for full details).
func (r *Request) Inputs(ctx context.Context) (*InputStream, error) {
	return r.inputs(ctx, true)
}

func (r *Request) inputs(ctx context.Context, failOnMissing bool) (*InputStream, error) {
	tms := r.TokenService.tms
	if tms.PublicParamsManager() == nil || tms.PublicParamsManager().PublicParameters() == nil {
		return nil, errors.New("can't get inputs: invalid token service in request")
	}
	if err := checkActionMetadataCounts(r.Actions, r.Metadata); err != nil {
		return nil, err
	}
	meta, err := r.GetMetadata()
	if err != nil {
		return nil, err
	}
	var inputs []*Input
	ts := tms.TransferService()
	for i, transfer := range r.Actions.GetTransfers() {
		transferAction, transferMeta, err := transferActionWithMetadata(ctx, ts, meta, i, transfer)
		if err != nil {
			return nil, err
		}

		// we might not have TokenIDs if they have been filtered
		if len(transferMeta.Inputs) == 0 && failOnMissing {
			return nil, fmt.Errorf("missing token ids for transfer [%d]", i)
		}

		extractedInputs, err := r.extractTransferInputs(ctx, i, transferAction, transferMeta, failOnMissing)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, extractedInputs...)
	}

	return NewInputStream(r.TokenService.Vault().NewQueryEngine(), inputs, tms.PublicParamsManager().PublicParameters().Precision()), nil
}

func checkActionMetadataCounts(actions *driver.TokenRequest, meta *driver.TokenRequestMetadata) error {
	if actions == nil {
		return errors.New("invalid actions in request")
	}
	if meta == nil {
		return errors.New("invalid metadata in request")
	}
	if meta.NumIssues() != actions.NumIssues() {
		return fmt.Errorf("issue metadata count [%d] does not match issue actions count [%d]", meta.NumIssues(), actions.NumIssues())
	}
	if meta.NumTransfers() != actions.NumTransfers() {
		return fmt.Errorf("transfer metadata count [%d] does not match transfer actions count [%d]", meta.NumTransfers(), actions.NumTransfers())
	}
	if len(meta.Actions) != len(actions.Actions) {
		return fmt.Errorf("action metadata count [%d] does not match actions count [%d]", len(meta.Actions), len(actions.Actions))
	}
	for i := range actions.Actions {
		act, md := actions.Actions[i], meta.Actions[i]
		if act == nil {
			return fmt.Errorf("action at index [%d] is nil", i)
		}
		if md == nil {
			return fmt.Errorf("action metadata at index [%d] is nil", i)
		}
		switch act.Type {
		case request.ActionType_ACTION_TYPE_ISSUE:
			if md.IssueMetadata == nil || md.TransferMetadata != nil {
				return fmt.Errorf("action metadata at index [%d] does not match issue action", i)
			}
		case request.ActionType_ACTION_TYPE_TRANSFER:
			if md.TransferMetadata == nil || md.IssueMetadata != nil {
				return fmt.Errorf("action metadata at index [%d] does not match transfer action", i)
			}
		default:
			return fmt.Errorf("unsupported action type [%v] at index [%d]", act.Type, i)
		}
	}

	return nil
}

func (r *Request) extractIssueInputs(actionIndex int, action driver.IssueAction, metadata *IssueMetadata, failOnMissing bool) ([]*Input, error) {
	var inputs []*Input
	for j, input := range metadata.Inputs {
		// A nil entry carries no token ID, like a filtered copy.
		var id *token.ID
		if input != nil {
			id = input.TokenID
		}
		if failOnMissing && !action.IsGraphHiding() && id == nil {
			return nil, fmt.Errorf("missing input token ID metadata for issue [%d,%d]", actionIndex, j)
		}
		inputs = append(inputs, NewInput(request.ActionType_ACTION_TYPE_ISSUE, actionIndex, j, id))
	}

	return inputs, nil
}

func (r *Request) extractTransferInputs(ctx context.Context, actionIndex int, action driver.TransferAction, metadata *TransferMetadata, failOnMissing bool) ([]*Input, error) {
	tms := r.TokenService.tms
	deserializer := tms.Deserializer()

	// For same-owner-signed transfers, OwnerSigners[0] carries the spend-bound audit info
	// matched against the combined spend signature in AuditorCheck. Resolve its EID/RH once
	// so every input's attribution stays consistent with the spend-bound revocation handle.
	var sameOwnerEID, sameOwnerRH string
	var hasSameOwnerAudit bool
	if sa, ok := action.(sameowner.SignedAction); ok && sa.IsSameOwnerSigned() &&
		len(metadata.OwnerSigners) > 0 && len(metadata.OwnerSigners[0].AuditInfo) > 0 {
		if deserializer != nil {
			if err := deserializer.MatchIdentity(ctx, metadata.OwnerSigners[0].Identity, metadata.OwnerSigners[0].AuditInfo); err != nil {
				return nil, fmt.Errorf("same-owner signer audit info does not match identity [%d]: %w", actionIndex, err)
			}
		}
		var err error
		sameOwnerEID, sameOwnerRH, err = tms.WalletService().GetEIDAndRH(ctx, metadata.OwnerSigners[0].Identity, metadata.OwnerSigners[0].AuditInfo)
		if err != nil {
			return nil, fmt.Errorf("failed getting enrollment id and revocation handle from same-owner signer [%d]: %w", actionIndex, err)
		}
		hasSameOwnerAudit = true
	}

	var inputs []*Input
	for j, input := range metadata.Inputs {
		// Input senders may be absent on a filtered copy.
		if metadata.IsInputAbsent(j) {
			if failOnMissing {
				return nil, fmt.Errorf("missing input sender metadata for transfer [%d,%d]", actionIndex, j)
			}

			continue
		}
		tokenID := metadata.TokenIDAt(j)
		if failOnMissing && !action.IsGraphHiding() && tokenID == nil {
			return nil, fmt.Errorf("missing input token ID metadata for transfer [%d,%d]", actionIndex, j)
		}

		for _, sender := range input.Senders {
			if sender == nil {
				return nil, fmt.Errorf("nil input sender metadata for transfer [%d,%d]", actionIndex, j)
			}
			if deserializer != nil {
				if err := deserializer.MatchIdentity(ctx, sender.Identity, sender.AuditInfo); err != nil {
					return nil, fmt.Errorf("sender audit info does not match identity [%d,%d]: %w", actionIndex, j, err)
				}
			}
			eID, rID, err := tms.WalletService().GetEIDAndRH(ctx, sender.Identity, sender.AuditInfo)
			if err != nil {
				return nil, fmt.Errorf("failed getting enrollment id and revocation handle [%d,%d]: %w", actionIndex, j, err)
			}

			effectiveAuditInfo := sender.AuditInfo
			if len(input.SpendAuditInfo) > 0 {
				if deserializer != nil {
					if err := deserializer.MatchIdentity(ctx, sender.Identity, input.SpendAuditInfo); err != nil {
						return nil, fmt.Errorf("spend audit info does not match identity [%d,%d]: %w", actionIndex, j, err)
					}
				}
				spendEID, spendRH, err := tms.WalletService().GetEIDAndRH(ctx, sender.Identity, input.SpendAuditInfo)
				if err != nil {
					return nil, fmt.Errorf("failed getting enrollment id and revocation handle from spend audit info [%d,%d]: %w", actionIndex, j, err)
				}
				if spendEID != eID {
					return nil, fmt.Errorf("spend audit info enrollment id [%s] does not match sender enrollment id [%s] for transfer [%d,%d]", spendEID, eID, actionIndex, j)
				}
				effectiveAuditInfo = input.SpendAuditInfo
				eID = spendEID
				rID = spendRH
			}

			if hasSameOwnerAudit {
				if sameOwnerEID != "" && eID != "" && sameOwnerEID != eID {
					return nil, fmt.Errorf("same-owner signer enrollment id [%s] does not match input sender enrollment id [%s] for transfer [%d,%d]", sameOwnerEID, eID, actionIndex, j)
				}
				if len(input.SpendAuditInfo) > 0 && sameOwnerRH != "" && rID != "" && sameOwnerRH != rID {
					return nil, fmt.Errorf("same-owner signer revocation handle [%s] does not match input spend revocation handle [%s] for transfer [%d,%d]", sameOwnerRH, rID, actionIndex, j)
				}
				if sameOwnerRH != "" {
					rID = sameOwnerRH
				}
			}

			in := NewInput(request.ActionType_ACTION_TYPE_TRANSFER, actionIndex, j, tokenID)
			in.Owner = sender.Identity
			in.OwnerAuditInfo = effectiveAuditInfo
			in.EnrollmentID = eID
			in.RevocationHandler = rID
			inputs = append(inputs, in)
		}
	}

	return inputs, nil
}

// InputsAndOutputs returns both inputs and outputs along with action metadata.
// It silently skips inputs and outputs whose metadata is absent (for filtered copies);
// do NOT use it for pre-endorsement authorization checks — use Request.Inputs or AuditRecord instead.
func (r *Request) InputsAndOutputs(ctx context.Context) (*InputStream, *OutputStream, map[string][]byte, error) {
	return r.inputsAndOutputs(ctx, false, false, false)
}

// InputsAndOutputsNoRecipients returns inputs and outputs without recipient identity information.
// Like InputsAndOutputs, it silently skips absent metadata for filtered copies.
func (r *Request) InputsAndOutputsNoRecipients(ctx context.Context) (*InputStream, *OutputStream, error) {
	is, os, _, err := r.inputsAndOutputs(ctx, false, false, true)

	return is, os, err
}

func (r *Request) inputsAndOutputs(ctx context.Context, failOnMissing, verifyActions, noOutputForRecipient bool) (*InputStream, *OutputStream, ActionMetadata, error) {
	tms := r.TokenService.tms
	if tms.PublicParamsManager() == nil || tms.PublicParamsManager().PublicParameters() == nil {
		return nil, nil, nil, errors.New("can't get inputs: invalid token service in request")
	}
	if err := checkActionMetadataCounts(r.Actions, r.Metadata); err != nil {
		return nil, nil, nil, err
	}
	meta, err := r.GetMetadata()
	if err != nil {
		return nil, nil, nil, err
	}
	c := &ioCollector{
		failOnMissing:        failOnMissing,
		verifyActions:        verifyActions,
		noOutputForRecipient: noOutputForRecipient,
		attributes:           map[string][]byte{},
	}

	issueService := tms.IssueService()
	for i, issue := range r.Actions.GetIssues() {
		if err := r.collectIssue(ctx, c, issueService, meta, i, issue); err != nil {
			return nil, nil, nil, err
		}
	}

	ts := tms.TransferService()
	for i, transfer := range r.Actions.GetTransfers() {
		if err := r.collectTransfer(ctx, c, ts, meta, i, transfer); err != nil {
			return nil, nil, nil, err
		}
	}

	precision := tms.PublicParamsManager().PublicParameters().Precision()
	inputStream := NewInputStream(r.TokenService.Vault().NewQueryEngine(), c.inputs, precision)
	os := NewOutputStream(c.outputs, precision)

	return inputStream, os, c.attributes, nil
}

// ioCollector accumulates the inputs, outputs, and action attributes of a request, action by action.
type ioCollector struct {
	failOnMissing        bool
	verifyActions        bool
	noOutputForRecipient bool

	inputs     []*Input
	outputs    []*Output
	attributes map[string][]byte
	// counter is the absolute index of the next output in the request
	counter uint64
}

// collectIssue adds the inputs, outputs, and attributes of the i-th issue action to c.
func (r *Request) collectIssue(ctx context.Context, c *ioCollector, is driver.IssueService, meta *Metadata, i int, raw []byte) error {
	issueAction, issueMeta, err := issueActionWithMetadata(is, meta, i, raw)
	if err != nil {
		return err
	}
	maps.Copy(c.attributes, issueAction.GetMetadata())

	if c.verifyActions {
		if err := is.VerifyIssue(ctx, issueAction, issueMeta.Outputs); err != nil {
			return fmt.Errorf("failed verifying issue action: %w", err)
		}
	}

	extractedInputs, err := r.extractIssueInputs(i, issueAction, issueMeta, c.failOnMissing)
	if err != nil {
		return err
	}
	c.inputs = append(c.inputs, extractedInputs...)

	extractedOutputs, newCounter, err := r.extractIssueOutputs(ctx, i, c.counter, issueAction, issueMeta, c.failOnMissing, c.noOutputForRecipient)
	if err != nil {
		return err
	}
	c.outputs = append(c.outputs, extractedOutputs...)
	c.counter = newCounter

	return nil
}

// collectTransfer adds the inputs, outputs, and attributes of the i-th transfer action to c.
func (r *Request) collectTransfer(ctx context.Context, c *ioCollector, ts driver.TransferService, meta *Metadata, i int, raw []byte) error {
	transferAction, transferMeta, err := transferActionWithMetadata(ctx, ts, meta, i, raw)
	if err != nil {
		return err
	}
	maps.Copy(c.attributes, transferAction.GetMetadata())

	if c.verifyActions {
		if err := ts.VerifyTransfer(ctx, transferAction, transferMeta.Outputs); err != nil {
			return fmt.Errorf("failed verifying transfer action: %w", err)
		}
	}

	// we might not have TokenIDs if they have been filtered
	if len(transferMeta.Inputs) == 0 && c.failOnMissing {
		return fmt.Errorf("missing token ids for transfer [%d]", i)
	}

	extractedInputs, err := r.extractTransferInputs(ctx, i, transferAction, transferMeta, c.failOnMissing)
	if err != nil {
		return err
	}
	c.inputs = append(c.inputs, extractedInputs...)

	extractedOutputs, newCounter, err := r.extractTransferOutputs(ctx, i, c.counter, transferAction, transferMeta, c.failOnMissing, c.noOutputForRecipient)
	if err != nil {
		return err
	}
	c.outputs = append(c.outputs, extractedOutputs...)
	c.counter = newCounter

	return nil
}

// IsValid validates the request structure and verifies all actions.
func (r *Request) IsValid(ctx context.Context) error {
	// check request fields
	if r.TokenService == nil {
		return errors.New("invalid token service in request")
	}
	if r.Actions == nil {
		return errors.New("invalid actions in request")
	}
	if r.Metadata == nil {
		return errors.New("invalid metadata in request")
	}

	// check inputs, outputs, and verify actions
	if _, _, _, err := r.inputsAndOutputs(ctx, false, true, false); err != nil {
		return fmt.Errorf("failed verifying inputs and outputs: %w", err)
	}

	return nil
}

// MarshalToAudit serializes the request for auditor signatures (excludes metadata).
func (r *Request) MarshalToAudit() ([]byte, error) {
	if r.Actions == nil {
		return nil, fmt.Errorf("failed to marshal request in tx [%s] for audit", r.Anchor)
	}

	return r.Actions.MarshalToMessageToSign([]byte(r.Anchor))
}

// MarshalToSign serializes the request for participant signatures.
func (r *Request) MarshalToSign() ([]byte, error) {
	if r.Actions == nil {
		return nil, fmt.Errorf("failed to marshal request in tx [%s] for signing", r.Anchor)
	}

	return r.Actions.MarshalToMessageToSign([]byte(r.Anchor))
}

// RequestToBytes serializes only the actions (excludes metadata and anchor).
func (r *Request) RequestToBytes() ([]byte, error) {
	if r.Actions == nil {
		return nil, fmt.Errorf("failed to marshal request in tx [%s]", r.Anchor)
	}

	return r.Actions.Bytes()
}

// Bytes serializes the complete request (anchor, actions, and metadata).
func (r *Request) Bytes() ([]byte, error) {
	requestProto, err := r.Actions.ToProtos()
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request in tx [%s]: %w", r.Anchor, err)
	}
	metadataProto, err := r.Metadata.ToProtos()
	if err != nil {
		return nil, fmt.Errorf("failed to marshal metadata in tx [%s]: %w", r.Anchor, err)
	}
	requestWithMetadata := &request.TokenRequestWithMetadata{
		Version:  driver.ProtocolV1,
		Anchor:   string(r.Anchor),
		Request:  requestProto,
		Metadata: metadataProto,
	}

	return proto.Marshal(requestWithMetadata)
}

// FromBytes deserializes a request from bytes, replacing current content.
func (r *Request) FromBytes(raw []byte) error {
	requestWithMetadata := &request.TokenRequestWithMetadata{}
	if err := proto.Unmarshal(raw, requestWithMetadata); err != nil {
		return fmt.Errorf("failed unmarshaling request: %w", err)
	}
	// assert version
	if requestWithMetadata.Version != driver.ProtocolV1 {
		return fmt.Errorf("invalid token request with metadata version, expected [%d], got [%d]", driver.ProtocolV1, requestWithMetadata.Version)
	}

	r.Anchor = RequestAnchor(requestWithMetadata.Anchor)
	if requestWithMetadata.Request != nil {
		if err := r.Actions.FromProtos(requestWithMetadata.Request); err != nil {
			return fmt.Errorf("failed unmarshalling actions: %w", err)
		}
	}
	if requestWithMetadata.Metadata != nil {
		if err := r.Metadata.FromProtos(requestWithMetadata.Metadata); err != nil {
			return fmt.Errorf("failed unmarshalling metadata: %w", err)
		}
	}

	return nil
}

// AddAuditorSignature appends an auditor's signature to the request.
func (r *Request) AddAuditorSignature(identity Identity, sigma []byte) {
	r.Actions.Signatures = append(r.Actions.Signatures, &driver.RequestSignature{
		Auditor: &driver.AuditorSignature{
			Identity:  identity,
			Signature: sigma,
		},
	})
}

// AppendSignatures appends the action signatures for all issue and transfer
// signers from sigmas, keyed by signer unique ID. Signatures already attached
// to the request, e.g. via AddAuditorSignature, are left in place. Returns
// true if every signer has a signature in sigmas.
func (r *Request) AppendSignatures(sigmas map[string][]byte) bool {
	issueSignersWithActions := r.IssueSignersWithActions()
	transferSignersWithActions := r.TransferSignersWithActions()

	// Combine all signers with their action IDs
	allSignersWithActions := append(issueSignersWithActions, transferSignersWithActions...)

	signatures := make([]*driver.RequestSignature, 0, len(allSignersWithActions))
	all := true

	for i, signerWithAction := range allSignersWithActions {
		signature := &driver.RequestSignature{
			Action: &driver.ActionSignature{
				ActionID: signerWithAction.ActionID,
			},
		}
		if sigma, ok := sigmas[signerWithAction.Signer.UniqueID()]; ok {
			signature.Action.Signature = sigma
			r.log().Debugf("signature [%d] for signer [%s] with actionID [%d] is [%s]",
				i, signerWithAction.Signer, signerWithAction.ActionID, Hashable(sigma))
		} else {
			all = false
			r.log().Debugf("signature [%d] for signer [%s] with actionID [%d] not found",
				i, signerWithAction.Signer, signerWithAction.ActionID)
		}
		signatures = append(signatures, signature)
	}

	r.Actions.Signatures = append(r.Actions.Signatures, signatures...)

	return all
}

// AppendSpendAuditInfo attaches per-input spend-time audit information keyed by
// sender identity UniqueID to matching TransferInputMetadata entries and to
// matching same-owner TransferMetadata.OwnerSigners entries.
func (r *Request) AppendSpendAuditInfo(spendAuditInfos map[string][]byte) {
	if r == nil || r.Metadata == nil || len(spendAuditInfos) == 0 {
		return
	}
	for _, entry := range r.Metadata.Actions {
		if entry == nil || entry.TransferMetadata == nil {
			continue
		}
		for _, in := range entry.TransferMetadata.Inputs {
			if in == nil || len(in.Senders) == 0 || in.Senders[0] == nil {
				continue
			}
			if ai, ok := spendAuditInfos[in.Senders[0].Identity.UniqueID()]; ok && len(ai) > 0 {
				in.SpendAuditInfo = ai
			}
		}
		for k := range entry.TransferMetadata.OwnerSigners {
			if ai, ok := spendAuditInfos[entry.TransferMetadata.OwnerSigners[k].Identity.UniqueID()]; ok && len(ai) > 0 {
				entry.TransferMetadata.OwnerSigners[k].AuditInfo = ai
			}
		}
	}
}

// OwnerSignerAuditInfo returns the audit info of the passed owner signer, if a transfer of the
// request lists it in its owner signers. The transfer service must confirm, from the transfer
// action alone, that id signs for the inputs of that action: the metadata may come from another
// party. It returns nil if no transfer lists id. A transfer without metadata does not list id.
func (r *Request) OwnerSignerAuditInfo(ctx context.Context, id Identity) ([]byte, error) {
	if r == nil || r.Metadata == nil || r.Actions == nil {
		return nil, nil
	}
	for i, raw := range r.Actions.GetTransfers() {
		transferMeta, err := r.Metadata.GetTransferMetadata(i)
		if err != nil {
			// no metadata for this action: it does not describe id, so the caller falls back
			// to its usual way of finding the signer
			continue
		}
		idx := slices.IndexFunc(transferMeta.OwnerSigners, func(s driver.AuditableIdentity) bool { return s.Identity.Equal(id) })
		if idx < 0 {
			continue
		}
		if err := r.checkOwnerSigner(ctx, i, raw, id); err != nil {
			return nil, err
		}

		return transferMeta.OwnerSigners[idx].AuditInfo, nil
	}

	return nil, nil
}

// checkOwnerSigner checks that id is one of the owner signers of the i-th transfer action raw,
// as its transfer service computes them.
func (r *Request) checkOwnerSigner(ctx context.Context, i int, raw []byte, id Identity) error {
	if r.TokenService == nil || r.TokenService.tms == nil {
		return errors.New("cannot check owner signers: invalid token service in request")
	}
	ts := r.TokenService.tms.TransferService()
	resolver, ok := ts.(sameowner.OwnerSignersResolver)
	if !ok {
		return fmt.Errorf("transfer [%d] lists owner signers, but its driver does not support them", i)
	}
	action, err := ts.DeserializeTransferAction(raw)
	if err != nil {
		return fmt.Errorf("failed deserializing transfer action [%d]"+": %w", i, err)
	}
	expected, err := resolver.OwnerSigners(ctx, action)
	if err != nil {
		return fmt.Errorf("failed resolving owner signers of transfer [%d]"+": %w", i, err)
	}
	if !slices.ContainsFunc(expected, id.Equal) {
		return fmt.Errorf("owner signer [%s] does not sign for the inputs of transfer [%d]", id, i)
	}

	return nil
}

// TransferSigners returns all identities that must sign transfer actions.
func (r *Request) TransferSigners() []Identity {
	signers := make([]Identity, 0)
	for _, transfer := range r.Transfers() {
		signers = append(signers, transfer.ownerSigners()...)
		if transfer.Issuer != nil { // add also the identity of the issuer, if specified
			signers = append(signers, transfer.Issuer)
		}
		signers = append(signers, transfer.ExtraSigners...)
	}

	return signers
}

// IssueSigners returns all identities that must sign issue actions.
func (r *Request) IssueSigners() []Identity {
	signers := make([]Identity, 0)
	for _, issue := range r.Issues() {
		signers = append(signers, issue.Issuer)
		signers = append(signers, issue.ExtraSigners...)
	}

	return signers
}

// IssueSignersWithActions returns all identities that must sign issue actions along with their action IDs.
// This preserves the action context needed for correct ActionSignature construction.
func (r *Request) IssueSignersWithActions() []SignerWithAction {
	signers := make([]SignerWithAction, 0)
	issues := r.Issues()
	issueIndex := 0

	for _, action := range r.Metadata.Actions {
		if action.IssueMetadata != nil {
			if issueIndex >= len(issues) {
				break
			}
			issue := issues[issueIndex]
			issueIndex++

			// Add issuer
			signers = append(signers, SignerWithAction{
				Signer:   issue.Issuer,
				ActionID: action.ActionID,
			})

			// Add extra signers
			for _, extraSigner := range issue.ExtraSigners {
				signers = append(signers, SignerWithAction{
					Signer:   extraSigner,
					ActionID: action.ActionID,
				})
			}
		}
	}

	return signers
}

// TransferSignersWithActions returns all identities that must sign transfer actions along with their action IDs.
// This preserves the action context needed for correct ActionSignature construction.
func (r *Request) TransferSignersWithActions() []SignerWithAction {
	signers := make([]SignerWithAction, 0)
	transfers := r.Transfers()
	transferIndex := 0

	for _, action := range r.Metadata.Actions {
		if action.TransferMetadata != nil {
			if transferIndex >= len(transfers) {
				break
			}
			transfer := transfers[transferIndex]
			transferIndex++

			// Add senders
			for _, sender := range transfer.ownerSigners() {
				signers = append(signers, SignerWithAction{
					Signer:   sender,
					ActionID: action.ActionID,
				})
			}

			// Add issuer if specified
			if transfer.Issuer != nil {
				signers = append(signers, SignerWithAction{
					Signer:   transfer.Issuer,
					ActionID: action.ActionID,
				})
			}

			// Add extra signers
			for _, extraSigner := range transfer.ExtraSigners {
				signers = append(signers, SignerWithAction{
					Signer:   extraSigner,
					ActionID: action.ActionID,
				})
			}
		}
	}

	return signers
}

// SetTokenService assigns the TMS to this request.
func (r *Request) SetTokenService(service *ManagementService) {
	r.TokenService = service
}

// BindTo binds all external identities (senders/receivers not owned by caller) to the specified identity.
// Used for privacy-preserving transactions to link ephemeral identities.
func (r *Request) BindTo(ctx context.Context, binder Binder, identity Identity) error {
	return r.BindActionsFrom(ctx, binder, identity, 0, len(r.Metadata.Actions))
}

// BindActionsFrom is like BindTo but only considers the actions in the range [from, to).
// Use it to bind the actions contributed by one counterparty, leaving the others untouched.
func (r *Request) BindActionsFrom(ctx context.Context, binder Binder, identity Identity, from, to int) error {
	if from < 0 || from > to || to > len(r.Metadata.Actions) {
		return fmt.Errorf("invalid action range [%d, %d) for [%d] actions", from, to, len(r.Metadata.Actions))
	}
	for _, action := range r.Metadata.Actions[from:to] {
		if action.TransferMetadata == nil {
			continue
		}
		if err := r.bindTransferTo(ctx, binder, identity, action.TransferMetadata); err != nil {
			return err
		}
	}

	return nil
}

// bindTransferTo binds the senders, owner signers, extra signers, and receivers of a transfer not owned by the caller to identity.
func (r *Request) bindTransferTo(ctx context.Context, binder Binder, identity Identity, transfer *driver.TransferMetadata) error {
	// senders
	for _, input := range transfer.Inputs {
		for _, sender := range input.Senders {
			if err := r.bindExternalIdentity(ctx, binder, identity, sender.Identity, "sender"); err != nil {
				return fmt.Errorf("failed binding sender identities: %w", err)
			}
		}
	}

	// owner signers, which the node of the owner signs for in place of the senders
	for _, os := range transfer.OwnerSigners {
		if err := r.bindExternalIdentity(ctx, binder, identity, os.Identity, "owner signer"); err != nil {
			return fmt.Errorf("failed binding owner signer identities: %w", err)
		}
	}

	// extra signers
	for _, eid := range transfer.ExtraSigners {
		if err := r.bindExternalIdentity(ctx, binder, identity, eid.Identity, "extra signer"); err != nil {
			return fmt.Errorf("failed binding sender identities: %w", err)
		}
	}

	// receivers
	for _, output := range transfer.Outputs {
		for _, receiver := range output.Receivers {
			if err := r.bindExternalIdentity(ctx, binder, identity, receiver.Identity, "receiver as sender"); err != nil {
				return fmt.Errorf("failed binding receiver identities: %w", err)
			}
		}
	}

	return nil
}

// bindExternalIdentity binds other to identity, unless other belongs to one of the caller's wallets.
func (r *Request) bindExternalIdentity(ctx context.Context, binder Binder, identity, other Identity, role string) error {
	if w := r.TokenService.WalletManager().Wallet(ctx, other); w != nil {
		// this is me, skip
		return nil
	}
	r.log().DebugfContext(ctx, "bind %s [%s] to [%s]", role, other, identity)

	return binder.Bind(ctx, identity, other)
}

// Issues returns all issue actions in this request.
func (r *Request) Issues() []*Issue {
	var issues []*Issue
	for _, action := range r.Metadata.Actions {
		if action.IssueMetadata != nil {
			// Convert []AuditableIdentity to []Identity for ExtraSigners
			extraSigners := make([]Identity, len(action.IssueMetadata.ExtraSigners))
			for i, es := range action.IssueMetadata.ExtraSigners {
				extraSigners[i] = es.Identity
			}
			issues = append(issues, &Issue{
				Issuer:       action.IssueMetadata.Issuer.Identity,
				Receivers:    action.IssueMetadata.Receivers(),
				ExtraSigners: extraSigners,
			})
		}
	}

	return issues
}

// Transfers returns all transfer actions in this request.
func (r *Request) Transfers() []*Transfer {
	var transfers []*Transfer
	for _, action := range r.Metadata.Actions {
		if action.TransferMetadata != nil {
			// Convert []AuditableIdentity to []Identity for ExtraSigners
			extraSigners := make([]Identity, len(action.TransferMetadata.ExtraSigners))
			for i, es := range action.TransferMetadata.ExtraSigners {
				extraSigners[i] = es.Identity
			}
			ownerSigners := make([]Identity, len(action.TransferMetadata.OwnerSigners))
			for i, os := range action.TransferMetadata.OwnerSigners {
				ownerSigners[i] = os.Identity
			}
			transfers = append(transfers, &Transfer{
				Senders:      action.TransferMetadata.Senders(),
				OwnerSigners: ownerSigners,
				Receivers:    action.TransferMetadata.Receivers(),
				ExtraSigners: extraSigners,
				Issuer:       action.TransferMetadata.Issuer.Identity,
			})
		}
	}

	return transfers
}

// AuditCheck validates the request and performs auditor-specific checks.
func (r *Request) AuditCheck(ctx context.Context) error {
	r.log().DebugfContext(ctx, "audit check request [%s] on tms [%s]", r.Anchor, r.TokenService.ID())
	if err := r.IsValid(ctx); err != nil {
		return err
	}

	return r.TokenService.tms.AuditorService().AuditorCheck(
		ctx,
		r.Actions,
		r.Metadata,
		r.Anchor,
	)
}

// AuditRecord returns the complete audit record with inputs, outputs, and metadata.
// Includes full token details (type, quantity, owner info) for auditing purposes.
//
// An input's audit info comes from the request, falling back to the local store.
func (r *Request) AuditRecord(ctx context.Context) (*AuditRecord, error) {
	inputs, outputs, attr, err := r.inputsAndOutputs(ctx, true, false, false)
	if err != nil {
		return nil, err
	}

	// load the tokens corresponding to the input token ids
	ids := inputs.IDs()
	toks, err := r.TokenService.Vault().NewQueryEngine().ListAuditTokens(ctx, ids...)
	if err != nil {
		return nil, fmt.Errorf("failed retrieving inputs for auditing: %w", err)
	}
	if len(ids) != len(toks) {
		return nil, fmt.Errorf("retrieved less inputs than those in the transaction [%d][%d]", len(ids), len(toks))
	}

	// populate type and quantity
	pp := r.TokenService.tms.PublicParamsManager().PublicParameters()
	if pp == nil {
		return nil, errors.New("public paramenters not set")
	}
	precision := pp.Precision()
	for i := range ids {
		in := inputs.At(i)
		if toks[i] == nil {
			return nil, fmt.Errorf("failed to audit inputs: nil input at [%d]th input", i)
		}
		in.Type = toks[i].Type
		q, err := token.ToQuantity(toks[i].Quantity, precision)
		if err != nil {
			return nil, fmt.Errorf("failed converting quantity [%s]: %w", toks[i].Quantity, err)
		}
		in.Quantity = q

		// extractTransferInputs read in.EnrollmentID, in.RevocationHandler and in.Owner
		// from the request's sender. For a transfer input they are re-resolved below
		// from the stored owner and the audit info kept here.
		localAuditInfo, err := r.TokenService.tms.WalletService().GetAuditInfo(ctx, toks[i].Owner)
		switch {
		case len(in.OwnerAuditInfo) == 0:
			// only an issue action's inputs: a transfer input carrying none fails GetEIDAndRH
			if err != nil {
				return nil, fmt.Errorf("failed getting audit info for owner [%s]: %w", toks[i].Owner, err)
			}
			in.OwnerAuditInfo = localAuditInfo
		case err != nil:
			// the local copy only feeds the check below, so its failure is not fatal
			r.log().Warnf(
				"input [%v] of request [%s]: failed getting the local audit info for owner [%s], using the carried one: %v",
				in.Id, r.Anchor, toks[i].Owner, err,
			)
		case len(localAuditInfo) != 0 && !bytes.Equal(localAuditInfo, in.OwnerAuditInfo):
			// warn, never fail: nothing binds the local copy to this request
			// (docs/services/auditor.md, "Input Attribution")
			r.log().Warnf(
				"input [%v] of request [%s]: the audit info carried for owner [%s] differs from the locally stored one, using the carried one",
				in.Id, r.Anchor, toks[i].Owner,
			)
		}

		// Resolve the enrollment ID and revocation handle again from the stored
		// owner and the audit info kept above, not from the metadata sender.
		if in.ActionType == request.ActionType_ACTION_TYPE_TRANSFER {
			eID, rID, err := r.TokenService.tms.WalletService().GetEIDAndRH(ctx, toks[i].Owner, in.OwnerAuditInfo)
			if err != nil {
				return nil, fmt.Errorf("failed getting enrollment id and revocation handle for input [%d]: %w", i, err)
			}
			in.Owner = toks[i].Owner
			in.EnrollmentID = eID
			in.RevocationHandler = rID
		}
	}

	return &AuditRecord{
		Anchor:     r.Anchor,
		Inputs:     inputs,
		Outputs:    outputs,
		Attributes: attr,
	}, nil
}

// ApplicationMetadata retrieves application-specific metadata by key (returns nil if not found).
func (r *Request) ApplicationMetadata(k string) []byte {
	if len(r.Metadata.Application) == 0 {
		return nil
	}

	return r.Metadata.Application[k]
}

// SetApplicationMetadata stores application-specific metadata (format not validated by SDK).
func (r *Request) SetApplicationMetadata(k string, v []byte) {
	if r.Metadata == nil {
		r.Metadata = &driver.TokenRequestMetadata{}
	}
	if len(r.Metadata.Application) == 0 {
		r.Metadata.Application = map[string][]byte{}
	}
	r.Metadata.Application[k] = v
}

// FilterMetadataBy creates a new request with metadata filtered to show only the data of the specified enrollment IDs.
// Like Metadata.FilterBy, it returns the metadata unfiltered when no enrollment ID is passed.
func (r *Request) FilterMetadataBy(ctx context.Context, eIDs ...string) (*Request, error) {
	meta := &Metadata{
		TokenService:         r.TokenService.tms.TokensService(),
		WalletService:        r.TokenService.tms.WalletService(),
		TokenRequestMetadata: r.Metadata,
		Logger:               r.log(),
	}
	filteredMeta, err := meta.FilterBy(ctx, eIDs...)
	if err != nil {
		return nil, fmt.Errorf("failed filtering metadata by %v: %w", eIDs, err)
	}

	return &Request{
		Anchor:       r.Anchor,
		Actions:      r.Actions,
		Metadata:     filteredMeta.TokenRequestMetadata,
		TokenService: r.TokenService,
	}, nil
}

// GetMetadata returns the request's metadata wrapper with helper methods.
func (r *Request) GetMetadata() (*Metadata, error) {
	return &Metadata{
		TokenService:         r.TokenService.tms.TokensService(),
		WalletService:        r.TokenService.tms.WalletService(),
		TokenRequestMetadata: r.Metadata,
		Logger:               r.log(),
	}, nil
}

func (r *Request) AllApplicationMetadata() map[string][]byte { return r.Metadata.Application }

// PublicParamsHash returns the hash of the public parameters used by this request.
func (r *Request) PublicParamsHash() PPHash {
	return r.TokenService.PublicParametersManager().PublicParamsHash()
}

func (r *Request) String() string { return string(r.Anchor) }

func (r *Request) parseInputIDs(ctx context.Context, inputs []*token.ID) ([]*token.ID, token.Quantity, token.Type, error) {
	inputTokens, err := r.TokenService.Vault().NewQueryEngine().GetTokens(ctx, inputs...)
	if err != nil {
		return nil, nil, "", fmt.Errorf("failed querying tokens ids: %w", err)
	}
	var typ token.Type
	pp := r.TokenService.tms.PublicParamsManager().PublicParameters()
	if pp == nil {
		return nil, nil, "", errors.New("public parameters not set")
	}
	precision := pp.Precision()
	sum := token.NewZeroQuantity(precision)
	for _, tok := range inputTokens {
		if len(typ) == 0 {
			typ = tok.Type
		}
		if typ != tok.Type {
			return nil, nil, "", fmt.Errorf("tokens must have the same type [%s]!=[%s]", typ, tok.Type)
		}
		q, err := token.ToQuantity(tok.Quantity, precision)
		if err != nil {
			return nil, nil, "", fmt.Errorf("failed unmarshalling token quantity [%s]: %w", tok.Quantity, err)
		}
		sum, err = sum.Add(q)
		if err != nil {
			return nil, nil, "", fmt.Errorf("failed adding token quantity [%s]: %w", tok.Quantity, err)
		}
	}

	return inputs, sum, typ, nil
}

// checkSingleTransferMetadataEID ensures the senders of the generated transfer metadata resolve to
// at most one enrollment ID. It covers composite owners, whose audit info TransferService.Transfer synthesizes.
func (r *Request) checkSingleTransferMetadataEID(ctx context.Context, meta *driver.TransferMetadata) error {
	wm := r.TokenService.WalletManager()
	if meta == nil || wm == nil {
		return nil
	}
	var senders []*driver.AuditableIdentity
	for _, in := range meta.Inputs {
		if in == nil {
			continue
		}
		for _, sender := range in.Senders {
			if sender != nil && len(sender.Identity) != 0 {
				senders = append(senders, sender)
			}
		}
	}
	if len(senders) <= 1 {
		return nil
	}
	err := CheckSingleSenderEID(ctx, len(senders), func(i int) (string, error) {
		eID, _, err := wm.GetEIDAndRH(ctx, senders[i].Identity, senders[i].AuditInfo)

		return eID, err
	})

	if err != nil {
		return fmt.Errorf("invalid transfer senders: %w", err)
	}

	return nil
}

func (r *Request) prepareTransfer(ctx context.Context, redeem bool, wallet *OwnerWallet, tokenType token.Type, values []uint64, owners []Identity, transferOpts *TransferOptions) ([]*token.ID, []*token.Token, error) {
	if err := checkTransferOwners(redeem, owners); err != nil {
		return nil, nil, err
	}
	var tokenIDs []*token.ID
	var inputSum token.Quantity
	var err error

	transferOpts.TokenIDs = r.cleanupInputIDs(transferOpts.TokenIDs)

	// if inputs have been passed, parse and certify them, if needed
	if len(transferOpts.TokenIDs) != 0 {
		tokenIDs, inputSum, tokenType, err = r.parseInputIDs(ctx, transferOpts.TokenIDs)
		if err != nil {
			return nil, nil, fmt.Errorf("failed parsing passed input tokens: %w", err)
		}
	}

	if tokenType == "" {
		return nil, nil, errors.New("type is empty")
	}

	// Compute output tokens
	outputTokens, outputSum, err := r.genOutputs(values, owners, tokenType)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to generate outputs: %w", err)
	}

	// Select input tokens, if not passed as opt
	if len(transferOpts.TokenIDs) == 0 {
		selector, release, err := r.transferSelector(transferOpts)
		// the default selector must outlive the whole transfer preparation
		defer release()
		if err != nil {
			return nil, nil, err
		}
		tokenIDs, inputSum, err = selector.Select(ctx, wallet, outputSum.Decimal(), tokenType)
		if err != nil {
			return nil, nil, fmt.Errorf("failed selecting tokens: %w", err)
		}
	}

	// Is there a rest?
	rest, err := r.restOutputs(ctx, wallet, transferOpts, tokenType, inputSum, outputSum)
	if err != nil {
		return nil, nil, err
	}
	outputTokens = append(outputTokens, rest...)

	if err := r.requestInputsCertification(ctx, tokenIDs); err != nil {
		return nil, nil, err
	}

	return tokenIDs, outputTokens, nil
}

// checkTransferOwners checks that all owners are nil for a redeem, and all defined otherwise.
func checkTransferOwners(redeem bool, owners []Identity) error {
	for _, owner := range owners {
		if redeem && !owner.IsNone() {
			return errors.New("all recipients must be nil")
		}
		if !redeem && owner.IsNone() {
			return errors.New("all recipients should be defined")
		}
	}

	return nil
}

// transferSelector returns the selector to use for the inputs of a transfer, resorting to the default
// strategy if none is set in the options, and a function to release it once the transfer is prepared.
func (r *Request) transferSelector(transferOpts *TransferOptions) (Selector, func(), error) {
	if transferOpts.Selector != nil {
		return transferOpts.Selector, func() {}, nil
	}
	sm, err := r.TokenService.SelectorManager()
	if err != nil {
		return nil, func() {}, fmt.Errorf("failed to get selector manager: %w", err)
	}
	release := func() { ignoreErrorWithOneArg(sm.Close, string(r.Anchor)) }
	selector, err := sm.NewSelector(string(r.Anchor))
	if err != nil {
		return nil, release, fmt.Errorf("failed getting default selector: %w", err)
	}

	return selector, release, nil
}

// restOutputs returns the output reassigning to the sender what the inputs exceed the outputs by, if anything.
func (r *Request) restOutputs(ctx context.Context, wallet *OwnerWallet, transferOpts *TransferOptions, tokenType token.Type, inputSum, outputSum token.Quantity) ([]*token.Token, error) {
	switch inputSum.Cmp(outputSum) {
	case 1:
		diff, err := inputSum.Sub(outputSum)
		if err != nil {
			return nil, fmt.Errorf("failed computing rest: %w", err)
		}
		r.log().DebugfContext(ctx, "reassign rest [%s] to sender", diff.Decimal())

		var restIdentity []byte
		if transferOpts.RestRecipientIdentity != nil {
			// register it and us it
			if err := wallet.RegisterRecipient(ctx, transferOpts.RestRecipientIdentity); err != nil {
				return nil, fmt.Errorf("failed to register recipient identity [%s] for the rest, wallet [%s]: %w", transferOpts.RestRecipientIdentity.Identity, wallet.ID(), err)
			}
			restIdentity = transferOpts.RestRecipientIdentity.Identity
		} else {
			restIdentity, err = wallet.GetRecipientIdentity(ctx)
			if err != nil {
				return nil, fmt.Errorf("failed getting recipient identity for the rest, wallet [%s]: %w", wallet.ID(), err)
			}
		}

		return []*token.Token{{
			Owner:    restIdentity,
			Type:     tokenType,
			Quantity: diff.Hex(),
		}}, nil
	case -1:
		return nil, fmt.Errorf("the sum of the outputs is larger then the sum of the inputs [%s][%s]", inputSum.Decimal(), outputSum.Decimal())
	}

	return nil, nil
}

// requestInputsCertification requests the certification of the passed inputs, if graph hiding is enabled.
func (r *Request) requestInputsCertification(ctx context.Context, tokenIDs []*token.ID) error {
	if !r.TokenService.PublicParametersManager().PublicParameters().GraphHiding() {
		return nil
	}
	r.log().DebugfContext(ctx, "graph hiding enabled, request certification")
	// Check token certification
	cc, err := r.TokenService.CertificationClient(ctx)
	if err != nil {
		return fmt.Errorf("cannot get certification client: %w", err)
	}
	if err := cc.RequestCertification(ctx, tokenIDs...); err != nil {
		return fmt.Errorf("failed certifiying inputs: %w", err)
	}

	return nil
}

func (r *Request) genOutputs(values []uint64, owners []Identity, tokenType token.Type) ([]*token.Token, token.Quantity, error) {
	pp := r.TokenService.PublicParametersManager().PublicParameters()
	precision := pp.Precision()
	maxTokenValue := pp.MaxTokenValue()
	maxTokenValueQ, err := token.UInt64ToQuantity(maxTokenValue, precision)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to convert [%d] to quantity of precision [%d]: %w", maxTokenValue, precision, err)
	}
	outputSum := token.NewZeroQuantity(precision)
	var outputTokens []*token.Token
	for i, value := range values {
		q, err := token.UInt64ToQuantity(value, precision)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to convert [%d] to quantity of precision [%d]: %w", value, precision, err)
		}
		if q.Cmp(maxTokenValueQ) == 1 {
			return nil, nil, fmt.Errorf("cannot create output with value [%s], max [%s]", q.Decimal(), maxTokenValueQ.Decimal())
		}
		outputSum, err = outputSum.Add(q)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to add quantity for output %d: %w", i, err)
		}

		// single output is fine
		outputTokens = append(outputTokens, &token.Token{
			Owner:    owners[i],
			Type:     tokenType,
			Quantity: q.Hex(),
		})
	}

	return outputTokens, outputSum, nil
}

func (r *Request) cleanupInputIDs(ds []*token.ID) []*token.ID {
	newSlice := make([]*token.ID, 0, len(ds))
	for _, item := range ds {
		if item != nil {
			newSlice = append(newSlice, item)
		}
	}

	return newSlice
}
