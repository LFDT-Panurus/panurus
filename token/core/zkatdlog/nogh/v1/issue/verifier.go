/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/bulletproof"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// BulletProofVerifier coordinates the verification of zero-knowledge proofs for an issue action.
type BulletProofVerifier struct {
	// SameType is the verifier for the same-type property.
	SameType *SameTypeVerifier
	// RangeCorrectness is the verifier for the range correctness property.
	RangeCorrectness *bulletproof.RangeCorrectnessVerifier
	// curveID is the curve the proof elements are expected to belong to.
	curveID math.CurveID
	// pp are the public parameters; their hash seeds the root transcripts.
	pp *v1.PublicParams
}

// NewBulletProofVerifier instantiates a BulletProofVerifier for the given token commitments and public parameters.
func NewBulletProofVerifier(tokens []*math.G1, pp *v1.PublicParams) *BulletProofVerifier {
	v := &BulletProofVerifier{curveID: pp.Curve, pp: pp}
	v.SameType = NewSameTypeVerifier(tokens, pp.PedersenGenerators, math.Curves[pp.Curve])
	v.RangeCorrectness = bulletproof.NewRangeCorrectnessVerifier(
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

	return v
}

// Verify checks the validity of the zero-knowledge proof for an issue action.
// It verifies both the same-type property and the range correctness of the issued tokens.
func (v *BulletProofVerifier) Verify(proof []byte) error {
	tp := &BulletProof{}
	// Unmarshal the proof.
	err := tp.Deserialize(proof, v.curveID)
	if err != nil {
		return errors.Join(ErrDeserializeProofFailed, err)
	}
	// Verify the same-type proof, on its own fresh root of the issue proof.
	root, err := newIssueTranscript(v.pp, rp.RangeProofType, v.SameType.Tokens)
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
	rcRoot, err := newIssueTranscript(v.pp, rp.RangeProofType, v.SameType.Tokens)
	if err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}
	err = v.RangeCorrectness.WithTranscript(rcRoot).Verify(tp.RangeCorrectness)
	if err != nil {
		return errors.Join(ErrInvalidIssueProof, err)
	}

	return nil
}
