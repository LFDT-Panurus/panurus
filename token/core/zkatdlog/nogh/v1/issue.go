/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1

import (
	"context"

	math "github.com/IBM/mathlib"
	common2 "github.com/LFDT-Panurus/panurus/token/core/common"
	"github.com/LFDT-Panurus/panurus/token/core/common/meta"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/common"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/upgrade"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/issue"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	token2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// OwnerEnrollmentIDResolver extracts an enrollment ID directly from an owner
// identity when no local audit info is stored (e.g. legacy X.509 FabToken owners).
type OwnerEnrollmentIDResolver interface {
	ResolveOwnerEnrollmentID(owner driver.Identity) (string, error)
}

type IssueService struct {
	Logger                    logging.Logger
	PublicParametersManager   PublicParametersManager
	WalletService             driver.WalletService
	Deserializer              driver.Deserializer
	TokensService             *token2.TokensService
	TokensUpgradeService      *upgrade.Service
	OwnerEnrollmentIDResolver OwnerEnrollmentIDResolver
}

func NewIssueService(
	logger logging.Logger,
	publicParametersManager PublicParametersManager,
	walletService driver.WalletService,
	deserializer driver.Deserializer,
	tokensService *token2.TokensService,
	tokensUpgradeService *upgrade.Service,
) *IssueService {
	return &IssueService{
		Logger:                  logger,
		PublicParametersManager: publicParametersManager,
		WalletService:           walletService,
		Deserializer:            deserializer,
		TokensService:           tokensService,
		TokensUpgradeService:    tokensUpgradeService,
	}
}

// WithOwnerEnrollmentIDResolver configures the fallback resolver used when
// local audit info is unavailable for upgraded tokens.
func (s *IssueService) WithOwnerEnrollmentIDResolver(resolver OwnerEnrollmentIDResolver) *IssueService {
	s.OwnerEnrollmentIDResolver = resolver

	return s
}

// resolveUpgradeIssueParams handles the special case where the issue also contains a redemption:
// it extracts the (single) token type and total value to issue from the tokens being upgraded,
// and resolves the issuer identity for that type.
func (s *IssueService) resolveUpgradeIssueParams(ctx context.Context, opts *driver.IssueOptions, pp *setup.PublicParams) (driver.Identity, token.Type, []uint64, error) {
	// this is a special case where the issue contains also redemption
	// we need to extract token types and values from the passed tokens
	tokensToUpgrade, err := s.TokensUpgradeService.ProcessTokensUpgradeRequest(ctx, opts.TokensUpgradeRequest)
	if err != nil {
		return nil, "", nil, errors.Wrapf(err, "failed to extract token types and values from the passed tokens")
	}

	// check that token types are all the same and sum the token values
	if len(tokensToUpgrade) == 0 {
		return nil, "", nil, errors.New("no token types found in the passed tokens")
	}
	tokenType := tokensToUpgrade[0].Type
	var totalValue uint64
	for _, t := range tokensToUpgrade {
		if t.Type != tokenType {
			return nil, "", nil, errors.New("all token types should be the same")
		}
		// sum the token values
		q, err := token.NewUBigQuantity(t.Quantity, pp.QuantityPrecision)
		if err != nil {
			return nil, "", nil, errors.Wrapf(err, "failed to create quantity from [%s]", t.Quantity)
		}
		totalValue += q.Uint64()
	}
	if err := s.checkSingleUpgradeInputEID(ctx, tokensToUpgrade); err != nil {
		return nil, "", nil, err
	}

	s.Logger.DebugfContext(ctx, "upgrade: extracted token type [%s] and value [%d] from the passed tokens", tokenType, totalValue)

	// fetch issuer identity
	if opts.Wallet == nil {
		return nil, "", nil, errors.New("no issuer wallet provided to resolve the issuer identity for the upgrade")
	}
	issuerIdentity, err := opts.Wallet.GetIssuerIdentity(tokenType)
	if err != nil {
		return nil, "", nil, errors.WithMessagef(err, "failed getting issuer identity for type [%s]", tokenType)
	}

	return issuerIdentity, tokenType, []uint64{totalValue}, nil
}

// checkSingleUpgradeInputEID ensures upgraded tokens resolve to at most one enrollment ID.
// Plaintext IDs are omitted from errors since upgrade errors propagate to remote callers.
func (s *IssueService) checkSingleUpgradeInputEID(ctx context.Context, tokens []token.Token) error {
	if len(tokens) <= 1 {
		return nil
	}
	var checker driver.SingleEIDChecker
	for i, t := range tokens {
		if len(t.Owner) == 0 {
			s.debugf(ctx, "skipping upgrade token [%d] in single-EID check: empty owner", i)

			continue
		}
		eID, err := s.resolveUpgradeOwnerEID(ctx, t.Owner)
		if _, _, checkErr := checker.Observe(ctx, eID, err); checkErr != nil {
			if errors.Is(checkErr, driver.ErrMultipleSenderEIDs) {
				return errors.Wrap(checkErr, "tokens to upgrade belong to multiple enrollment IDs")
			}

			return errors.Wrapf(checkErr, "failed resolving enrollment id for upgrade token [%d] owner", i)
		}
		if err != nil {
			s.debugf(ctx, "skipping upgrade token [%d] in single-EID check: unresolvable owner (%v)", i, err)
		} else if eID == "" {
			s.debugf(ctx, "skipping upgrade token [%d] in single-EID check: empty enrollment ID", i)
		}
	}

	return nil
}

func (s *IssueService) resolveUpgradeOwnerEID(ctx context.Context, owner driver.Identity) (string, error) {
	if s.WalletService != nil {
		auditInfo, err := s.WalletService.GetAuditInfo(ctx, owner)
		if err != nil {
			return "", errors.Wrap(err, "failed getting audit info")
		}
		if len(auditInfo) > 0 {
			eID, _, err := s.WalletService.GetEIDAndRH(ctx, owner, auditInfo)

			return eID, err
		}
	}
	if s.OwnerEnrollmentIDResolver != nil {
		return s.OwnerEnrollmentIDResolver.ResolveOwnerEnrollmentID(owner)
	}

	return "", nil
}

func (s *IssueService) debugf(ctx context.Context, format string, args ...any) {
	if s.Logger != nil {
		s.Logger.DebugfContext(ctx, format, args...)
	}
}

// buildIssueInputsMetadata builds the upgrade-request inputs metadata and, if this issue also
// upgrades tokens, populates issueAction.Inputs from the upgrade request's tokens.
func buildIssueInputsMetadata(issueAction *issue.Action, opts *driver.IssueOptions) []*driver.IssueInputMetadata {
	if opts == nil || opts.TokensUpgradeRequest == nil || len(opts.TokensUpgradeRequest.Tokens) == 0 {
		return nil
	}
	var inputsMetadata []*driver.IssueInputMetadata
	tokens := opts.TokensUpgradeRequest.Tokens
	issueAction.Inputs = make([]*issue.ActionInput, len(tokens))
	for i, tok := range tokens {
		issueAction.Inputs[i] = &issue.ActionInput{
			ID:    tok.ID,
			Token: tok.Token,
		}
		inputsMetadata = append(inputsMetadata, &driver.IssueInputMetadata{
			TokenID: &tok.ID,
		})
	}

	return inputsMetadata
}

// buildIssueOutputsMetadata builds the per-output issue metadata (audit info + receiver) for
// every issued output.
func (s *IssueService) buildIssueOutputsMetadata(ctx context.Context, owners [][]byte, zkOutputsMetadata []*token2.Metadata) ([]*driver.IssueOutputMetadata, error) {
	var outputsMetadata []*driver.IssueOutputMetadata
	for i, owner := range owners {
		raw, err := zkOutputsMetadata[i].Serialize()
		if err != nil {
			return nil, errors.WithMessagef(err, "failed serializing token info")
		}
		auditInfo, err := s.Deserializer.GetAuditInfo(ctx, owner, s.WalletService)
		if err != nil {
			return nil, err
		}
		receivers, err := common2.AuditableRecipients(ctx, s.Deserializer, s.WalletService, owner)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed getting receivers of issue output [%d]", i)
		}
		outputsMetadata = append(outputsMetadata, &driver.IssueOutputMetadata{
			OutputMetadata:  raw,
			OutputAuditInfo: auditInfo,
			Receivers:       receivers,
		})
	}

	return outputsMetadata, nil
}

