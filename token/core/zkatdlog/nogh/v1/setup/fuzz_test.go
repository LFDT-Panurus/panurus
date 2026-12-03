/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package setup

import (
	"os"
	"testing"

	math3 "github.com/IBM/mathlib"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/stretchr/testify/require"
)

const maxFuzzPublicParamsBytes = 256 << 10

// FuzzPublicParamsDeserializeNoPanic fuzzes PublicParams.Deserialize (via
// NewPublicParamsFromBytes) with arbitrary bytes. Public parameters are read
// directly from the ledger by every validator/prover/verifier on startup and
// on every params update, via driver.PublicParametersDeserializer /
// TokenDriverService, so any panic here is an unauthenticated DoS.
func FuzzPublicParamsDeserializeNoPanic(f *testing.F) {
	issuerPK, err := os.ReadFile("testdata/idemix/msp/IssuerPublicKey")
	require.NoError(f, err)
	require.NotEmpty(f, issuerPK)

	pp, err := Setup(32, issuerPK, math3.BN254)
	require.NoError(f, err)
	raw, err := pp.Serialize()
	require.NoError(f, err)

	f.Add(raw)
	f.Add([]byte{})
	f.Add([]byte("malformed"))
	f.Add(raw[:len(raw)/2])
	withDomain, err := NewWith(SetupParams{
		DriverName: DLogNoGHDriverName, DriverVersion: ProtocolV1, BitLength: 32,
		IdemixIssuerPK: issuerPK, CurveID: math3.BN254, ProofType: rp.RangeProofType,
		GeneratorDomain: "fuzz.domain",
	})
	require.NoError(f, err)
	rawWithDomain, err := withDomain.Serialize()
	require.NoError(f, err)
	f.Add(rawWithDomain)
	withSHA3, err := NewWith(SetupParams{
		DriverName: DLogNoGHDriverName, DriverVersion: ProtocolV1, BitLength: 32,
		IdemixIssuerPK: issuerPK, CurveID: math3.BN254, ProofType: rp.RangeProofType,
		HashID: ppproto.HashID_HASH_ID_SHA3_256,
	})
	require.NoError(f, err)
	rawSHA3, err := withSHA3.Serialize()
	require.NoError(f, err)
	f.Add(rawSHA3)
	// Unknown hash ID.
	f.Add(reencodePP(f, raw, func(p *ppproto.PublicParameters) { p.HashId = ppproto.HashID(99) }))
	// Declared curve does not match the curve of the generators.
	f.Add(reencodePP(f, raw, func(p *ppproto.PublicParameters) { p.CurveId.Id = uint64(math3.FP256BN_AMCL) }))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzPublicParamsBytes {
			t.Skip()
		}
		require.NotPanics(t, func() {
			pp, err := NewPublicParamsFromBytes(raw, DLogNoGHDriverName, ProtocolV1)
			if err == nil {
				_ = pp.Validate()
			}
		})
	})
}
