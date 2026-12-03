/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newIssueTestPP returns public parameters supporting proofType.
func newIssueTestPP(t *testing.T, proofType rp.ProofType) *v1.PublicParams {
	t.Helper()
	pp, err := v1.WithVersionAndProofType(32, nil, math.BN254, v1.ProtocolV1, proofType)
	require.NoError(t, err)

	return pp
}

// TestIssueProofIsBoundToThePublicParameters checks that an issue proof only verifies under the
// public parameters it was produced for, even against parameters with the same generators.
func TestIssueProofIsBoundToThePublicParameters(t *testing.T) {
	for _, proofType := range []rp.ProofType{rp.RangeProofType, rp.CSPRangeProofType} {
		t.Run(map[rp.ProofType]string{rp.RangeProofType: "bulletproof", rp.CSPRangeProofType: "csp"}[proofType], func(t *testing.T) {
			ppA := newIssueTestPP(t, proofType)
			curve := math.Curves[ppA.Curve]
			tokens, tw, err := token.GetTokensWithWitness([]uint64{10, 20}, "ABC", ppA.PedersenGenerators, curve)
			require.NoError(t, err)
			prover, err := NewProver(tw, tokens, ppA)
			require.NoError(t, err)
			require.Equal(t, proofType, prover.RangeProofType())
			proof, err := prover.Prove()
			require.NoError(t, err)

			verifierA, err := NewVerifier(tokens, ppA, proofType)
			require.NoError(t, err)
			require.NoError(t, verifierA.Verify(proof))

			// The same setup derives the same generators; only the issuers differ.
			ppB := newIssueTestPP(t, proofType)
			require.True(t, ppA.PedersenGenerators[0].Equals(ppB.PedersenGenerators[0]))
			ppB.AddIssuer(driver.Identity("another issuer"))
			verifierB, err := NewVerifier(tokens, ppB, proofType)
			require.NoError(t, err)
			err = verifierB.Verify(proof)
			require.ErrorIs(t, err, ErrInvalidSameTypeProof)
		})
	}
}

// TestNewIssueTranscriptBindsTheActionStatement checks that the root transcript of an issue
// proof depends on the public parameters, the range-proof type and the issued tokens.
func TestNewIssueTranscriptBindsTheActionStatement(t *testing.T) {
	c := math.Curves[math.BN254]
	point := func(i int64) *math.G1 { return c.GenG1.Mul(c.NewZrFromInt(i)) }
	tokens := []*math.G1{point(1), point(2)}
	root := func(t *testing.T, pp *v1.PublicParams, proofType rp.ProofType, tokens []*math.G1) []byte {
		t.Helper()
		tr, err := newIssueTranscript(pp, proofType, tokens)
		require.NoError(t, err)

		return tr.State()
	}

	pp := newIssueTestPP(t, rp.RangeProofType)
	want := root(t, pp, rp.RangeProofType, tokens)
	assert.Equal(t, want, root(t, newIssueTestPP(t, rp.RangeProofType), rp.RangeProofType, tokens), "same statement, same root")

	otherPP := newIssueTestPP(t, rp.RangeProofType)
	otherPP.AddIssuer(driver.Identity("issuer"))
	for name, got := range map[string][]byte{
		"other pp":          root(t, otherPP, rp.RangeProofType, tokens),
		"other proof type":  root(t, pp, rp.CSPRangeProofType, tokens),
		"other tokens":      root(t, pp, rp.RangeProofType, []*math.G1{point(1), point(3)}),
		"tokens reordered":  root(t, pp, rp.RangeProofType, []*math.G1{point(2), point(1)}),
		"one token dropped": root(t, pp, rp.RangeProofType, tokens[:1]),
	} {
		assert.NotEqual(t, want, got, name)
	}
}
