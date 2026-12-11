/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1

import (
	"context"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	"github.com/LFDT-Panurus/panurus/token/core/common/meta"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/validator"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/sameowner"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/tracing"
	"go.opentelemetry.io/otel/trace"
)

// LoadedToken is a type alias for a loaded token containing the token content and its metadata.
type LoadedToken = common.LoadedToken[[]byte, []byte]

// PreparedTransferInput contains the details of a token input that has been prepared for a transfer.
type PreparedTransferInput struct {
	Token          *token.Token
	Metadata       *token.Metadata
	UpgradeWitness *token.UpgradeWitness
	Owner          driver.Identity
}

// PreparedTransferInputs is a slice of PreparedTransferInput.
type PreparedTransferInputs []PreparedTransferInput

// Owners returns the identities of the owners of the tokens in the slice.
func (p *PreparedTransferInputs) Owners() []driver.Identity {
	owners := make([]driver.Identity, len(*p))
	for i, input := range *p {
		owners[i] = input.Owner
	}

	return owners
}

// Tokens returns the tokens in the slice.
func (p *PreparedTransferInputs) Tokens() []*token.Token {
	tokens := make([]*token.Token, len(*p))
	for i, input := range *p {
		tokens[i] = input.Token
	}

	return tokens
}

// Metadata returns the metadata of the tokens in the slice.
func (p *PreparedTransferInputs) Metadata() []*token.Metadata {
	metas := make([]*token.Metadata, len(*p))
	for i, input := range *p {
		metas[i] = input.Metadata
	}

	return metas
}

// TokenLoader loads tokens by their IDs.
//
//go:generate counterfeiter -test -o fake_token_loader_test.go -fake-name TokenLoader . TokenLoader
type TokenLoader interface {
	LoadTokens(ctx context.Context, ids []*token2.ID) ([]LoadedToken, error)
}

// TokenDeserializer deserializes raw token data into a Token object and its associated metadata.
type TokenDeserializer interface {
	DeserializeToken(ctx context.Context, outputFormat token2.Format, outputRaw []byte, metadataRaw []byte) (*token.Token, *token.Metadata, *token.UpgradeWitness, error)
}

// TransferService is responsible for creating and verifying transfer actions.
type TransferService struct {
	Logger                  logging.Logger
	PublicParametersManager PublicParametersManager
	AuditInfoProvider       driver.AuditInfoProvider
	TokenLoader             TokenLoader
	IdentityDeserializer    driver.Deserializer
	TokenDeserializer       TokenDeserializer
	tracer                  trace.Tracer
}

// NewTransferService creates a new instance of the TransferService.
func NewTransferService(
	logger logging.Logger,
	publicParametersManager PublicParametersManager,
	auditInfoProvider driver.AuditInfoProvider,
	tokenLoader TokenLoader,
	identityDeserializer driver.Deserializer,
	tracerProvider trace.TracerProvider,
	tokenDeserializer TokenDeserializer,
) *TransferService {
	return &TransferService{
		Logger:                  logger,
		PublicParametersManager: publicParametersManager,
		AuditInfoProvider:       auditInfoProvider,
		TokenLoader:             tokenLoader,
		IdentityDeserializer:    identityDeserializer,
		tracer: tracerProvider.Tracer("transfer_service", tracing.WithMetricsOpts(tracing.MetricsOpts{
			LabelNames: []tracing.LabelName{},
		})),
		TokenDeserializer: tokenDeserializer,
	}
}

// extractTransferValuesAndOwners extracts, for each requested output, its value and owner, and
// reports whether any output redeems (has an empty owner).
func extractTransferValuesAndOwners(pp *setup.PublicParams, outputs []*token2.Token) (values []uint64, owners [][]byte, isRedeem bool, err error) {
	values = make([]uint64, 0, len(outputs))
	owners = make([][]byte, 0, len(outputs))
	for i, output := range outputs {
		q, err := token2.ToQuantity(output.Quantity, pp.Precision())
		if err != nil {
			return nil, nil, false, errors.Wrapf(err, "failed to get value for %dth output", i)
		}
		values = append(values, q.ToBigInt().Uint64())
		owners = append(owners, output.Owner)

		if len(output.Owner) == 0 {
			isRedeem = true
		}
	}

	return values, owners, isRedeem, nil
}

