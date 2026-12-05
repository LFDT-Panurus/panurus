/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package actions

import (
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/protos-go/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/driver"
	driverv1 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/services/utils/protos"
	"github.com/LFDT-Panurus/panurus/token/services/utils/slices"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"google.golang.org/protobuf/proto"
)

const ProtocolV1 = 1

type TransferActionInput struct {
	// identifier of token to be transferred
	ID *token.ID
	// Output is the input transferred
	Input *Output
}

func (a *TransferActionInput) ToProtos() (*actions.TransferActionInput, error) {
	var id *driverv1.TokenID
	if a.ID != nil {
		id = &driverv1.TokenID{
			TxId:  a.ID.TxId,
			Index: a.ID.Index,
		}
	}
	var input *actions.Token
	if a.Input != nil {
		input = &actions.Token{
			Owner:    a.Input.Owner,
			Type:     string(a.Input.Type),
			Quantity: a.Input.Quantity,
		}
	}

	return &actions.TransferActionInput{
		TokenId: id,
		Input:   input,
	}, nil
}

// FromProtos populates the TransferActionInput from its protobuf representation.
// It returns an error if the passed input is nil. Any previously set ID or Input
// is cleared, so a reused TransferActionInput never retains stale fields.
func (a *TransferActionInput) FromProtos(input *actions.TransferActionInput) error {
	if input == nil {
		return errors.Errorf("cannot deserialize transfer action input: nil input")
	}
	a.ID = nil
	a.Input = nil
	if input.TokenId != nil {
		a.ID = &token.ID{
			TxId:  input.TokenId.TxId,
			Index: input.TokenId.Index,
		}
	}
	if input.Input != nil {
		a.Input = &Output{
			Owner:    input.Input.Owner,
			Type:     token.Type(input.Input.Type),
			Quantity: input.Input.Quantity,
		}
	}

	return nil
}

// TransferAction encodes a fabtoken transfer
type TransferAction struct {
	Inputs []*TransferActionInput
	// outputs to be created as a result of the transfer
	Outputs []*Output
	// Metadata contains the transfer action's metadata
	Metadata map[string][]byte
	// Issuer contains the identity of the issuer to sign the transfer action
	Issuer driver.Identity

	limits *utils.ResourceLimits
}

// SetLimits configures the resource limits enforced by Validate and Deserialize.
func (t *TransferAction) SetLimits(limits utils.ResourceLimits) {
	t.limits = &limits
}

// effectiveLimits returns the configured limits, or the defaults if none were set.
func (t *TransferAction) effectiveLimits() utils.ResourceLimits {
	if t.limits == nil {
		return utils.DefaultResourceLimits()
	}

	return *t.limits
}

func (t *TransferAction) NumInputs() int {
	return len(t.Inputs)
}

// NumOutputs returns the number of outputs in an TransferAction
func (t *TransferAction) NumOutputs() int {
	return len(t.Outputs)
}

// GetSerializedOutputs returns the serialization of the outputs in a TransferAction
func (t *TransferAction) GetSerializedOutputs() ([][]byte, error) {
	var res [][]byte
	for k, output := range t.Outputs {
		if output == nil {
			return nil, errors.Errorf("cannot serialize transfer action outputs: nil output at index [%d]", k)
		}
		ser, err := output.Serialize()
		if err != nil {
			return nil, errors.Errorf("failed to serialize output [%d] in transfer action", k)
		}
		res = append(res, ser)
	}

	return res, nil
}

// GetOutputs returns the outputs in a TransferAction
func (t *TransferAction) GetOutputs() []driver.Output {
	var res []driver.Output
	for _, output := range t.Outputs {
		res = append(res, output)
	}

	return res
}

// IsRedeemAt returns true if the output at the specified index is a redeemed output.
// Out-of-bounds indices and nil outputs return false.
func (t *TransferAction) IsRedeemAt(index int) bool {
	if index < 0 || index >= len(t.Outputs) || t.Outputs[index] == nil {
		return false
	}

	return t.Outputs[index].IsRedeem()
}

// IsRedeem checks if this action is a Redeem Transfer.
// Nil output entries are skipped.
func (t *TransferAction) IsRedeem() bool {
	for _, output := range t.Outputs {
		if output != nil && output.IsRedeem() {
			return true
		}
	}

	return false
}

