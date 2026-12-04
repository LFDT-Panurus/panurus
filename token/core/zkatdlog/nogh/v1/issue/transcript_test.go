/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"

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

// TestIssueProofSurvivesIssuerChanges checks that an issue proof still verifies after a change to a
// component of the public parameters that the proofs do not use, such as the issuers.
func TestIssueProofSurvivesIssuerChanges(t *testing.T) {
	for _, proofType := range []rp.ProofType{rp.RangeProofType, rp.CSPRangeProofType} {
		t.Run(map[rp.ProofType]string{rp.RangeProofType: "bulletproof", rp.CSPRangeProofType: "csp"}[proofType], func(t *testing.T) {
			ppA := newIssueTestPP(t, proofType)
			curve := math.Curves[ppA.Curve]
			tokens, tw, err := token.GetTokensWithWitness([]uint64{10, 20}, "ABC", ppA.PedersenGenerators, curve, ppA.HashID)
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
			require.NoError(t, verifierB.Verify(proof))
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

	// A component the proofs do not use leaves the root unchanged.
	otherIssuers := newIssueTestPP(t, rp.RangeProofType)
	otherIssuers.AddIssuer(driver.Identity("issuer"))
	assert.Equal(t, want, root(t, otherIssuers, rp.RangeProofType, tokens), "other issuers, same root")

	// Another generator domain gives other generators, a component the proofs use.
	otherPP, err := v1.NewWith(v1.SetupParams{
		DriverName:      v1.DLogNoGHDriverName,
		DriverVersion:   v1.ProtocolV1,
		BitLength:       32,
		CurveID:         math.BN254,
		ProofType:       rp.RangeProofType,
		GeneratorDomain: "other.domain",
	})
	require.NoError(t, err)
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

// TestIssueProofIsBoundToTheProofType checks that an issue proof only verifies as the range-proof
// type it was produced for, under parameters that support both types.
func TestIssueProofIsBoundToTheProofType(t *testing.T) {
	pp := newIssueTestPP(t, rp.RangeProofType)
	require.NoError(t, pp.GenerateCSPRangeProofParameters(32))
	curve := math.Curves[pp.Curve]
	tokens, tw, err := token.GetTokensWithWitness([]uint64{10, 20}, "ABC", pp.PedersenGenerators, curve, pp.HashID)
	require.NoError(t, err)
	prover, err := NewBulletProofProver(tw, tokens, pp)
	require.NoError(t, err)
	proof, err := prover.Prove()
	require.NoError(t, err)

	asBulletproof, err := NewVerifier(tokens, pp, rp.RangeProofType)
	require.NoError(t, err)
	require.NoError(t, asBulletproof.Verify(proof))

	asCSP, err := NewVerifier(tokens, pp, rp.CSPRangeProofType)
	require.NoError(t, err)
	require.Error(t, asCSP.Verify(proof), "a Bulletproof issue proof must not verify as CSP")
}

// TestIssueRangeProofsDoNotVerifyUnderATransferRoot checks that the range proofs of an issue are
// bound to the issue action: the same proofs, for the same commitments, fail under the root a
// transfer with those commitments as outputs would use. transferRoot mirrors newTransferTranscript;
// TestNewTransferTranscriptMatchesItsSpecification (transfer package) pins that encoding.
func TestIssueRangeProofsDoNotVerifyUnderATransferRoot(t *testing.T) {
	pp := newIssueTestPP(t, rp.RangeProofType)
	curve := math.Curves[pp.Curve]
	tokens, tw, err := token.GetTokensWithWitness([]uint64{10, 20}, "ABC", pp.PedersenGenerators, curve, pp.HashID)
	require.NoError(t, err)
	prover, err := NewBulletProofProver(tw, tokens, pp)
	require.NoError(t, err)

	issueRoot := func() *fiatshamir.Transcript {
		tr, err := newIssueTranscript(pp, rp.RangeProofType, tokens)
		require.NoError(t, err)

		return tr
	}
	transferRoot := func() *fiatshamir.Transcript {
		ppHash, err := pp.ZKHash()
		require.NoError(t, err)
		tr, err := fiatshamir.NewSystemTranscript(curve, ppHash, pp.HashSuite())
		require.NoError(t, err)
		tr.AbsorbLabeled("action", []byte("zkatdlog/transfer"), fiatshamir.Uint32(uint32(rp.RangeProofType)))
		tr.AbsorbLabeled("inputs")
		tr.AbsorbLabeled("outputs", fiatshamir.G1Bytes(tokens...)...)

		return tr
	}

	rc, err := prover.RangeCorrectness.WithTranscript(issueRoot()).Prove()
	require.NoError(t, err)

	verifier := NewBulletProofVerifier(tokens, pp)
	coms := make([]*math.G1, len(tokens))
	for i := range tokens {
		coms[i] = tokens[i].Copy()
		coms[i].Sub(prover.SameType.CommitmentToType)
	}
	verifier.RangeCorrectness.Commitments = coms
	require.NoError(t, verifier.RangeCorrectness.WithTranscript(issueRoot()).Verify(rc))
	require.Error(t, verifier.RangeCorrectness.WithTranscript(transferRoot()).Verify(rc))
}
