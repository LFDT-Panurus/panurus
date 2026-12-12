/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1

import (
	"bytes"
	"context"

	"github.com/LFDT-Panurus/panurus/token/core/common"
	"github.com/LFDT-Panurus/panurus/token/core/common/meta"
	v1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

type IssueService struct {
	PublicParamsManager driver.PublicParamsManager
	WalletService       driver.WalletService
	Deserializer        driver.Deserializer
	// Limits, if non-nil, overrides the default resource limits enforced by DeserializeIssueAction.
	Limits *utils.ResourceLimits
}

func NewIssueService(publicParamsManager driver.PublicParamsManager, walletService driver.WalletService, deserializer driver.Deserializer) *IssueService {
	return &IssueService{PublicParamsManager: publicParamsManager, WalletService: walletService, Deserializer: deserializer}
}

// Issue returns an IssueAction as a function of the passed arguments
// Issue also returns a serialization OutputMetadata associated with issued tokens
// and the identity of the issuer
func (s *IssueService) Issue(ctx context.Context, issuerIdentity driver.Identity, tokenType token2.Type, values []uint64, owners [][]byte, opts *driver.IssueOptions) (driver.IssueAction, *driver.IssueMetadata, error) {
	if err := validateIssueArgs(issuerIdentity, tokenType, values, owners, opts); err != nil {
		return nil, nil, err
	}

	precision := s.PublicParamsManager.PublicParameters().Precision()
	var outs []*v1.Output
	var outputsMetadata []*driver.IssueOutputMetadata
	for i, v := range values {
		out, outputMetadata, err := s.issueOutput(ctx, i, v, owners[i], tokenType, issuerIdentity, precision)
		if err != nil {
			return nil, nil, err
		}
		outs = append(outs, out)
		outputsMetadata = append(outputsMetadata, outputMetadata)
	}
	issuerAuditInfo, err := s.Deserializer.GetAuditInfo(ctx, issuerIdentity, s.WalletService)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to get audit info for issuer identity")
	}

	action := &v1.IssueAction{
		Issuer:  issuerIdentity,
		Outputs: outs,
	}
	// add issuer action's metadata
	if opts != nil {
		action.Metadata = meta.IssueActionMetadata(opts.Attributes)
	}

	meta := &driver.IssueMetadata{
		Issuer: driver.AuditableIdentity{
			Identity:  issuerIdentity,
			AuditInfo: issuerAuditInfo,
		},
		Inputs:       nil,
		Outputs:      outputsMetadata,
		ExtraSigners: nil,
	}

	return action, meta, nil
}

// validateIssueArgs checks the arguments passed to Issue: issuer identity, token type, and values
// must be defined, values and owners must have equal length with every recipient non-empty, and
// token upgrades are not supported.
func validateIssueArgs(issuerIdentity driver.Identity, tokenType token2.Type, values []uint64, owners [][]byte, opts *driver.IssueOptions) error {
	for _, owner := range owners {
		// a recipient cannot be empty
		if len(owner) == 0 {
			return errors.Errorf("all recipients should be defined")
		}
	}

	if issuerIdentity.IsNone() {
		return errors.Errorf("issuer identity should be defined")
	}
	if len(tokenType) == 0 {
		return errors.Errorf("token type should be defined")
	}
	if len(values) == 0 {
		return errors.Errorf("values should be defined")
	}
	if len(values) != len(owners) {
		return errors.Errorf("number of values [%d] does not match number of owners [%d]", len(values), len(owners))
	}
	if opts != nil {
		if opts.TokensUpgradeRequest != nil {
			return errors.Errorf("redeem during issue is not supported")
		}
	}

	return nil
}

// issueOutput builds the i-th output of an issue action, of value v owned by owner, together with
// its metadata (serialized output metadata, owner audit info and auditable receivers).
func (s *IssueService) issueOutput(ctx context.Context, i int, v uint64, owner []byte, tokenType token2.Type, issuerIdentity driver.Identity, precision uint64) (*v1.Output, *driver.IssueOutputMetadata, error) {
	q, err := token2.UInt64ToQuantity(v, precision)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to convert [%d] to quantity of precision [%d]", v, precision)
	}
	out := &v1.Output{
		Owner:    owner,
		Type:     tokenType,
		Quantity: q.Hex(),
	}

	outputMetadata := &v1.OutputMetadata{
		Issuer: issuerIdentity,
	}
	outputMetadataRaw, err := outputMetadata.Serialize()
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed serializing token information")
	}
	auditInfo, err := s.Deserializer.GetAuditInfo(ctx, owner, s.WalletService)
	if err != nil {
		return nil, nil, err
	}
	receivers, err := common.AuditableRecipients(ctx, s.Deserializer, s.WalletService, owner)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed getting receivers of issue output [%d]", i)
	}

	return out, &driver.IssueOutputMetadata{
		OutputMetadata:  outputMetadataRaw,
		OutputAuditInfo: auditInfo,
		Receivers:       receivers,
	}, nil
}