// buildZKTransferInputsMetadata builds the per-input transfer metadata (sender identity + audit
// info) for each prepared input token.
func (s *TransferService) buildZKTransferInputsMetadata(ctx context.Context, ws driver.AuditInfoProvider, ids []*token2.ID, tokens []*token.Token) ([]*driver.TransferInputMetadata, error) {
	var transferInputsMetadata []*driver.TransferInputMetadata
	for i, t := range tokens {
		auditInfo, err := s.IdentityDeserializer.GetAuditInfo(ctx, t.Owner, ws)
		if err != nil {
			return nil, errors.Wrapf(err, "failed getting audit info for sender identity [%s]", driver.Identity(t.Owner))
		}
		if len(auditInfo) == 0 {
			s.Logger.ErrorfContext(ctx, "empty audit info for the owner [%s] of the i^th token [%s]", ids[i], driver.Identity(t.Owner))
		}
		transferInputsMetadata = append(transferInputsMetadata, &driver.TransferInputMetadata{
			TokenID: ids[i],
			Senders: []*driver.AuditableIdentity{
				{
					Identity:  t.Owner,
					AuditInfo: auditInfo,
				},
			},
		})
	}

	return transferInputsMetadata, nil
}

// buildZKTransferOutputMetadata builds the transfer metadata (audit info + receivers) for a
// single output, handling the redeem (no owner) case separately from the normal
// recipient-lookup case, and attaches the corresponding serialized token metadata.
func (s *TransferService) buildZKTransferOutputMetadata(ctx context.Context, ws driver.AuditInfoProvider, output *token2.Token, outputMeta *token.Metadata) (*driver.TransferOutputMetadata, error) {
	var outputAudiInfo []byte
	var receivers []driver.Identity
	var receiversAuditInfo [][]byte
	var outputReceivers []*driver.AuditableIdentity

	if len(output.Owner) == 0 { // redeem
		outputAudiInfo = nil
		receivers = append(receivers, output.Owner)
		receiversAuditInfo = append(receiversAuditInfo, []byte{})
		outputReceivers = make([]*driver.AuditableIdentity, 0, 1)
	} else {
		var err error
		outputAudiInfo, err = s.IdentityDeserializer.GetAuditInfo(ctx, output.Owner, ws)
		if err != nil {
			return nil, errors.Wrapf(err, "failed getting audit info for sender identity [%s]", driver.Identity(output.Owner))
		}
		recipients, err := s.IdentityDeserializer.Recipients(output.Owner)
		if err != nil {
			return nil, errors.Wrap(err, "failed getting recipients")
		}
		receivers = append(receivers, recipients...)
		for _, receiver := range receivers {
			receiverAudiInfo, err := s.IdentityDeserializer.GetAuditInfo(ctx, receiver, ws)
			if err != nil {
				return nil, errors.Wrapf(err, "failed getting audit info for receiver identity [%s]", receiver)
			}
			receiversAuditInfo = append(receiversAuditInfo, receiverAudiInfo)
		}
		outputReceivers = make([]*driver.AuditableIdentity, 0, len(recipients))
	}
	for i, receiver := range receivers {
		outputReceivers = append(outputReceivers, &driver.AuditableIdentity{
			Identity:  receiver,
			AuditInfo: receiversAuditInfo[i],
		})
	}

	outputMetadataRaw, err := outputMeta.Serialize()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed serializing token info for zkatdlog transfer action")
	}

	return &driver.TransferOutputMetadata{
		OutputMetadata:  outputMetadataRaw,
		OutputAuditInfo: outputAudiInfo,
		Receivers:       outputReceivers,
	}, nil
}

