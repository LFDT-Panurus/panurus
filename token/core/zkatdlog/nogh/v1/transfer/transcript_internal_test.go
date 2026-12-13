/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNewTransferTranscriptBindsTheActionStatement checks that the root transcript of a transfer
// proof depends on the public parameters, the range-proof type, the inputs and the outputs.
func TestNewTransferTranscriptBindsTheActionStatement(t *testing.T) {
	newPP := func(t *testing.T) *v1.PublicParams {
		t.Helper()
		pp, err := v1.Setup(32, nil, math.BN254)
		require.NoError(t, err)

		return pp
	}
	c := math.Curves[math.BN254]
	g := c.GenG1
	point := func(i int64) *math.G1 { return g.Mul(c.NewZrFromInt(i)) }
	in := []*math.G1{point(1), point(2)}
	out := []*math.G1{point(3)}

	root := func(t *testing.T, pp *v1.PublicParams, proofType rp.ProofType, in, out []*math.G1) []byte {
		t.Helper()
		tr, err := newTransferTranscript(pp, proofType, in, out)
		require.NoError(t, err)

		return tr.State()
	}

	pp := newPP(t)
	want := root(t, pp, rp.RangeProofType, in, out)
	assert.Equal(t, want, root(t, newPP(t), rp.RangeProofType, in, out), "same statement, same root")

	// A component the proofs do not use leaves the root unchanged.
	otherIssuers := newPP(t)
	otherIssuers.AddIssuer(driver.Identity("issuer"))
	assert.Equal(t, want, root(t, otherIssuers, rp.RangeProofType, in, out), "other issuers, same root")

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
		"other pp":                   root(t, otherPP, rp.RangeProofType, in, out),
		"other proof type":           root(t, pp, rp.CSPRangeProofType, in, out),
		"other inputs":               root(t, pp, rp.RangeProofType, []*math.G1{point(1), point(4)}, out),
		"input moved to out":         root(t, pp, rp.RangeProofType, []*math.G1{point(1)}, []*math.G1{point(2), point(3)}),
		"inputs and outputs swapped": root(t, pp, rp.RangeProofType, out, in),
	} {
		assert.NotEqual(t, want, got, name)
	}
}

func TestNewTransferTranscriptRejectsNilTokens(t *testing.T) {
	pp, err := v1.Setup(32, nil, math.BN254)
	require.NoError(t, err)
	g := math.Curves[pp.Curve].GenG1

	_, err = newTransferTranscript(pp, rp.RangeProofType, []*math.G1{g, nil}, []*math.G1{g})
	require.ErrorIs(t, err, errEmptyInputToken)
	_, err = newTransferTranscript(pp, rp.RangeProofType, []*math.G1{g}, []*math.G1{nil})
	require.ErrorIs(t, err, errEmptyOutputToken)
}

// TestNewTransferTranscriptMatchesItsSpecification pins the encoding of the transfer root, which
// tests in other packages (e.g. the issue/transfer confusion test) rebuild by hand.
func TestNewTransferTranscriptMatchesItsSpecification(t *testing.T) {
	pp, err := v1.Setup(32, nil, math.BN254)
	require.NoError(t, err)
	c := math.Curves[pp.Curve]
	in := []*math.G1{c.GenG1}
	out := []*math.G1{c.GenG1.Mul(c.NewZrFromInt(2)), c.GenG1.Mul(c.NewZrFromInt(3))}

	got, err := newTransferTranscript(pp, rp.RangeProofType, in, out)
	require.NoError(t, err)

	ppHash, err := pp.ZKHash()
	require.NoError(t, err)
	want, err := fiatshamir.NewSystemTranscript(c, ppHash, pp.HashSuite())
	require.NoError(t, err)
	want.AbsorbLabeled("action", []byte("zkatdlog/transfer"), fiatshamir.Uint32(uint32(rp.RangeProofType)))
	want.AbsorbLabeled("inputs", fiatshamir.G1Bytes(in...)...)
	want.AbsorbLabeled("outputs", fiatshamir.G1Bytes(out...)...)
	require.Equal(t, want.State(), got.State())
}
