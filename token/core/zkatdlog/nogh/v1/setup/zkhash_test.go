/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package setup

import (
	"crypto/sha3"
	"encoding/binary"
	"testing"

	math3 "github.com/IBM/mathlib"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newZKHashTestPP(t *testing.T, proofType rp.ProofType) *PublicParams {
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

func zkHashOf(t *testing.T, pp *PublicParams) []byte {
	t.Helper()
	h, err := pp.ZKHash()
	require.NoError(t, err)
	require.Len(t, h, 32)

	return h
}

// otherPoint returns a G1 point that is not among the generators of pp.
func zkOtherPoint(pp *PublicParams) *math3.G1 {
	c := math3.Curves[pp.Curve]

	return c.GenG1.Mul(c.NewZrFromInt(7))
}

func TestZKHashIgnoresComponentsOutsideTheProofs(t *testing.T) {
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
			pp := newZKHashTestPP(t, rp.RangeProofType)
			before := zkHashOf(t, pp)
			tt.mutate(t, pp)
			assert.Equal(t, before, zkHashOf(t, pp), "a component the proofs do not use must not change the hash")
		})
	}
}

func TestZKHashBindsTheComponentsOfTheProofs(t *testing.T) {
	tests := []struct {
		name      string
		proofType rp.ProofType
		mutate    func(*PublicParams)
	}{
		{"Curve", rp.RangeProofType, func(pp *PublicParams) { pp.Curve = math3.BLS12_381_BBS_GURVY }},
		{"PedersenGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.PedersenGenerators[0] = zkOtherPoint(pp) }},
		{"RangeProofParams.LeftGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.LeftGenerators[0] = zkOtherPoint(pp) }},
		{"RangeProofParams.RightGenerators", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.RightGenerators[0] = zkOtherPoint(pp) }},
		{"RangeProofParams.P", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.P = zkOtherPoint(pp) }},
		{"RangeProofParams.Q", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.Q = zkOtherPoint(pp) }},
		{"RangeProofParams.BitLength", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.BitLength++ }},
		{"RangeProofParams.NumberOfRounds", rp.RangeProofType, func(pp *PublicParams) { pp.RangeProofParams.NumberOfRounds++ }},
		{"CSPRangeProofParams.LeftGenerators", rp.CSPRangeProofType, func(pp *PublicParams) { pp.CSPRangeProofParams.LeftGenerators[0] = zkOtherPoint(pp) }},
		{"CSPRangeProofParams.RightGenerators", rp.CSPRangeProofType, func(pp *PublicParams) { pp.CSPRangeProofParams.RightGenerators[0] = zkOtherPoint(pp) }},
		{"CSPRangeProofParams.BitLength", rp.CSPRangeProofType, func(pp *PublicParams) { pp.CSPRangeProofParams.BitLength++ }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pp := newZKHashTestPP(t, tt.proofType)
			before := zkHashOf(t, pp)
			tt.mutate(pp)
			assert.NotEqual(t, before, zkHashOf(t, pp))
		})
	}
}

func TestZKHashSeparatesTheRangeProofSystems(t *testing.T) {
	assert.NotEqual(t, zkHashOf(t, newZKHashTestPP(t, rp.RangeProofType)), zkHashOf(t, newZKHashTestPP(t, rp.CSPRangeProofType)))
}

func TestZKHashOfLoadedParamsEqualsHashOfInMemoryParams(t *testing.T) {
	for _, proofType := range []rp.ProofType{rp.RangeProofType, rp.CSPRangeProofType} {
		pp := newZKHashTestPP(t, proofType)
		raw, err := pp.Serialize()
		require.NoError(t, err)
		loaded, err := NewPublicParamsFromBytes(raw, DLogNoGHDriverName, ProtocolV1)
		require.NoError(t, err)
		assert.Equal(t, zkHashOf(t, pp), zkHashOf(t, loaded), "prover and verifier must agree")
	}
}

func TestZKHashIsDeterministic(t *testing.T) {
	pp := newZKHashTestPP(t, rp.RangeProofType)
	first := zkHashOf(t, pp)
	assert.Equal(t, first, zkHashOf(t, pp), "same parameters, same hash")
	assert.Equal(t, first, zkHashOf(t, newZKHashTestPP(t, rp.RangeProofType)), "same setup, same hash")
}

func TestZKHashDoesNotRequireValidParams(t *testing.T) {
	// No idemix issuer key: Validate, and so Serialize, reject these parameters.
	pp, err := Setup(32, nil, math3.BN254)
	require.NoError(t, err)
	_, err = pp.Serialize()
	require.Error(t, err)

	zkHashOf(t, pp)
}

func TestZKHashRejectsNilGenerators(t *testing.T) {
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
			pp := newZKHashTestPP(t, tt.proofType)
			tt.mutate(pp)
			_, err := pp.ZKHash()
			require.Error(t, err)
		})
	}
}

func TestZKHashUsesHashID(t *testing.T) {
	pp := newZKHashTestPP(t, rp.RangeProofType)
	unset := zkHashOf(t, pp)

	pp.HashID = ppproto.HashID_HASH_ID_SHA2_256
	assert.Equal(t, unset, zkHashOf(t, pp), "unset and SHA2-256 select the same hash")

	pp.HashID = ppproto.HashID_HASH_ID_SHA3_256
	sha3Hash := zkHashOf(t, pp)
	assert.NotEqual(t, unset, sha3Hash, "the hash ID changes the hash")

	// The same preimage as under SHA2-256, digested with SHA3-256.
	h := sha3.New256()
	_, _ = h.Write(zkHashBuffer(t, pp))
	assert.Equal(t, h.Sum(nil), sha3Hash)

	pp.HashID = ppproto.HashID(99)
	_, err := pp.ZKHash()
	require.Error(t, err, "an unknown hash ID is rejected")
}

// zkHashBuffer rebuilds the ZKHash preimage of a Bulletproof pp.
func zkHashBuffer(t *testing.T, pp *PublicParams) []byte {
	t.Helper()
	buf := appendField(nil, []byte(zkHashDomain))
	buf = appendField(buf, binary.BigEndian.AppendUint64(nil, uint64(pp.Curve))) // #nosec G115 -- a curve ID
	buf, err := appendPoints(buf, pp.PedersenGenerators)
	require.NoError(t, err)
	rpp := pp.RangeProofParams
	buf = appendField(buf, []byte("bulletproof"))
	for _, gens := range [][]*math3.G1{rpp.LeftGenerators, rpp.RightGenerators, {rpp.P, rpp.Q}} {
		buf, err = appendPoints(buf, gens)
		require.NoError(t, err)
	}
	buf = appendField(buf, binary.BigEndian.AppendUint64(nil, rpp.BitLength))

	return appendField(buf, binary.BigEndian.AppendUint64(nil, rpp.NumberOfRounds))
}
