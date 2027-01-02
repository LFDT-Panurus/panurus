/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"testing"

	"github.com/IBM/idemix/bccsp/schemes/aries"
	"github.com/IBM/idemix/bccsp/schemes/dlog/bridge"
	dlogcrypto "github.com/IBM/idemix/bccsp/schemes/dlog/crypto"
	math "github.com/IBM/mathlib"
	"github.com/stretchr/testify/require"
)

const maxFuzzNymBytes = 64 << 10

// FuzzStreamingNymVerifyEquivalence verifies that the local zero-copy streaming
// nym signature verifiers (both dlog/BN254 and Aries/BLS12-381) never panic and
// produce the exact same accept/reject decision as upstream IBM/idemix on
// arbitrary signature and message bytes.
func FuzzStreamingNymVerifyEquivalence(f *testing.F) {
	// Set up dlog (BN254) fixture once outside f.Fuzz.
	dlogCurve, dlogTr, _, err := GetCurveAndTranslator(math.BN254)
	require.NoError(f, err)
	dlogRng, err := dlogCurve.Rand()
	require.NoError(f, err)
	idmx := &dlogcrypto.Idemix{Curve: dlogCurve, Translator: dlogTr}
	dlogISK, err := idmx.NewIssuerKey([]string{"a1"}, dlogRng, dlogTr)
	require.NoError(f, err)
	dlogIPK := &bridge.IssuerPublicKey{PK: dlogISK.Ipk}
	dlogSK := dlogCurve.NewRandomZr(dlogRng)
	dlogNym, dlogRNym, err := idmx.MakeNym(dlogSK, dlogISK.Ipk, dlogRng, dlogTr)
	require.NoError(f, err)
	dlogUpstream := &bridge.NymSignatureScheme{Idemix: idmx, Translator: dlogTr}
	dlogStreaming := newStreamingDLogNymScheme(dlogCurve, dlogTr)

	dlogMsg := []byte("fuzz-dlog-seed")
	dlogValidSig, err := dlogUpstream.Sign(dlogSK, dlogNym, dlogRNym, dlogIPK, dlogMsg)
	require.NoError(f, err)

	// Set up Aries (BLS12_381_BBS_GURVY) fixture once outside f.Fuzz.
	ariesCurve, _, _, err := GetCurveAndTranslator(math.BLS12_381_BBS_GURVY)
	require.NoError(f, err)
	ariesRng, err := ariesCurve.Rand()
	require.NoError(f, err)
	ariesIssuer := &aries.Issuer{Curve: ariesCurve}
	ariesISK, err := ariesIssuer.NewKey([]string{"a1"})
	require.NoError(f, err)
	ariesIPK := ariesISK.Public().(*aries.IssuerPublicKey)
	ariesUser := &aries.User{Curve: ariesCurve, Rng: ariesRng}
	ariesSK, err := ariesUser.NewKey()
	require.NoError(f, err)
	ariesNym, ariesRNym, err := ariesUser.MakeNym(ariesSK, ariesIPK)
	require.NoError(f, err)
	ariesUpstream := &aries.NymSigner{Curve: ariesCurve, Rng: ariesRng}
	ariesStreaming := newStreamingAriesNymScheme(ariesCurve, ariesRng)

	ariesMsg := []byte("fuzz-aries-seed")
	ariesValidSig, err := ariesUpstream.Sign(ariesSK, ariesNym, ariesRNym, ariesIPK, ariesMsg)
	require.NoError(f, err)

	// Seed corpus: valid signatures, empty, truncated, and malformed bytes.
	f.Add(dlogValidSig, dlogMsg)
	f.Add(ariesValidSig, ariesMsg)
	f.Add([]byte{}, []byte{})
	f.Add(dlogValidSig[:len(dlogValidSig)/2], dlogMsg)
	f.Add(ariesValidSig[:len(ariesValidSig)/2], ariesMsg)
	f.Add([]byte{0xff, 0xff, 0x01, 0x02}, []byte("malformed"))

	f.Fuzz(func(t *testing.T, sig, msg []byte) {
		if len(sig) > maxFuzzNymBytes || len(msg) > maxFuzzNymBytes {
			t.Skip()
		}

		var dlogUpErr, dlogStErr error
		require.NotPanics(t, func() {
			dlogUpErr = dlogUpstream.Verify(dlogIPK, dlogNym, sig, msg, 0)
			dlogStErr = dlogStreaming.Verify(dlogIPK, dlogNym, sig, msg, 0)
		})
		require.Equal(t, dlogUpErr == nil, dlogStErr == nil, "dlog parity mismatch: up=%v st=%v", dlogUpErr, dlogStErr)

		var ariesUpErr, ariesStErr error
		require.NotPanics(t, func() {
			ariesUpErr = ariesUpstream.Verify(ariesIPK, ariesNym, sig, msg, 0)
			ariesStErr = ariesStreaming.Verify(ariesIPK, ariesNym, sig, msg, 0)
		})
		require.Equal(t, ariesUpErr == nil, ariesStErr == nil, "aries parity mismatch: up=%v st=%v", ariesUpErr, ariesStErr)
	})
}
