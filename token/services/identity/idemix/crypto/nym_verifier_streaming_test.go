/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"bytes"
	"sync"
	"testing"

	"github.com/IBM/idemix/bbs"
	idemix "github.com/IBM/idemix/bccsp"
	"github.com/IBM/idemix/bccsp/keystore"
	"github.com/IBM/idemix/bccsp/schemes/aries"
	"github.com/IBM/idemix/bccsp/schemes/dlog/bridge"
	dlogcrypto "github.com/IBM/idemix/bccsp/schemes/dlog/crypto"
	bccsp "github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	math2 "github.com/LFDT-Panurus/panurus/token/core/common/crypto/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type nymTestFixture struct {
	curveID      math.CurveID
	curve        *math.Curve
	tr           dlogcrypto.Translator
	isAries      bool
	streamingCSP bccsp.BCCSP
	upstreamCSP  bccsp.BCCSP
	ipk          bccsp.Key
	usk          bccsp.Key
	nymSK        bccsp.Key
	nymPK        bccsp.Key
}

func newNymTestFixture(t *testing.T, curveID math.CurveID) *nymTestFixture {
	t.Helper()

	curve, tr, isAries, err := GetCurveAndTranslator(curveID)
	require.NoError(t, err)

	streamingCSP, err := NewBCCSPWithDummyKeyStore(curveID)
	require.NoError(t, err)

	var upstreamCSP bccsp.BCCSP
	if isAries {
		upstreamCSP, err = idemix.NewAries(&keystore.Dummy{}, curve, tr, true)
	} else {
		upstreamCSP, err = idemix.New(&keystore.Dummy{}, curve, tr, true)
	}
	require.NoError(t, err)

	isk, err := upstreamCSP.KeyGen(&bccsp.IdemixIssuerKeyGenOpts{
		Temporary:      true,
		AttributeNames: []string{"attr1", "attr2"},
	})
	require.NoError(t, err)

	ipk, err := isk.PublicKey()
	require.NoError(t, err)

	usk, err := upstreamCSP.KeyGen(&bccsp.IdemixUserSecretKeyGenOpts{Temporary: true})
	require.NoError(t, err)

	nymSK, err := upstreamCSP.KeyDeriv(usk, &bccsp.IdemixNymKeyDerivationOpts{
		Temporary: true,
		IssuerPK:  ipk,
	})
	require.NoError(t, err)

	nymPK, err := nymSK.PublicKey()
	require.NoError(t, err)

	return &nymTestFixture{
		curveID:      curveID,
		curve:        curve,
		tr:           tr,
		isAries:      isAries,
		streamingCSP: streamingCSP,
		upstreamCSP:  upstreamCSP,
		ipk:          ipk,
		usk:          usk,
		nymSK:        nymSK,
		nymPK:        nymPK,
	}
}

func (f *nymTestFixture) sign(t *testing.T, msg []byte) []byte {
	t.Helper()

	sig, err := f.upstreamCSP.Sign(f.usk, msg, &bccsp.IdemixNymSignerOpts{
		Nym:      f.nymSK,
		IssuerPK: f.ipk,
	})
	require.NoError(t, err)

	return sig
}

func (f *nymTestFixture) assertVerifyParity(t *testing.T, sig, msg []byte, wantValid bool) {
	t.Helper()

	opts := &bccsp.IdemixNymSignerOpts{IssuerPK: f.ipk}
	upValid, upErr := f.upstreamCSP.Verify(f.nymPK, sig, msg, opts)
	stValid, stErr := f.streamingCSP.Verify(f.nymPK, sig, msg, opts)

	assert.Equal(t, wantValid, upValid, "upstream valid mismatch")
	assert.Equal(t, upValid, stValid, "streaming vs upstream valid mismatch")
	assert.Equal(t, upErr == nil, stErr == nil, "streaming vs upstream err presence mismatch (up=%v, st=%v)", upErr, stErr)
}

func allSupportedCurves() []struct {
	name    string
	curveID math.CurveID
} {
	return []struct {
		name    string
		curveID math.CurveID
	}{
		{"BN254", math.BN254},
		{"BLS12_377_GURVY", math.BLS12_377_GURVY},
		{"FP256BN_AMCL", math.FP256BN_AMCL},
		{"FP256BN_AMCL_MIRACL", math.FP256BN_AMCL_MIRACL},
		{"BLS12_381_BBS_GURVY", math.BLS12_381_BBS_GURVY},
		{"BLS12_381_BBS_GURVY_FAST_RNG", math2.BLS12_381_BBS_GURVY_FAST_RNG},
	}
}