// VerifyIssue checks if the outputs of an IssueAction match the passed tokenInfos
func (s *IssueService) VerifyIssue(ctx context.Context, ia driver.IssueAction, metadata []*driver.IssueOutputMetadata) error {
	if ia == nil {
		return errors.Errorf("nil issue action")
	}
	action, ok := ia.(*v1.IssueAction)
	if !ok {
		return errors.Errorf("expected *actions.IssueAction, got [%T]", ia)
	}
	if err := action.Validate(); err != nil {
		return errors.Wrap(err, "invalid action")
	}
	if len(action.Outputs) != len(metadata) {
		return errors.Errorf("number of outputs [%d] does not match number of metadata entries [%d]", len(action.Outputs), len(metadata))
	}

	precision := s.PublicParamsManager.PublicParameters().Precision()
	zero := token2.NewZeroQuantity(precision)
	for i, out := range action.Outputs {
		om := metadata[i] // #nosec G602 -- lengths already checked equal above
		if err := s.verifyIssueOutput(ctx, i, out, om, action.Issuer, zero, precision); err != nil {
			return err
		}
	}

	return nil
}

// verifyIssueOutput checks the i-th output of an issue action against its metadata om: the
// output must have a non-zero quantity and, when metadata is present, the metadata must name the
// action's issuer and carry receivers whose audit info matches their identities.
func (s *IssueService) verifyIssueOutput(ctx context.Context, i int, out *v1.Output, om *driver.IssueOutputMetadata, issuer driver.Identity, zero token2.Quantity, precision uint64) error {
	q, err := token2.ToQuantity(out.Quantity, precision)
	if err != nil {
		return errors.Wrapf(err, "failed parsing output quantity [%s]", out.Quantity)
	}
	if q.Cmp(zero) == 0 {
		return errors.Errorf("output [%d] has zero quantity", i)
	}

	// Metadata for an output can be legitimately absent here: a TokenRequest received
	// over the wire may have been filtered by enrollment ID before reaching us (see
	// Metadata.FilterBy), in which case outputs we are not a receiver of carry a nil
	// entry. Treat absent metadata as "nothing to verify from our vantage point" rather
	// than as a validation failure, mirroring the analogous check in VerifyTransfer.
	if om == nil || len(om.OutputMetadata) == 0 {
		return nil
	}
	outputMetadata := &v1.OutputMetadata{}
	if err := outputMetadata.Deserialize(om.OutputMetadata); err != nil {
		return errors.Wrapf(err, "failed unmarshalling metadata for output [%d]", i)
	}
	if !driver.Identity(outputMetadata.Issuer).Equal(issuer) {
		return errors.Errorf("issuer in metadata for output [%d] does not match issuer in action", i)
	}

	if len(om.Receivers) == 0 {
		return errors.Errorf("missing receivers metadata for output [%d]", i)
	}

	return verifyOutputReceivers(ctx, s.Deserializer, i, out.Owner, om.Receivers)
}

// verifyOutputReceivers checks that the receivers listed in metadata match the recipients
// extracted from owner and that each receiver's audit info matches its identity.
func verifyOutputReceivers(ctx context.Context, des driver.Deserializer, outputIndex int, owner driver.Identity, receivers []*driver.AuditableIdentity) error {
	recipients, err := des.Recipients(owner)
	if err != nil {
		return errors.Wrapf(err, "failed extracting recipients from owner of output [%d]", outputIndex)
	}
	if len(receivers) != len(recipients) {
		return errors.Errorf("output [%d] has [%d] recipients but metadata has [%d] receivers", outputIndex, len(recipients), len(receivers))
	}
	for j, receiver := range receivers {
		if receiver == nil {
			return errors.Errorf("nil receiver at index [%d] for output [%d]", j, outputIndex)
		}
		if len(receiver.Identity) == 0 || !bytes.Equal(recipients[j], receiver.Identity) {
			return errors.Errorf("receiver [%d] in metadata for output [%d] does not match output owner recipient", j, outputIndex)
		}
		if err := des.MatchIdentity(ctx, receiver.Identity, receiver.AuditInfo); err != nil {
			return errors.Wrapf(err, "failed matching audit info for receiver of output [%d]", outputIndex)
		}
	}

	return nil
}

// DeserializeIssueAction un-marshals the passed bytes into an IssueAction
// If unmarshalling fails, then DeserializeIssueAction returns an error
func (s *IssueService) DeserializeIssueAction(raw []byte) (driver.IssueAction, error) {
	issue := &v1.IssueAction{}
	if s.Limits != nil {
		issue.SetLimits(*s.Limits)
	}
	if err := issue.Deserialize(raw); err != nil {
		return nil, errors.Wrap(err, "failed deserializing issue action")
	}

	return issue, nil
}