// Issue returns an IssueAction as a function of the passed arguments
// Issue also returns a serialization TokenInformation associated with issued tokens
// and the identity of the issuer
func (s *IssueService) Issue(ctx context.Context, issuerIdentity driver.Identity, tokenType token.Type, values []uint64, owners [][]byte, opts *driver.IssueOptions) (driver.IssueAction, *driver.IssueMetadata, error) {
	for _, owner := range owners {
		// a recipient cannot be empty
		if len(owner) == 0 {
			return nil, nil, errors.Errorf("all recipients should be defined")
		}
	}
	if opts == nil {
		opts = &driver.IssueOptions{}
	}

	pp := s.PublicParametersManager.PublicParams()
	if issuerIdentity.IsNone() && len(tokenType) == 0 && values == nil {
		var err error
		issuerIdentity, tokenType, values, err = s.resolveUpgradeIssueParams(ctx, opts, pp)
		if err != nil {
			return nil, nil, err
		}
	}

	w, err := s.WalletService.IssuerWallet(ctx, issuerIdentity)
	if err != nil {
		return nil, nil, err
	}
	signer, err := w.GetSigner(ctx, issuerIdentity)
	if err != nil {
		return nil, nil, err
	}

	issuer := issue.NewIssuer(tokenType, &common.WrappedSigningIdentity{
		Identity: issuerIdentity,
		Signer:   signer,
	}, pp)

	issueAction, zkOutputsMetadata, err := issuer.GenerateZKIssue(values, owners)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to generate zk issue")
	}

	// metadata

	inputsMetadata := buildIssueInputsMetadata(issueAction, opts)

	outputsMetadata, err := s.buildIssueOutputsMetadata(ctx, owners, zkOutputsMetadata)
	if err != nil {
		return nil, nil, err
	}

	issuerSerializedIdentity, err := issuer.Signer.Serialize()
	if err != nil {
		return nil, nil, err
	}
	issuerAuditInfo, err := s.Deserializer.GetAuditInfo(ctx, issuerIdentity, s.WalletService)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to get audit info for issuer identity")
	}

	s.Logger.DebugfContext(ctx, "issue with [%d] inputs", len(issueAction.Inputs))

	// add issuer action's metadata
	if opts != nil {
		issueAction.Metadata = meta.IssueActionMetadata(opts.Attributes)
	}

	meta := &driver.IssueMetadata{
		Issuer: driver.AuditableIdentity{
			Identity:  issuerSerializedIdentity,
			AuditInfo: issuerAuditInfo,
		},
		Inputs:       inputsMetadata,
		Outputs:      outputsMetadata,
		ExtraSigners: nil,
	}

	return issueAction, meta, err
}

