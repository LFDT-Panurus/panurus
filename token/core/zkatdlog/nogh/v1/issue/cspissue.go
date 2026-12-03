/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/csp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// CSPProof proves that an IssueAction is valid by demonstrating that all issued tokens
// have the same type and that their values are within the authorized range.
// It uses CSP-based range proofs instead of BulletProofs.
type CSPProof struct {
	// SameType is the proof that all issued tokens have the same type.
	SameType *SameType
	// RangeCorrectness is the proof that issued tokens have values in the authorized range.
	RangeCorrectness *csp.RangeCorrectness
}

// Serialize marshals the CSPProof into its byte representation.
func (p *CSPProof) Serialize() ([]byte, error) {
	return asn1.Marshal[asn1.Serializer](p.SameType, p.RangeCorrectness)
}

// Deserialize unmarshals the CSPProof from its byte representation and validates it: every element must be non-nil and on curve.
func (p *CSPProof) Deserialize(bytes []byte, curve math.CurveID) error {
	p.SameType = &SameType{}
	p.RangeCorrectness = &csp.RangeCorrectness{}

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

// CSPBasedProver produces a CSP-based proof of validity for an IssueAction.
type CSPBasedProver struct {
	// SameType is the prover for the same-type property.
	SameType *SameTypeProver
	// PP are the public parameters; their hash seeds the root transcripts.
	PP *v1.PublicParams
	// Tokens are the commitments to the issued tokens, part of the issue statement.
	Tokens []*math.G1
	// RangeCorrectness is the prover for the range correctness property.
	RangeCorrectness *csp.RangeCorrectnessProver
}

// NewCSPBasedProver instantiates a CSPBasedProver for an issue action using the provided witnesses, tokens, and public parameters.
func NewCSPBasedProver(tw []*token.Metadata, tokens []*math.G1, pp *v1.PublicParams) (*CSPBasedProver, error) {
	if len(tw) == 0 {
		return nil, errors.Wrap(ErrInvalidInputs, "cannot create CSP-based prover: no token witnesses")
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
	p := &CSPBasedProver{PP: pp, Tokens: tokens}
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

	return p, nil
}

// Prove generates the zero-knowledge proof of validity.
func (p *CSPBasedProver) Prove() ([]byte, error) {
	// Generate same-type proof, on its own fresh root of the issue proof.
	root, err := newIssueTranscript(p.PP, rp.CSPRangeProofType, p.Tokens)
	if err != nil {
		return nil, errors.Join(ErrGenerateIssueProofFailed, err)
	}
	st, err := p.SameType.WithTranscript(root).Prove()
	if err != nil {
		return nil, errors.Join(ErrGenerateIssueProofFailed, err)
	}

	// Generate range correctness proof; the range proofs get their own fresh root.
	rcRoot, err := newIssueTranscript(p.PP, rp.CSPRangeProofType, p.Tokens)
	if err != nil {
		return nil, errors.Join(ErrGenerateRangeProofFailed, err)
	}
	rc, err := p.RangeCorrectness.WithTranscript(rcRoot).Prove()
	if err != nil {
		return nil, errors.Join(ErrGenerateRangeProofFailed, err)
	}

	proof := &CSPProof{
		SameType:         st,
		RangeCorrectness: rc,
	}

	return proof.Serialize()
}

// RangeProofType returns the type of range proof used by this prover.
func (p *CSPBasedProver) RangeProofType() rp.ProofType {
	return rp.CSPRangeProofType
}

// CSPVerifier coordinates the verification of CSP-based zero-knowledge proofs for an issue action.
type CSPVerifier struct {
	// SameType is the verifier for the same-type property.
	SameType *SameTypeVerifier
	// RangeCorrectness is the verifier for the range correctness property.
	RangeCorrectness *csp.RangeCorrectnessVerifier
	// curveID is the curve the proof elements are expected to belong to.
	curveID math.CurveID
	// pp are the public parameters; their hash seeds the root transcripts.
	pp *v1.PublicParams
}

// NewCSPVerifier instantiates a CSPVerifier for the given token commitments and public parameters.
func NewCSPVerifier(tokens []*math.G1, pp *v1.PublicParams) *CSPVerifier {
	v := &CSPVerifier{curveID: pp.Curve, pp: pp}
	v.SameType = NewSameTypeVerifier(tokens, pp.PedersenGenerators, math.Curves[pp.Curve])
	v.RangeCorrectness = csp.NewRangeCorrectnessVerifier(
		pp.PedersenGenerators[1:],
		pp.CSPRangeProofParams.LeftGenerators,
		pp.CSPRangeProofParams.RightGenerators,
		pp.CSPRangeProofParams.BitLength,
		math.Curves[pp.Curve],
		pp.ExecutorProvider,
	)

	return v
}

// Verify checks the validity of the zero-knowledge proof for an issue action.
// It verifies both the same-type property and the range correctness of the issued tokens.
func (v *CSPVerifier) Verify(proof []byte) error {
	tp := &CSPProof{}
	// Unmarshal the proof.
	err := tp.Deserialize(proof, v.curveID)
	if err != nil {
		return errors.Join(ErrDeserializeProofFailed, err)
	}
	// Verify the same-type proof, on its own fresh root of the issue proof.
	root, err := newIssueTranscript(v.pp, rp.CSPRangeProofType, v.SameType.Tokens)
	if err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}
	err = v.SameType.WithTranscript(root).Verify(tp.SameType)
	if err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}
	// Verify the range correctness proof.
	// The range proof is performed on tokens[i] / commitmentToType to show they commit to a positive value.
	commitmentToType := tp.SameType.CommitmentToType.Copy()
	coms := make([]*math.G1, len(v.SameType.Tokens))
	for i := range len(v.SameType.Tokens) {
		if v.SameType.Tokens[i] == nil {
			return errors.Join(ErrInvalidIssueProof, ErrNilOutputData)
		}
		coms[i] = v.SameType.Tokens[i].Copy()
		coms[i].Sub(commitmentToType)
	}
	v.RangeCorrectness.Commitments = coms
	// The range proofs get their own fresh root of the issue proof.
	rcRoot, err := newIssueTranscript(v.pp, rp.CSPRangeProofType, v.SameType.Tokens)
	if err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}
	err = v.RangeCorrectness.WithTranscript(rcRoot).Verify(tp.RangeCorrectness)
	if err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}

	return nil
}
