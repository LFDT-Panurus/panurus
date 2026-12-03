/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/csp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// CSPProof is a zero-knowledge proof that shows that a Transfer Action is valid.
// It ensures that:
// 1. Inputs and outputs have the same total value.
// 2. Inputs and outputs have the same token type.
// 3. Output values are within the authorized range (to prevent overflows).
type CSPProof struct {
	// TypeAndSum is a cSPProof that inputs and outputs have the same total value and token type.
	TypeAndSum *TypeAndSumProof
	// RangeCorrectness is a cSPProof that the outputs have values in the authorized range.
	RangeCorrectness *csp.RangeCorrectness
}

// Serialize marshals the CSPProof to bytes.
func (p *CSPProof) Serialize() ([]byte, error) {
	return asn1.Marshal[asn1.Serializer](p.TypeAndSum, p.RangeCorrectness)
}

// Deserialize unmarshals the CSPProof from bytes and validates it: every element must be non-nil and on curve.
func (p *CSPProof) Deserialize(bytes []byte, curve math.CurveID) error {
	p.TypeAndSum = &TypeAndSumProof{}
	p.RangeCorrectness = &csp.RangeCorrectness{}

	if err := asn1.Unmarshal[asn1.Serializer](bytes, p.TypeAndSum, p.RangeCorrectness); err != nil {
		return err
	}

	return p.Validate(curve)
}

// Validate ensures the cSPProof components are present and well-formed.
func (p *CSPProof) Validate(curve math.CurveID) error {
	if p.TypeAndSum == nil {
		return errors.Join(ErrMissingTypeAndSumProof, ErrInvalidTransferProof)
	}
	if err := p.TypeAndSum.Validate(curve); err != nil {
		return errors.Join(err, ErrInvalidSumAndTypeProof, ErrInvalidTransferProof)
	}
	if p.RangeCorrectness == nil {
		return nil
	}
	err := p.RangeCorrectness.Validate(curve)
	if err != nil {
		return errors.Join(err, ErrInvalidRangeProof, ErrInvalidTransferProof)
	}

	return nil
}

// CSPBasedProver produces a zero-knowledge proof that a Transfer Action is valid.
type CSPBasedProver struct {
	PP               *v1.PublicParams
	TypeAndSum       *TypeAndSumProver
	RangeCorrectness *csp.RangeCorrectnessProver
}

// NewCSPBasedProver returns a new CSPBasedProver instance.
func NewCSPBasedProver(inputWitness, outputWitness []*token.Metadata, inputs, outputs []*math.G1, pp *v1.PublicParams) (*CSPBasedProver, error) {
	if len(inputWitness) == 0 {
		return nil, errors.Wrap(ErrInvalidInputs, "cannot create CSP-based prover: no input witnesses")
	}
	c := math.Curves[pp.Curve]
	p := &CSPBasedProver{PP: pp}
	inW := make([]*token.Metadata, len(inputWitness))
	outW := make([]*token.Metadata, len(outputWitness))
	for i := range inputWitness {
		if inputWitness[i] == nil || inputWitness[i].BlindingFactor == nil {
			return nil, ErrInvalidTokenWitness
		}
		inW[i] = inputWitness[i].Clone()
	}
	values := make([]uint64, len(outputWitness))
	blindingFactors := make([]*math.Zr, len(outputWitness))
	// commit to the type of inputs and outputs
	commitmentToType := pp.PedersenGenerators[0].Mul(c.HashToZr([]byte(inputWitness[0].Type)))

	rand, err := c.Rand()
	if err != nil {
		return nil, err
	}
	typeBF := c.NewRandomZr(rand)
	for i := range outputWitness {
		if outputWitness[i] == nil || outputWitness[i].BlindingFactor == nil || outputWitness[i].Value == nil {
			return nil, ErrInvalidTokenWitness
		}
		outW[i] = outputWitness[i].Clone()
		values[i], err = outW[i].Value.Uint()
		if err != nil {
			return nil, errors.Wrapf(ErrInvalidTokenWitnessValue, "invalid token witness values [%s]", err)
		}
		blindingFactors[i] = c.ModSub(outW[i].BlindingFactor, typeBF, c.GroupOrder)
	}
	commitmentToType.Add(pp.PedersenGenerators[2].Mul(typeBF))

	tsWitness, err := NewTypeAndSumWitness(typeBF, inW, outW, c)
	if err != nil {
		return nil, err
	}
	p.TypeAndSum = NewTypeAndSumProver(tsWitness, pp.PedersenGenerators, inputs, outputs, commitmentToType, c).WithHashSuite(suite)

	// check if this is an ownership transfer
	// if so, skip range proof, well-formedness proof is enough
	if len(inputWitness) != 1 || len(outputWitness) != 1 {
		coms := make([]*math.G1, len(outputs))
		// The range prover takes as input commitments outputs[i]/commitmentToType
		for i := range outputs {
			if outputs[i] == nil {
				return nil, ErrEmptyOutputToken
			}
			coms[i] = outputs[i].Copy()
			coms[i].Sub(commitmentToType)
		}
		p.RangeCorrectness = csp.NewRangeCorrectnessProver(
			coms,
			values,
			blindingFactors,
			pp.PedersenGenerators[1:],
			pp.CSPRangeProofParams.LeftGenerators,
			pp.CSPRangeProofParams.RightGenerators,
			pp.CSPRangeProofParams.BitLength,
			math.Curves[pp.Curve],
			pp.ExecutorProvider,
		)
	}

	return p, nil
}

