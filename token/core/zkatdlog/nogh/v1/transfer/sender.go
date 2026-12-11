/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import (
	"context"

	math "github.com/IBM/mathlib"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var logger = logging.MustGetLogger()

// SigningIdentity signs TokenRequest
//
//go:generate counterfeiter -test -o fake_signing_identity_test.go -fake-name SigningIdentity . SigningIdentity
type SigningIdentity interface {
	driver.SigningIdentity
}

// Sender produces a signed TokenRequest for a transfer operation.
type Sender struct {
	// Signers is an array of Signers that matches the owners of the inputs
	// to be spent in the transfer action.
	Signers []driver.Signer
	// Inputs are the tokens to be spent in the transfer.
	Inputs []*token.Token
	// InputIDs are the identifiers of the Inputs to be spent.
	InputIDs []*token2.ID
	// InputInformation contains the openings (metadata) of the inputs to be spent.
	InputInformation []*token.Metadata
	// PublicParams refers to the public cryptographic parameters to be used
	// to produce the TokenRequest.
	PublicParams *v1.PublicParams
}

// NewSender returns a new Sender instance.
func NewSender(signers []driver.Signer, tokens []*token.Token, ids []*token2.ID, inf []*token.Metadata, pp *v1.PublicParams) (*Sender, error) {
	if (signers != nil && len(signers) != len(tokens)) || len(tokens) != len(inf) || len(ids) != len(inf) {
		return nil, errMismatchedTokensOpenings
	}

	return &Sender{Signers: signers, Inputs: tokens, InputIDs: ids, InputInformation: inf, PublicParams: pp}, nil
}

// GenerateZKTransfer produces a Transfer Action and the corresponding metadata
// (openings) for the newly created outputs.
func (s *Sender) GenerateZKTransfer(ctx context.Context, values []uint64, owners [][]byte) (*Action, []*token.Metadata, error) {
	if len(values) != len(owners) {
		return nil, nil, errors.Wrapf(errMismatchedValuesRecipients, "cannot generate transfer: number of values [%d] does not match number of recipients [%d]", len(values), len(owners))
	}
	if len(s.InputInformation) == 0 {
		return nil, nil, errors.Wrap(errInvalidInputs, "cannot generate transfer: no inputs")
	}
	for i, input := range s.Inputs {
		if input == nil {
			return nil, nil, errors.Wrapf(errEmptyInputToken, "cannot generate transfer: input [%d]", i)
		}
	}
	for i, inf := range s.InputInformation {
		if inf == nil {
			return nil, nil, errors.Wrapf(errInvalidTokenWitness, "cannot generate transfer: nil metadata for input [%d]", i)
		}
	}
	logger.DebugfContext(ctx, "Get token data for %d inputs", len(s.Inputs))
	in := getTokenData(s.Inputs)
	intw := make([]*token.Metadata, len(s.InputInformation))
	for i := range len(s.InputInformation) {
		if s.InputInformation[0].Type != s.InputInformation[i].Type {
			return nil, nil, errMismatchedTokenTypes
		}
		intw[i] = &token.Metadata{
			Value:          s.InputInformation[i].Value,
			Type:           s.InputInformation[i].Type,
			BlindingFactor: s.InputInformation[i].BlindingFactor,
			Randomness:     s.InputInformation[i].Randomness,
			HashID:         s.InputInformation[i].HashID,
		}
	}
	logger.DebugfContext(ctx, "Get tokens with witness")
	out, outtw, err := token.GetTokensWithWitness(values, s.InputInformation[0].Type, s.PublicParams.PedersenGenerators, math.Curves[s.PublicParams.Curve], s.PublicParams.HashID)
	if err != nil {
		return nil, nil, errors.Wrap(err, "cannot generate transfer")
	}
	logger.DebugfContext(ctx, "Create new prover")
	prover, err := NewProver(intw, outtw, in, out, s.PublicParams)
	if err != nil {
		return nil, nil, errors.Wrap(err, "cannot generate transfer")
	}
	logger.DebugfContext(ctx, "Prove")
	proof, err := prover.Prove()
	if err != nil {
		return nil, nil, errors.Wrap(err, "cannot generate zero-knowledge proof for transfer")
	}

	logger.DebugfContext(ctx, "Create new transfer")
	transfer, err := NewAction(s.InputIDs, s.Inputs, out, owners, proof, prover.RangeProofType())
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to produce transfer action")
	}
	inf := make([]*token.Metadata, len(owners))
	for i := range inf {
		inf[i] = &token.Metadata{
			Type:           s.InputInformation[0].Type,
			Value:          outtw[i].Value,
			BlindingFactor: outtw[i].BlindingFactor,
			Randomness:     outtw[i].Randomness,
			HashID:         outtw[i].HashID,
		}
	}

	return transfer, inf, nil
}

// SignTokenActions produces a signature for each input spent by the Sender.
func (s *Sender) SignTokenActions(raw []byte) ([][]byte, error) {
	signatures := make([][]byte, len(s.Signers))
	var err error
	for i := range signatures {
		signatures[i], err = s.Signers[i].Sign(raw)
		if err != nil {
			return nil, errors.Wrap(err, "failed to sign token requests")
		}
	}

	return signatures, nil
}

// getTokenData extracts the cryptographic data (commitments) from the provided tokens.
func getTokenData(tokens []*token.Token) []*math.G1 {
	tokenData := make([]*math.G1, len(tokens))
	for i := range tokens {
		tokenData[i] = tokens[i].Data
	}

	return tokenData
}