// buildZKTransferOutputsMetadata builds the transfer metadata for every requested output.
func (s *TransferService) buildZKTransferOutputsMetadata(ctx context.Context, ws driver.AuditInfoProvider, outputs []*token2.Token, outputsMetadata []*token.Metadata) ([]*driver.TransferOutputMetadata, error) {
	var transferOutputsMetadata []*driver.TransferOutputMetadata
	for i, output := range outputs {
		om, err := s.buildZKTransferOutputMetadata(ctx, ws, output, outputsMetadata[i])
		if err != nil {
			return nil, err
		}
		transferOutputsMetadata = append(transferOutputsMetadata, om)
	}

	return transferOutputsMetadata, nil
}

// Transfer generates a new TransferAction based on the provided arguments.
// It returns the TransferAction, the corresponding TransferMetadata, or an error if the operation fails.
func (s *TransferService) Transfer(
	ctx context.Context,
	anchor driver.TokenRequestAnchor,
	wallet driver.OwnerWallet,
	ids []*token2.ID,
	outputs []*token2.Token,
	opts *driver.TransferOptions) (driver.TransferAction,
	*driver.TransferMetadata,
	error,
) {
	s.Logger.DebugfContext(ctx, "Prepare Transfer Action [%s,%v]", anchor, ids)
	if common.IsAnyNil(ids...) {
		return nil, nil, errors.New("failed to prepare transfer action: nil token id")
	}
	if common.IsAnyNil(outputs...) {
		return nil, nil, errors.New("failed to prepare transfer action: nil output token")
	}

	// 1. Load tokens with the passed token identifiers from the vault.
	loadedTokens, err := s.TokenLoader.LoadTokens(ctx, ids)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to load tokens")
	}
	// 2. Deserialize the loaded tokens into a format usable for generating the ZK proof.
	prepareInputs, err := s.prepareInputs(ctx, loadedTokens)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to prepare inputs")
	}

	// 3. Initialize the Sender which will coordinate the ZK proof generation.
	pp := s.PublicParametersManager.PublicParams()
	sender, err := transfer.NewSender(nil, prepareInputs.Tokens(), ids, prepareInputs.Metadata(), pp)
	if err != nil {
		return nil, nil, err
	}
	// 4. Extract target values and owners from the requested outputs.
	s.Logger.DebugfContext(ctx, "Prepare %d output tokens", len(outputs))
	values, owners, isRedeem, err := extractTransferValuesAndOwners(pp, outputs)
	if err != nil {
		return nil, nil, err
	}
	// 5. Generate the ZK-SNARK transfer action and the metadata for the new outputs.
	s.Logger.DebugfContext(ctx, "Generate zk transfer")
	transfer, outputsMetadata, err := sender.GenerateZKTransfer(ctx, values, owners)
	s.Logger.DebugfContext(ctx, "Done generating zk transfer")
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to generate zkatdlog transfer action for txid [%s]", anchor)
	}

	// 6. Enrich the transfer action with additional metadata and upgrade witnesses if present.
	if opts != nil {
		transfer.Metadata = meta.TransferActionMetadata(opts.Attributes)
	}

	for i, input := range transfer.Inputs {
		input.UpgradeWitness = prepareInputs[i].UpgradeWitness
	}

	// 7. Prepare the TransferMetadata which contains audit information for auditors.
	ws := s.AuditInfoProvider

	tokens := prepareInputs.Tokens()
	transferInputsMetadata, err := s.buildZKTransferInputsMetadata(ctx, ws, ids, tokens)
	if err != nil {
		return nil, nil, err
	}

	transferOutputsMetadata, err := s.buildZKTransferOutputsMetadata(ctx, ws, outputs, outputsMetadata)
	if err != nil {
		return nil, nil, err
	}

	s.Logger.DebugfContext(ctx, "Transfer Action Prepared [id:%s,ins:%d,outs:%d]", anchor, len(ids), transfer.NumOutputs())

	transferMetadata := &driver.TransferMetadata{
		Inputs:       transferInputsMetadata,
		Outputs:      transferOutputsMetadata,
		ExtraSigners: nil,
	}

	// 8. If requested, let the owner sign once for all inputs.
	if err := s.addSameOwnerSignature(ctx, opts, transfer, ids, tokens, transferMetadata); err != nil {
		return nil, nil, err
	}

	// 9. If this is a redeem, select an issuer who can authorize it.
	// Issuer identities are not private in this driver (no audit info is generated for them),
	// so only the plain identity is carried in the metadata.
	if isRedeem {
		issuer, err := common.SelectIssuerForRedeem(pp.Issuers(), opts)
		if err != nil {
			return nil, nil, errors.Wrap(err, "failed to select issuer for redeem")
		}
		transfer.Issuer = issuer
		transferMetadata.Issuer = driver.AuditableIdentity{
			Identity: issuer,
		}
	}

	return transfer, transferMetadata, nil
}