// Prove produces a serialized zero-knowledge Proof.
func (p *CSPBasedProver) Prove() ([]byte, error) {
	var tsProof *TypeAndSumProof
	var rangeProof *csp.RangeCorrectness
	if p.RangeCorrectness != nil {
		// The range proofs are NIZKs of the transfer proof: they get their own fresh root.
		rcRoot, err := newTransferTranscript(p.PP, rp.CSPRangeProofType, p.TypeAndSum.Inputs, p.TypeAndSum.Outputs)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to generate range proof for transfer")
		}
		rangeProof, err = p.RangeCorrectness.WithTranscript(rcRoot).Prove()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to generate range proof for transfer")
		}
	}

	// TypeAndSum is a NIZK of the transfer proof: it gets its own fresh root.
	root, err := newTransferTranscript(p.PP, rp.CSPRangeProofType, p.TypeAndSum.Inputs, p.TypeAndSum.Outputs)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to generate transfer proof")
	}
	tsProof, err = p.TypeAndSum.WithTranscript(root).Prove()
	if err != nil {
		return nil, errors.Wrapf(err, "failed to generate transfer proof")
	}

	proof := &CSPProof{
		TypeAndSum:       tsProof,
		RangeCorrectness: rangeProof,
	}

	return proof.Serialize()
}

func (p *CSPBasedProver) RangeProofType() rp.ProofType {
	return rp.CSPRangeProofType
}

// CSPVerifier verifies if a Transfer Action is valid.
type CSPVerifier struct {
	PP               *v1.PublicParams
	TypeAndSum       *TypeAndSumVerifier
	RangeCorrectness *csp.RangeCorrectnessVerifier
}

// NewCSPVerifier returns a new CSPVerifier instance.
func NewCSPVerifier(inputs, outputs []*math.G1, pp *v1.PublicParams) *CSPVerifier {
	suite := pp.HashSuite()
	// check if this is an ownership transfer (1 input, 1 output)
	// if so, skip range proof as well-formedness proof is sufficient.
	var rangeCorrectness *csp.RangeCorrectnessVerifier
	if len(inputs) != 1 || len(outputs) != 1 {
		rangeCorrectness = csp.NewRangeCorrectnessVerifier(
			pp.PedersenGenerators[1:],
			pp.CSPRangeProofParams.LeftGenerators,
			pp.CSPRangeProofParams.RightGenerators,
			pp.CSPRangeProofParams.BitLength,
			math.Curves[pp.Curve],
			pp.ExecutorProvider,
		)
	}

	return &CSPVerifier{
		PP:               pp,
		TypeAndSum:       NewTypeAndSumVerifier(pp.PedersenGenerators, inputs, outputs, math.Curves[pp.Curve]).WithHashSuite(suite),
		RangeCorrectness: rangeCorrectness,
	}
}

// Verify checks the validity of a serialized Proof.
func (v *CSPVerifier) Verify(proofRaw []byte) error {
	proof := CSPProof{}
	err := proof.Deserialize(proofRaw, v.PP.Curve)
	if err != nil {
		return errors.Wrap(err, "invalid transfer proof")
	}

	// verify well-formedness of inputs and outputs (type and sum); TypeAndSum is a NIZK of the
	// transfer proof and gets its own fresh root
	root, err := newTransferTranscript(v.PP, rp.CSPRangeProofType, v.TypeAndSum.Inputs, v.TypeAndSum.Outputs)
	if err != nil {
		return errors.Wrap(err, "invalid transfer proof")
	}
	tspErr := v.TypeAndSum.WithTranscript(root).Verify(proof.TypeAndSum)
	if tspErr != nil {
		return errors.Wrap(tspErr, "invalid transfer proof")
	}

	// verify range proof if necessary
	if v.RangeCorrectness != nil {
		if proof.RangeCorrectness == nil {
			return ErrMissingRangeProof
		} else {
			commitmentToType := proof.TypeAndSum.CommitmentToType.Copy()
			coms := make([]*math.G1, len(v.TypeAndSum.Outputs))
			for i := range len(v.TypeAndSum.Outputs) {
				coms[i] = v.TypeAndSum.Outputs[i].Copy()
				coms[i].Sub(commitmentToType)
			}
			v.RangeCorrectness.Commitments = coms
			// The range proofs are NIZKs of the transfer proof: they get their own fresh root.
			rcRoot, err := newTransferTranscript(v.PP, rp.CSPRangeProofType, v.TypeAndSum.Inputs, v.TypeAndSum.Outputs)
			if err != nil {
				return errors.Wrap(err, "invalid transfer proof")
			}

			return v.RangeCorrectness.WithTranscript(rcRoot).Verify(proof.RangeCorrectness)
		}
	}

	return nil
}
