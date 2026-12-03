/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/bulletproof"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// BulletProof proves that an IssueAction is valid by demonstrating that all issued tokens
// have the same type and that their values are within the authorized range.
type BulletProof struct {
	// SameType is the proof that all issued tokens have the same type.
	SameType *SameType
	// RangeCorrectness is the proof that issued tokens have values in the authorized range.
	RangeCorrectness *bulletproof.RangeCorrectness
}

// Serialize marshals the BulletProof into its byte representation.
func (p *BulletProof) Serialize() ([]byte, error) {
	return asn1.Marshal[asn1.Serializer](p.SameType, p.RangeCorrectness)
}

// Deserialize unmarshals the BulletProof from its byte representation and validates it: every element must be non-nil and on curve.
func (p *BulletProof) Deserialize(bytes []byte, curve math.CurveID) error {
	p.SameType = &SameType{}
	p.RangeCorrectness = &bulletproof.RangeCorrectness{}

	if err := asn1.Unmarshal[asn1.Serializer](bytes, p.SameType, p.RangeCorrectness); err != nil {
		return errors.Join(ErrDeserializeProofFailed, err)
	}
	if err := p.SameType.Validate(curve); err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}
	if err := p.RangeCorrectness.Validate(curve); err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}

	return nil
}

// BulletProofProver produces a proof of validity for an IssueAction.
type BulletProofProver struct {
	// SameType is the prover for the same-type property.
	SameType *SameTypeProver
	// PP are the public parameters; their hash seeds the root transcripts.
	PP *v1.PublicParams
	// Tokens are the commitments to the issued tokens, part of the issue statement.
	Tokens []*math.G1
	// RangeCorrectness is the prover for the range correctness property.
	RangeCorrectness *bulletproof.RangeCorrectnessProver
}

// NewBulletProofProver instantiates a BulletProofProver for an issue action using the provided witnesses, tokens, and public parameters.
func NewBulletProofProver(tw []*token.Metadata, tokens []*math.G1, pp *v1.PublicParams) (*BulletProofProver, error) {
	if len(tw) == 0 {
		return nil, errors.Wrap(ErrInvalidInputs, "cannot create bulletproof prover: no token witnesses")
	}
	for i := range tw {
		if tw[i] == nil || tw[i].BlindingFactor == nil || tw[i].Value == nil {
			return nil, ErrInvalidTokenWitness
		}
	}
	for i := range tokens {
		if tokens[i] == nil {
			return nil, ErrNilOutputData
		}
	}
	c := math.Curves[pp.Curve]
	p := &BulletProofProver{PP: pp, Tokens: tokens}
	tokenType := c.HashToZr([]byte(tw[0].Type))
	commitmentToType := pp.PedersenGenerators[0].Mul(tokenType)

	rand, err := c.Rand()
	if err != nil {
		return nil, errors.Join(ErrGetIssueProverFailed, err)
	}
	typeBF := c.NewRandomZr(rand)
	commitmentToType.Add(pp.PedersenGenerators[2].Mul(typeBF))
	p.SameType = NewSameTypeProver(tw[0].Type, typeBF, commitmentToType, pp.PedersenGenerators, c).WithHashSuite(suite)

	values := make([]uint64, len(tw))
	blindingFactors := make([]*math.Zr, len(tw))
	for i := range tw {
		// tw[i] = tw[i].Clone()
		values[i], err = tw[i].Value.Uint()
		if err != nil {
			return nil, errors.Join(ErrInvalidTokenWitnessValues, err)
		}
		blindingFactors[i] = c.ModSub(tw[i].BlindingFactor, p.SameType.blindingFactor, c.GroupOrder)
	}
	coms := make([]*math.G1, len(tokens))
	for i := range tokens {
		coms[i] = tokens[i].Copy()
		coms[i].Sub(commitmentToType)
	}
	// The range prover takes commitments to values (tokens[i] / commitmentToType).
	p.RangeCorrectness = bulletproof.NewRangeCorrectnessProver(
		coms,
		values,
		blindingFactors,
		pp.PedersenGenerators[1:],
		pp.RangeProofParams.LeftGenerators,
		pp.RangeProofParams.RightGenerators,
		pp.RangeProofParams.P,
		pp.RangeProofParams.Q,
		pp.RangeProofParams.BitLength,
		pp.RangeProofParams.NumberOfRounds,
		math.Curves[pp.Curve],
		pp.ExecutorProvider,
	).WithHashSuite(suite)

	return p, nil
}

// Prove generates the zero-knowledge proof of validity.
func (p *BulletProofProver) Prove() ([]byte, error) {
	// Generate same-type proof, on its own fresh root of the issue proof.
	root, err := newIssueTranscript(p.PP, rp.RangeProofType, p.Tokens)
	if err != nil {
		return nil, errors.Join(ErrGenerateIssueProofFailed, err)
	}
	st, err := p.SameType.WithTranscript(root).Prove()
	if err != nil {
		return nil, errors.Join(ErrGenerateIssueProofFailed, err)
	}

	// Generate range correctness proof; the range proofs get their own fresh root.
	rcRoot, err := newIssueTranscript(p.PP, rp.RangeProofType, p.Tokens)
	if err != nil {
		return nil, errors.Join(ErrGenerateRangeProofFailed, err)
	}
	rc, err := p.RangeCorrectness.WithTranscript(rcRoot).Prove()
	if err != nil {
		return nil, errors.Join(ErrGenerateRangeProofFailed, err)
	}

	proof := &BulletProof{
		SameType:         st,
		RangeCorrectness: rc,
	}

	return proof.Serialize()
}

// RangeProofType returns the type of range proof used by this prover.
func (p *BulletProofProver) RangeProofType() rp.ProofType {
	return rp.RangeProofType
}