// IsGraphHiding returns false, indicating that fabtoken does not hide the transaction graph
func (t *TransferAction) IsGraphHiding() bool {
	return false
}

// SerializeOutputAt marshals the output at the specified index in TransferAction.
// It returns an error if the index is out of bounds or the output at that index is nil.
func (t *TransferAction) SerializeOutputAt(index int) ([]byte, error) {
	if index < 0 || index >= len(t.Outputs) {
		return nil, errors.Errorf("failed to serialize output in transfer action: it does not exist, index [%d] out of bounds (len=%d)", index, len(t.Outputs))
	}
	if t.Outputs[index] == nil {
		return nil, errors.Errorf("failed to serialize output in transfer action: nil output at index [%d]", index)
	}

	return t.Outputs[index].Serialize()
}

// GetInputs returns inputs of the TransferAction.
// The entry corresponding to a nil input is nil.
func (t *TransferAction) GetInputs() []*token.ID {
	res := make([]*token.ID, len(t.Inputs))
	for i, input := range t.Inputs {
		if input != nil {
			res[i] = input.ID
		}
	}

	return res
}

// GetSerializedInputs returns the serialization of the tokens spent by the TransferAction.
// It returns an error if an input, or the token it carries, is nil.
func (t *TransferAction) GetSerializedInputs() ([][]byte, error) {
	var res [][]byte
	for k, input := range t.Inputs {
		if input == nil {
			return nil, errors.Errorf("cannot serialize transfer action inputs: nil input at index [%d]", k)
		}
		if input.Input == nil {
			return nil, errors.Errorf("cannot serialize transfer action inputs: nil token in input at index [%d]", k)
		}
		r, err := input.Input.Serialize()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to serialize input [%d] in transfer action", k)
		}
		res = append(res, r)
	}

	return res, nil
}

func (t *TransferAction) GetSerialNumbers() []string {
	return nil
}

// GetMetadata returns the transfer action's metadata
func (t *TransferAction) GetMetadata() map[string][]byte {
	return t.Metadata
}

// GetIssuer returns the issuer to sign the transaction
func (t *TransferAction) GetIssuer() driver.Identity {
	return t.Issuer
}

var _ driver.TransferInputOwnersProvider = (*TransferAction)(nil)

// GetInputOwners returns the owner identity of each input token in this action.
func (t *TransferAction) GetInputOwners() []driver.Identity {
	owners := make([]driver.Identity, len(t.Inputs))
	for i, in := range t.Inputs {
		if in != nil && in.Input != nil {
			owners[i] = in.Input.Owner
		}
	}

	return owners
}

func (t *TransferAction) Validate() error {
	if len(t.Inputs) == 0 {
		return errors.Errorf("invalid number of token inputs, expected at least 1")
	}
	limits := t.effectiveLimits()
	if len(t.Inputs) > limits.MaxInputs {
		return errors.Wrapf(ErrTooManyInputs, "limit [%d]", limits.MaxInputs)
	}
	for i, in := range t.Inputs {
		if err := validateTransferInput(i, in); err != nil {
			return err
		}
	}
	if len(t.Outputs) > limits.MaxOutputs {
		return errors.Wrapf(ErrTooManyOutputs, "limit [%d]", limits.MaxOutputs)
	}
	for i, out := range t.Outputs {
		if err := validateTransferOutput(i, out); err != nil {
			return err
		}
	}
	if err := checkMetadataLimits(t.Metadata, limits.MaxMetadataEntries, limits.MaxMetadataKeyBytes, limits.MaxMetadataValueBytes); err != nil {
		return err
	}
	// The following check must happen only if the public parameters contain issuers.
	// The validator enforces the signature of an issuer only in that case.
	// if t.IsRedeem() && (t.Issuer == nil) {
	// 	return ErrMissingIssuer
	// }

	return nil
}

