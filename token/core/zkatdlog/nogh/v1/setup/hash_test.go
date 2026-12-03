/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package setup

import (
	"testing"

	math3 "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newHashTestPP(t *testing.T, proofType rp.ProofType) *PublicParams {
	t.Helper()
	pp, err := NewWith(SetupParams{
		DriverName:     DLogNoGHDriverName,
		DriverVersion:  ProtocolV1,
		BitLength:      32,
		IdemixIssuerPK: testingHelper(t),
		CurveID:        math3.BN254,
		ProofType:      proofType,
	})
	require.NoError(t, err)

	return pp
}

func hashOf(t *testing.T, pp *PublicParams) []byte {
	t.Helper()
	h, err := pp.Hash()
	require.NoError(t, err)
	require.Len(t, h, 32)

	return h
}

// otherPoint returns a G1 point that is not among the generators of pp.
func otherPoint(pp *PublicParams) *math3.G1 {
	c := math3.Curves[pp.Curve]

	return c.GenG1.Mul(c.NewZrFromInt(7))
}

func TestHashIgnoresComponentsOutsideTheProofs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *PublicParams)
	}{
		{"AddIssuer", func(_ *testing.T, pp *PublicParams) { pp.AddIssuer(driver.Identity("issuer")) }},
		{"IssuerIDs", func(_ *testing.T, pp *PublicParams) { pp.IssuerIDs = []driver.Identity{driver.Identity("issuer")} }},
		{"AddAuditor", func(_ *testing.T, pp *PublicParams) { pp.AddAuditor(driver.Identity("auditor")) }},
		{"SetAuditors", func(t *testing.T, pp *PublicParams) {
			t.Helper()
			require.NoError(t, pp.SetAuditors([]driver.Identity{driver.Identity("auditor")}))
		}},
		{"ExtraData", func(_ *testing.T, pp *PublicParams) { pp.ExtraData = driver.Extras{"k": []byte("v")} }},
		{"QuantityPrecision", func(_ *testing.T, pp *PublicParams) { pp.QuantityPrecision = 16 }},
		{"IdemixIssuerPublicKeys", func(_ *testing.T, pp *PublicParams) { pp.IdemixIssuerPublicKeys = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pp := newHashTestPP(t, rp.RangeProofType)
			before := hashOf(t, pp)
			tt.mutate(t, pp)
			assert.Equal(t, before, hashOf(t, pp), "a component the proofs do not use must not change the hash")
		})
	}
}

func TestHashBindsTheComponentsOfTheProofs(t *testing.T) {
	tests := []struct {
		name      string
		proofType rp.ProofType
		mutate    func(*PublicParams)
	}{
		{"Curve", rp.RangeProofType, func(pp *PublicParams) { pp.Curve = math3.BLS12_381_BBS_GURVY }},
		{"PedersenGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.PedersenGenerators[0] = otherPoint(pp) }},
		{"RangeProofParams.LeftGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.LeftGenerators[0] = otherPoint(pp) }},
		{"RangeProofParams.RightGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.RightGenerators[0] = otherPoint(pp) }},
		{"RangeProofParams.P", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.P = otherPoint(pp) }},
		{"RangeProofParams.Q", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.Q = otherPoint(pp) }},
		{"RangeProofParams.BitLength", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.BitLength++ }},
		{"RangeProofParams.NumberOfRounds", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.NumberOfRounds++ }},
		{"CSPRangeProofParams.LeftGenerators", rp.CSPRangeProofType, func(pp *PublicParams) { pp.CSPRangeProofParams.LeftGenerators[0] = otherPoint(pp) }},
		{"CSPRangeProofParams.RightGenerators", rp.CSPRangeProofType, func(pp *PublicParams) { pp.CSPRangeProofParams.RightGenerators[0] = otherPoint(pp) }},
		{"CSPRangeProofParams.BitLength", rp.CSPRangeProofType, func(pp *PublicParams) { pp.CSPRangeProofParams.BitLength++ }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pp := newHashTestPP(t, tt.proofType)
			before := hashOf(t, pp)
			tt.mutate(pp)
			assert.NotEqual(t, before, hashOf(t, pp))
		})
	}
}

func TestHashSeparatesTheRangeProofSystems(t *testing.T) {
	assert.NotEqual(t, hashOf(t, newHashTestPP(t, rp.RangeProofType)), hashOf(t, newHashTestPP(t, rp.CSPRangeProofType)))
}

func TestHashOfLoadedParamsEqualsHashOfInMemoryParams(t *testing.T) {
	for _, proofType := range []rp.ProofType{rp.RangeProofType, rp.CSPRangeProofType} {
		pp := newHashTestPP(t, proofType)
		raw, err := pp.Serialize()
		require.NoError(t, err)
		loaded, err := NewPublicParamsFromBytes(raw, DLogNoGHDriverName, ProtocolV1)
		require.NoError(t, err)
		assert.Equal(t, hashOf(t, pp), hashOf(t, loaded), "prover and verifier must agree")
	}
}

func TestHashIsDeterministic(t *testing.T) {
	pp := newHashTestPP(t, rp.RangeProofType)
	first := hashOf(t, pp)
	assert.Equal(t, first, hashOf(t, pp), "same parameters, same hash")
	assert.Equal(t, first, hashOf(t, newHashTestPP(t, rp.RangeProofType)), "same setup, same hash")
}

func TestHashDoesNotRequireValidParams(t *testing.T) {
	// No idemix issuer key: Validate, and so Serialize, reject these parameters.
	pp, err := Setup(32, nil, math3.BN254)
	require.NoError(t, err)
	_, err = pp.Serialize()
	require.Error(t, err)

	hashOf(t, pp)
}

func TestHashRejectsNilGenerators(t *testing.T) {
	tests := []struct {
		name      string
		proofType rp.ProofType
		mutate    func(*PublicParams)
	}{
		{"PedersenGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.PedersenGenerators[1] = nil }},
		{"RangeProofParams.LeftGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.LeftGenerators[0] = nil }},
		{"RangeProofParams.Q", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.Q = nil }},
		{"CSPRangeProofParams.RightGenerators", rp.CSPRangeProofType, func(pp *PublicParams) { pp.CSPRangeProofParams.RightGenerators[0] = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pp := newHashTestPP(t, tt.proofType)
			tt.mutate(pp)
			_, err := pp.Hash()
			require.Error(t, err)
		})
	}
}