func TestStreamingNymVerify_DifferentialAllCurves(t *testing.T) {
	largeMsg := bytes.Repeat([]byte("panurus-streaming-nym-verify-"), 30000) // ~870 KB

	for _, tc := range allSupportedCurves() {
		t.Run(tc.name, func(t *testing.T) {
			fix := newNymTestFixture(t, tc.curveID)

			t.Run("empty_message", func(t *testing.T) {
				sig := fix.sign(t, []byte{})
				fix.assertVerifyParity(t, sig, []byte{}, true)
			})

			t.Run("small_message", func(t *testing.T) {
				msg := []byte("hello idemix nym signature")
				sig := fix.sign(t, msg)
				fix.assertVerifyParity(t, sig, msg, true)
			})

			t.Run("large_message_870KB", func(t *testing.T) {
				sig := fix.sign(t, largeMsg)
				fix.assertVerifyParity(t, sig, largeMsg, true)
			})

			t.Run("tampered_message", func(t *testing.T) {
				msg := []byte("original message payload")
				sig := fix.sign(t, msg)
				tampered := append([]byte(nil), msg...)
				tampered[len(tampered)/2] ^= 0x01
				fix.assertVerifyParity(t, sig, tampered, false)
			})

			t.Run("tampered_signature", func(t *testing.T) {
				msg := []byte("original message payload")
				sig := fix.sign(t, msg)
				tamperedSig := append([]byte(nil), sig...)
				tamperedSig[len(tamperedSig)-1] ^= 0x01
				fix.assertVerifyParity(t, tamperedSig, msg, false)
			})

			t.Run("malformed_protobuf", func(t *testing.T) {
				msg := []byte("msg")
				fix.assertVerifyParity(t, []byte{0xff, 0xff, 0xff, 0x01}, msg, false)
				fix.assertVerifyParity(t, []byte{}, msg, false)
			})
		})
	}
}

func TestStreamingDLogNymScheme_NonCanonicalScalarsAndIPKHash(t *testing.T) {
	curve, tr, _, err := GetCurveAndTranslator(math.BN254)
	require.NoError(t, err)

	rng, err := curve.Rand()
	require.NoError(t, err)

	idmx := &dlogcrypto.Idemix{Curve: curve, Translator: tr}
	isk, err := idmx.NewIssuerKey([]string{"a1"}, rng, tr)
	require.NoError(t, err)

	ipk := &bridge.IssuerPublicKey{PK: isk.Ipk}
	sk := curve.NewRandomZr(rng)
	nym, rNym, err := idmx.MakeNym(sk, isk.Ipk, rng, tr)
	require.NoError(t, err)

	upstream := &bridge.NymSignatureScheme{Idemix: idmx, Translator: tr}
	streaming := newStreamingDLogNymScheme(curve, tr)

	msg := []byte("canonical scalar and ipk hash test")
	validSigBytes, err := streaming.Sign(sk, nym, rNym, ipk, msg)
	require.NoError(t, err)
	require.NoError(t, upstream.Verify(ipk, nym, validSigBytes, msg, 0))
	require.NoError(t, streaming.Verify(ipk, nym, validSigBytes, msg, 0))

	// Non-canonical scalars: wrong length and value == GroupOrder.
	groupOrderBytes := curve.GroupOrder.Bytes()
	shortBytes := groupOrderBytes[:len(groupOrderBytes)-1]
	longBytes := append([]byte{0x00}, groupOrderBytes...)

	mutations := []struct {
		name   string
		mutate func(*dlogcrypto.NymSignature)
	}{
		{"ProofC_group_order", func(s *dlogcrypto.NymSignature) { s.ProofC = groupOrderBytes }},
		{"ProofC_short", func(s *dlogcrypto.NymSignature) { s.ProofC = shortBytes }},
		{"ProofC_long", func(s *dlogcrypto.NymSignature) { s.ProofC = longBytes }},
		{"ProofSSk_group_order", func(s *dlogcrypto.NymSignature) { s.ProofSSk = groupOrderBytes }},
		{"ProofSRNym_group_order", func(s *dlogcrypto.NymSignature) { s.ProofSRNym = groupOrderBytes }},
		{"Nonce_group_order", func(s *dlogcrypto.NymSignature) { s.Nonce = groupOrderBytes }},
		{"Nonce_short", func(s *dlogcrypto.NymSignature) { s.Nonce = shortBytes }},
	}

	for _, m := range mutations {
		t.Run(m.name, func(t *testing.T) {
			sig := &dlogcrypto.NymSignature{}
			require.NoError(t, proto.Unmarshal(validSigBytes, sig))
			m.mutate(sig)
			raw, err := proto.Marshal(sig)
			require.NoError(t, err)

			upErr := upstream.Verify(ipk, nym, raw, msg, 0)
			stErr := streaming.Verify(ipk, nym, raw, msg, 0)
			require.Error(t, upErr)
			require.Error(t, stErr)
		})
	}

	// Nil and infinity nyms.
	t.Run("nil_and_infinity_nym", func(t *testing.T) {
		require.Error(t, streaming.Verify(ipk, nil, validSigBytes, msg, 0))

		infNym := curve.NewG1()
		upErr := upstream.Verify(ipk, infNym, validSigBytes, msg, 0)
		stErr := streaming.Verify(ipk, infNym, validSigBytes, msg, 0)
		assert.Equal(t, upErr == nil, stErr == nil)
	})

	// Short, empty, and oversized ipk.PK.Hash parity.
	hashCases := []struct {
		name string
		hash []byte
	}{
		{"nil_hash", nil},
		{"short_16B_hash", bytes.Repeat([]byte{0x42}, 16)},
		{"oversized_hash", bytes.Repeat([]byte{0x7a}, curve.ScalarByteSize+10)},
	}

	for _, hc := range hashCases {
		t.Run(hc.name, func(t *testing.T) {
			pkCopy := proto.Clone(isk.Ipk).(*dlogcrypto.IssuerPublicKey)
			pkCopy.Hash = hc.hash
			customIPK := &bridge.IssuerPublicKey{PK: pkCopy}

			sigBytes, err := upstream.Sign(sk, nym, rNym, customIPK, msg)
			require.NoError(t, err)

			upErr := upstream.Verify(customIPK, nym, sigBytes, msg, 0)
			stErr := streaming.Verify(customIPK, nym, sigBytes, msg, 0)
			assert.Equal(t, upErr == nil, stErr == nil, "up=%v st=%v", upErr, stErr)
			require.NoError(t, stErr)
		})
	}

	// Invalid IPK types / nil checks.
	t.Run("invalid_ipk", func(t *testing.T) {
		require.Error(t, streaming.Verify(nil, nym, validSigBytes, msg, 0))
		require.Error(t, streaming.Verify((*bridge.IssuerPublicKey)(nil), nym, validSigBytes, msg, 0))
		require.Error(t, streaming.Verify(&bridge.IssuerPublicKey{}, nym, validSigBytes, msg, 0))
	})
}