// VerifyTransfer verifies the validity of a TransferAction against the provided output metadata.
func (s *TransferService) VerifyTransfer(ctx context.Context, transferAction driver.TransferAction, outputMetadata []*driver.TransferOutputMetadata) error {
	if transferAction == nil {
		return errors.New("nil action")
	}
	action, ok := transferAction.(*transfer.Action)
	if !ok {
		return errors.New("expected *zkatdlog.TransferActionMetadata")
	}
	if err := action.Validate(); err != nil {
		return errors.Wrap(err, "invalid action")
	}
	if len(action.Outputs) != len(outputMetadata) {
		return errors.Errorf("number of outputs [%d] does not match number of metadata entries [%d]", len(action.Outputs), len(outputMetadata))
	}

	// get commitments from outputs
	pp := s.PublicParametersManager.PublicParams()
	com := make([]*math.G1, len(action.Outputs))
	for i := range len(action.Outputs) {
		com[i] = action.Outputs[i].Data

		if outputMetadata[i] == nil || len(outputMetadata[i].OutputMetadata) == 0 {
			continue
		}
		metadata := &token.Metadata{}
		if err := metadata.Deserialize(outputMetadata[i].OutputMetadata, pp.Curve); err != nil {
			return errors.Wrap(err, "failed unmarshalling metadata")
		}
		if err := metadata.Validate(false); err != nil {
			return errors.Wrap(err, "invalid metadata")
		}

		// check that token info matches output.
		// If so, return token in cleartext. Else return an error.
		tok, err := action.Outputs[i].ToClear(metadata, pp)
		if err != nil {
			return errors.Wrap(err, "failed getting token in the clear")
		}
		s.Logger.DebugfContext(ctx, "transfer output [%s,%s,%s]", tok.Type, tok.Quantity, driver.Identity(tok.Owner))
	}

	verifier, err := transfer.NewVerifier(
		getTokenData(action.InputTokens()),
		com,
		pp,
		action.ProofType,
	)
	if err != nil {
		return err
	}

	return verifier.Verify(action.Proof)
}

// DeserializeTransferAction un-marshals a TransferAction from the passed array of bytes.
// It returns an error if the un-marshalling fails.
func (s *TransferService) DeserializeTransferAction(raw []byte) (driver.TransferAction, error) {
	transferAction := &transfer.Action{}
	err := transferAction.Deserialize(raw, s.PublicParametersManager.PublicParams().Curve)
	if err != nil {
		return nil, err
	}

	return transferAction, nil
}

// prepareInputs prepares the loaded tokens for transfer by deserializing them.
func (s *TransferService) prepareInputs(ctx context.Context, loadedTokens []LoadedToken) (PreparedTransferInputs, error) {
	preparedInputs := make([]PreparedTransferInput, len(loadedTokens))
	for i, loadedToken := range loadedTokens {
		tok, tokenMetadata, upgradeWitness, err := s.TokenDeserializer.DeserializeToken(ctx, loadedToken.TokenFormat, loadedToken.Token, loadedToken.Metadata)
		if err != nil {
			return nil, errors.Wrapf(err, "failed deserializing token [%s]", string(loadedToken.Token))
		}
		preparedInputs[i] = PreparedTransferInput{
			Token:          tok,
			Metadata:       tokenMetadata,
			Owner:          tok.GetOwner(),
			UpgradeWitness: upgradeWitness,
		}
	}

	return preparedInputs, nil
}