// verifyIssueOutput checks the i-th output's metadata against its on-chain commitment, returning
// the commitment (for the aggregate ZK-proof check) after validating the cleartext token matches.
func (s *IssueService) verifyIssueOutput(ctx context.Context, action *issue.Action, i int, om *driver.IssueOutputMetadata, pp *setup.PublicParams) (*math.G1, error) {
	if om == nil || len(om.OutputMetadata) == 0 {
		return nil, errors.Errorf("missing output metadata for output index [%d]", i)
	}
	// token information in cleartext
	metadata := &token2.Metadata{}
	if err := metadata.Deserialize(om.OutputMetadata, pp.Curve); err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling metadata")
	}
	if err := metadata.Validate(true); err != nil {
		return nil, errors.Wrap(err, "invalid metadata")
	}

	// check that token info matches output.
	// If so, return token in cleartext. Else return an error.
	tok, err := action.Outputs[i].ToClear(metadata, pp)
	if err != nil {
		return nil, errors.Wrap(err, "failed getting token in the clear")
	}
	s.Logger.DebugfContext(ctx, "transfer output [%s,%s,%s]", tok.Type, tok.Quantity, driver.Identity(tok.Owner))

	return action.Outputs[i].Data, nil
}

// VerifyIssue checks if the outputs of an IssueAction match the passed metadata
func (s *IssueService) VerifyIssue(ctx context.Context, ia driver.IssueAction, outputMetadata []*driver.IssueOutputMetadata) error {
	// prepare
	if ia == nil {
		return errors.Errorf("nil action")
	}
	action, ok := ia.(*issue.Action)
	if !ok {
		return errors.Errorf("expected *zkatdlog.IssueAction")
	}
	if err := action.Validate(); err != nil {
		return errors.Wrap(err, "invalid action")
	}
	if len(action.Outputs) != len(outputMetadata) {
		return errors.Errorf("number of outputs [%d] does not match number of metadata entries [%d]", len(action.Outputs), len(outputMetadata))
	}

	// check the metadata and extract the commitment
	pp := s.PublicParametersManager.PublicParams()
	coms := make([]*math.G1, len(action.Outputs))
	for i := range len(action.Outputs) {
		com, err := s.verifyIssueOutput(ctx, action, i, outputMetadata[i], pp)
		if err != nil {
			return err
		}
		coms[i] = com
	}

	// check the proof
	verifier, err := issue.NewVerifier(coms, pp, action.ProofType)
	if err != nil {
		return errors.Wrap(err, "failed to verify issue proof")
	}
	if err := verifier.Verify(action.GetProof()); err != nil {
		return errors.Wrap(err, "failed to verify issue proof")
	}

	return nil
}

// DeserializeIssueAction un-marshals raw bytes into a zkatdlog IssueAction
func (s *IssueService) DeserializeIssueAction(raw []byte) (driver.IssueAction, error) {
	issue := &issue.Action{}
	err := issue.Deserialize(raw, s.PublicParametersManager.PublicParams().Curve)
	if err != nil {
		return nil, errors.Wrap(err, "failed to deserialize issue action")
	}

	return issue, nil
}