func TestStreamingAriesNymScheme_EdgeCasesAndSmartcardPreserved(t *testing.T) {
	curve, tr, _, err := GetCurveAndTranslator(math.BLS12_381_BBS_GURVY)
	require.NoError(t, err)

	rng, err := curve.Rand()
	require.NoError(t, err)

	issuer := &aries.Issuer{Curve: curve}
	isk, err := issuer.NewKey([]string{"a1", "a2"})
	require.NoError(t, err)
	ipk := isk.Public().(*aries.IssuerPublicKey)

	user := &aries.User{Curve: curve, Rng: rng}
	sk, err := user.NewKey()
	require.NoError(t, err)
	nym, rNym, err := user.MakeNym(sk, ipk)
	require.NoError(t, err)

	upstream := &aries.NymSigner{Curve: curve, Rng: rng}
	streaming := newStreamingAriesNymScheme(curve, rng)

	msg := []byte("aries edge cases")
	validSig, err := streaming.Sign(sk, nym, rNym, ipk, msg)
	require.NoError(t, err)
	require.NoError(t, upstream.Verify(ipk, nym, validSig, msg, 0))
	require.NoError(t, streaming.Verify(ipk, nym, validSig, msg, 0))

	t.Run("non_canonical_response_scalar", func(t *testing.T) {
		sig := &aries.NymSignature{}
		require.NoError(t, proto.Unmarshal(validSig, sig))
		// MainSignature layout: G1 compressed commitment || 4-byte count || response scalars (ScalarByteSize each).
		// Overwrite the last scalar with GroupOrder (non-canonical).
		goBytes := curve.GroupOrder.Bytes()
		require.GreaterOrEqual(t, len(sig.MainSignature), len(goBytes))
		copy(sig.MainSignature[len(sig.MainSignature)-len(goBytes):], goBytes)
		raw, err := proto.Marshal(sig)
		require.NoError(t, err)

		require.Error(t, upstream.Verify(ipk, nym, raw, msg, 0))
		require.Error(t, streaming.Verify(ipk, nym, raw, msg, 0))
	})

	t.Run("nil_and_infinity_nym", func(t *testing.T) {
		require.Error(t, streaming.Verify(ipk, nil, validSig, msg, 0))

		infNym := curve.NewG1()
		upErr := upstream.Verify(ipk, infNym, validSig, msg, 0)
		stErr := streaming.Verify(ipk, infNym, validSig, msg, 0)
		assert.Equal(t, upErr == nil, stErr == nil)
	})

	t.Run("invalid_ipk_and_skIndex", func(t *testing.T) {
		require.Error(t, streaming.Verify(nil, nym, validSig, msg, 0))
		require.Error(t, streaming.Verify((*aries.IssuerPublicKey)(nil), nym, validSig, msg, 0))
		require.Error(t, streaming.Verify(&aries.IssuerPublicKey{}, nym, validSig, msg, 0))
		require.Error(t, streaming.Verify(ipk, nym, validSig, msg, -1))
		require.Error(t, streaming.Verify(ipk, nym, validSig, msg, len(ipk.PKwG.H)))

		badIPK := &aries.IssuerPublicKey{
			PKwG: &bbs.PublicKeyWithGenerators{
				H0: ipk.PKwG.H0,
				H:  []*math.G1{nil},
			},
		}
		require.Error(t, streaming.Verify(badIPK, nym, validSig, msg, 0))
	})

	t.Run("smartcard_wrapper_preserved_on_NewAries", func(t *testing.T) {
		fix := newNymTestFixture(t, math.BLS12_381_BBS_GURVY)
		sig := fix.sign(t, msg)
		_, err := fix.streamingCSP.Verify(fix.nymPK, sig, msg, &bccsp.IdemixNymSignerOpts{
			IssuerPK:    fix.ipk,
			IsSmartcard: true,
			NymEid:      nil,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "nym eid missing")
		assert.NotContains(t, err.Error(), "smartcard mode is unsupported")
		_ = tr
	})
}

func TestStreamingDLogNymScheme_CacheEvictionAndFailedDecodeNotCached(t *testing.T) {
	curve, tr, _, err := GetCurveAndTranslator(math.BN254)
	require.NoError(t, err)

	rng, err := curve.Rand()
	require.NoError(t, err)

	idmx := &dlogcrypto.Idemix{Curve: curve, Translator: tr}
	streaming := newStreamingDLogNymScheme(curve, tr)

	// Failed decode must not populate the cache.
	badPK := &dlogcrypto.IssuerPublicKey{}
	_, _, err = streaming.getBases(badPK)
	require.Error(t, err)
	streaming.mu.RLock()
	assert.Empty(t, streaming.bases)
	streaming.mu.RUnlock()

	// Insert > maxCachedIPKBases distinct IPKs and verify cache remains bounded.
	const totalIPKs = maxCachedIPKBases + 8
	msg := []byte("cache eviction test")
	for range totalIPKs {
		isk, err := idmx.NewIssuerKey([]string{"a1"}, rng, tr)
		require.NoError(t, err)
		ipk := &bridge.IssuerPublicKey{PK: isk.Ipk}
		sk := curve.NewRandomZr(rng)
		nym, rNym, err := idmx.MakeNym(sk, isk.Ipk, rng, tr)
		require.NoError(t, err)
		sig, err := streaming.Sign(sk, nym, rNym, ipk, msg)
		require.NoError(t, err)
		require.NoError(t, streaming.Verify(ipk, nym, sig, msg, 0))

		streaming.mu.RLock()
		assert.LessOrEqual(t, len(streaming.bases), maxCachedIPKBases)
		streaming.mu.RUnlock()
	}
}

func TestStreamingNymVerify_ConcurrentRace(t *testing.T) {
	curves := []math.CurveID{
		math.BN254,
		math.FP256BN_AMCL,
		math.BLS12_381_BBS_GURVY,
	}

	for _, curveID := range curves {
		t.Run(math.CurveIDToString(curveID), func(t *testing.T) {
			fix := newNymTestFixture(t, curveID)
			msg := bytes.Repeat([]byte("concurrent-verify-"), 1024)
			sig := fix.sign(t, msg)

			const workers = 16
			const iters = 10
			var wg sync.WaitGroup
			wg.Add(workers)
			for range workers {
				go func() {
					defer wg.Done()
					opts := &bccsp.IdemixNymSignerOpts{IssuerPK: fix.ipk}
					for range iters {
						valid, err := fix.streamingCSP.Verify(fix.nymPK, sig, msg, opts)
						assert.NoError(t, err)
						assert.True(t, valid)
					}
				}()
			}
			wg.Wait()
		})
	}
}