// getTokenData extracts the cryptographic data (commitments) from the provided tokens.
func getTokenData(tokens []*token.Token) []*math.G1 {
	tokenData := make([]*math.G1, len(tokens))
	for i := range tokens {
		tokenData[i] = tokens[i].Data
	}

	return tokenData
}

// OwnerCombiner combines the owners of the inputs of a transfer action into one signing identity.
type OwnerCombiner interface {
	// CombineOwners returns the combination of owners, with the audit info its signer needs.
	CombineOwners(ctx context.Context, owners []driver.Identity, auditInfos [][]byte, bind []byte) (*driver.AuditableIdentity, error)
}

// addSameOwnerSignature marks action as signed once by the combination of its input owners and sets
// that combination as the only owner signer in the metadata, when opts ask for it and the inputs
// have the same owner.
// Otherwise it leaves action and metadata unchanged, so that each input owner signs.
func (s *TransferService) addSameOwnerSignature(
	ctx context.Context,
	opts *driver.TransferOptions,
	action *transfer.Action,
	ids []*token2.ID,
	tokens []*token.Token,
	metadata *driver.TransferMetadata,
) error {
	if opts == nil || len(tokens) < 2 {
		return nil
	}
	if requested, ok := opts.Attributes[sameowner.SignatureAttribute].(bool); !ok || !requested {
		return nil
	}
	combiner, ok := s.IdentityDeserializer.(OwnerCombiner)
	if !ok {
		s.Logger.DebugfContext(ctx, "identity deserializer does not support same-owner signatures")

		return nil
	}
	if len(metadata.Inputs) != len(tokens) {
		return errors.Errorf("expected [%d] inputs metadata, got [%d]", len(tokens), len(metadata.Inputs))
	}
	owners := make([]driver.Identity, len(tokens))
	auditInfos := make([][]byte, len(tokens))
	for i, tok := range tokens {
		in := metadata.Inputs[i]
		if in == nil || len(in.Senders) != 1 || in.Senders[0] == nil {
			return errors.Errorf("invalid metadata for input [%d]", i)
		}
		owners[i] = tok.Owner
		auditInfos[i] = in.Senders[0].AuditInfo
	}
	bind, err := transfer.SameOwnerBinding(ids)
	if err != nil {
		return err
	}
	combined, err := combiner.CombineOwners(ctx, owners, auditInfos, bind)
	if err != nil {
		// the owners may differ, or their audit info may be invalid: the caller asked for the
		// option, so make the fallback visible
		s.Logger.Warnf("same-owner signature requested but inputs cannot be combined, each owner signs: [%s]", err)

		return nil
	}
	action.SameOwnerSignature = true
	metadata.OwnerSigners = []driver.AuditableIdentity{*combined}

	return nil
}

// OwnerSigners returns the combination of the input owners of action, if action carries a
// same-owner signature. It computes the combination as the validator does.
func (s *TransferService) OwnerSigners(ctx context.Context, action driver.TransferAction) ([]driver.Identity, error) {
	a, ok := action.(*transfer.Action)
	if !ok || a == nil {
		return nil, errors.Errorf("invalid transfer action type [%T]", action)
	}
	if !a.SameOwnerSignature {
		return nil, nil
	}
	provider, ok := s.IdentityDeserializer.(validator.CombinedOwnerVerifierProvider)
	if !ok {
		return nil, errors.New("identity deserializer does not support same-owner signatures")
	}
	owners, bind, err := a.SameOwnerStatement()
	if err != nil {
		return nil, err
	}
	combined, _, err := provider.GetCombinedOwnerVerifier(ctx, owners, bind)
	if err != nil {
		return nil, errors.Wrap(err, "failed combining input owners")
	}

	return []driver.Identity{combined}, nil
}