// validateTransferInput checks that the i-th input of a transfer action is well-formed: it must
// carry a non-empty ID and a valid token.
func validateTransferInput(i int, in *TransferActionInput) error {
	if in == nil {
		return errors.Errorf("invalid input at index [%d], empty input", i)
	}
	if in.ID == nil {
		return errors.Errorf("invalid input's ID at index [%d], it is empty", i)
	}
	if len(in.ID.TxId) == 0 {
		return errors.Errorf("invalid input's ID at index [%d], tx id is empty", i)
	}
	if in.Input == nil {
		return errors.Errorf("invalid input's token at index [%d], empty token", i)
	}
	if err := in.Input.Validate(true); err != nil {
		return errors.Wrapf(err, "invalid input token at index [%d]", i)
	}

	return nil
}

// validateTransferOutput checks that the i-th output of a transfer action is non-nil and has a
// non-empty type and quantity.
func validateTransferOutput(i int, out *Output) error {
	if out == nil {
		return errors.Errorf("invalid output at index [%d], empty output", i)
	}
	if len(out.Type) == 0 {
		return errors.Errorf("invalid output's type at index [%d], output type is empty", i)
	}
	if len(out.Quantity) == 0 {
		return errors.Errorf("invalid output's quantity at index [%d], output quantity is empty", i)
	}

	return nil
}

func (t *TransferAction) ExtraSigners() []driver.Identity {
	return nil
}

// Serialize marshals TransferAction
func (t *TransferAction) Serialize() ([]byte, error) {
	// inputs
	inputs, err := protos.ToProtosSlice[actions.TransferActionInput, *TransferActionInput](t.Inputs)
	if err != nil {
		return nil, errors.Wrap(err, "failed to serialize inputs")
	}

	// outputs
	outputs, err := protos.ToProtosSliceFunc(t.Outputs, func(output *Output) (*actions.TransferActionOutput, error) {
		return &actions.TransferActionOutput{
			Token: &actions.Token{
				Owner:    output.Owner,
				Type:     string(output.Type),
				Quantity: output.Quantity,
			},
		}, nil
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to serialize outputs")
	}

	var issuer *driverv1.Identity
	if t.Issuer != nil {
		issuer = &driverv1.Identity{
			Raw: t.Issuer.Bytes(),
		}
	}

	action := &actions.TransferAction{
		Version:  ProtocolV1,
		Inputs:   inputs,
		Outputs:  outputs,
		Metadata: t.Metadata,
		Issuer:   issuer,
	}

	return proto.Marshal(action)
}

// Deserialize un-marshals TransferAction
func (t *TransferAction) Deserialize(raw []byte) error {
	action := &actions.TransferAction{}
	err := proto.Unmarshal(raw, action)
	if err != nil {
		return errors.Wrap(err, "failed to deserialize transfer action")
	}

	// assert version
	if action.Version != ProtocolV1 {
		return errors.Errorf("invalid transfer version, expected [%d], got [%d]", ProtocolV1, action.Version)
	}

	// enforce resource limits before any allocation proportional to attacker-controlled counts
	limits := t.effectiveLimits()
	if len(action.Inputs) > limits.MaxInputs {
		return errors.Wrapf(ErrTooManyInputs, "limit [%d]", limits.MaxInputs)
	}
	if len(action.Outputs) > limits.MaxOutputs {
		return errors.Wrapf(ErrTooManyOutputs, "limit [%d]", limits.MaxOutputs)
	}
	if err := checkMetadataLimits(action.Metadata, limits.MaxMetadataEntries, limits.MaxMetadataKeyBytes, limits.MaxMetadataValueBytes); err != nil {
		return err
	}

	// inputs
	t.Inputs = slices.GenericSliceOfPointers[TransferActionInput](len(action.Inputs))
	if err := protos.FromProtosSlice(action.Inputs, t.Inputs); err != nil {
		return errors.Wrap(err, "failed unmarshalling transfer inputs")
	}

	// outputs
	t.Outputs = make([]*Output, len(action.Outputs))
	for j, output := range action.Outputs {
		if output == nil || output.Token == nil {
			continue
		}
		t.Outputs[j] = &Output{
			Owner:    output.Token.Owner,
			Type:     token.Type(output.Token.Type),
			Quantity: output.Token.Quantity,
		}
	}

	t.Metadata = action.Metadata
	t.Issuer = nil
	if action.Issuer != nil {
		t.Issuer = action.Issuer.Raw
	}

	return nil
}
