/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"testing"

	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/identity/idemixnym/mock"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym"
	kvs2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/stretchr/testify/require"
)

type multiIssuerWallet struct {
	idemixKM *idemix.KeyManager
	nymKM    *idemixnym.KeyManager
	conf     *crypto.Config
	curveID  math.CurveID
}

func newMultiIssuerWallet(tb testing.TB, dir string, curveID math.CurveID) *multiIssuerWallet {
	tb.Helper()
	conf, err := crypto.NewConfig(dir)
	require.NoError(tb, err)
	kvs, err := kvs2.NewInMemory()
	require.NoError(tb, err)
	keyStore, err := crypto.NewKeyStore(curveID, kvs2.Keystore(kvs))
	require.NoError(tb, err)
	csp, err := crypto.NewBCCSP(keyStore, curveID)
	require.NoError(tb, err)
	backend, err := idemix.NewKeyManager(conf, types.EidNymRhNym, csp)
	require.NoError(tb, err)

	return &multiIssuerWallet{
		idemixKM: backend,
		nymKM:    idemixnym.NewKeyManager(backend, &mock.IdentityStoreService{}),
		conf:     conf,
		curveID:  curveID,
	}
}

func newMultiIssuerDeserializer(tb testing.TB, wallets ...*multiIssuerWallet) *Deserializer {
	tb.Helper()
	pp := &v1.PublicParams{}
	for _, w := range wallets {
		pp.IdemixIssuerPublicKeys = append(pp.IdemixIssuerPublicKeys, &v1.IdemixIssuerPublicKey{
			PublicKey: w.conf.Ipk,
			Curve:     w.curveID,
		})
	}
	d, err := NewDeserializer(pp)
	require.NoError(tb, err)

	return d
}

func TestMultiIdemixIssuerVerificationAndAudit(t *testing.T) {
	issuerA := newMultiIssuerWallet(t, idemixTestdata+"bls12_381_bbs/idemix", math.BLS12_381_BBS_GURVY)
	issuerB := newMultiIssuerWallet(t, idemixTestdata+"bls12_381_bbs_gurvy/idemix", math.BLS12_381_BBS_GURVY)
	untrusted := newMultiIssuerWallet(t, "../testdata/bn254/idemix", math.BN254)

	// issuerB is at index 1 (not index 0): verification and auditing must check
	// all configured idemix issuers rather than stopping at the first one.
	d := newMultiIssuerDeserializer(t, issuerA, issuerB)
	msg := []byte("multi-issuer-transfer-payload")

	t.Run("idemixnym from second issuer verifies and audits", func(t *testing.T) {
		desc, err := issuerB.nymKM.Identity(t.Context(), nil)
		require.NoError(t, err)
		owner, err := identity.WrapWithType(idemixnym.IdentityType, desc.Identity)
		require.NoError(t, err)

		sigma, err := desc.Signer.Sign(msg)
		require.NoError(t, err)

		verifier, err := d.GetOwnerVerifier(t.Context(), owner)
		require.NoError(t, err)
		require.NoError(t, verifier.Verify(msg, sigma))
		require.Error(t, verifier.Verify([]byte("tampered"), sigma))

		require.NoError(t, d.MatchIdentity(t.Context(), owner, desc.AuditInfo))
		matcher, err := d.GetAuditInfoMatcher(t.Context(), owner, desc.AuditInfo)
		require.NoError(t, err)
		require.NoError(t, matcher.Match(t.Context(), owner))

		// Mismatched owner from issuerA must not match issuerB's audit info.
		otherDesc, err := issuerA.nymKM.Identity(t.Context(), nil)
		require.NoError(t, err)
		otherOwner, err := identity.WrapWithType(idemixnym.IdentityType, otherDesc.Identity)
		require.NoError(t, err)
		require.Error(t, d.MatchIdentity(t.Context(), otherOwner, desc.AuditInfo))
	})

	t.Run("idemix from second issuer verifies and audits", func(t *testing.T) {
		desc, err := issuerB.idemixKM.Identity(t.Context(), nil)
		require.NoError(t, err)
		owner, err := identity.WrapWithType(idemix.IdentityType, desc.Identity)
		require.NoError(t, err)

		sigma, err := desc.Signer.Sign(msg)
		require.NoError(t, err)

		verifier, err := d.GetOwnerVerifier(t.Context(), owner)
		require.NoError(t, err)
		require.NoError(t, verifier.Verify(msg, sigma))
		require.Error(t, verifier.Verify([]byte("tampered"), sigma))

		require.NoError(t, d.MatchIdentity(t.Context(), owner, desc.AuditInfo))
		matcher, err := d.GetAuditInfoMatcher(t.Context(), owner, desc.AuditInfo)
		require.NoError(t, err)
		require.NoError(t, matcher.Match(t.Context(), owner))
	})

	t.Run("cross-issuer boolpolicy verifies both branches and audits", func(t *testing.T) {
		descA, err := issuerA.nymKM.Identity(t.Context(), nil)
		require.NoError(t, err)
		memberA, err := identity.WrapWithType(idemixnym.IdentityType, descA.Identity)
		require.NoError(t, err)

		descB, err := issuerB.nymKM.Identity(t.Context(), nil)
		require.NoError(t, err)
		memberB, err := identity.WrapWithType(idemixnym.IdentityType, descB.Identity)
		require.NoError(t, err)

		policyOwner, err := boolpolicy.WrapPolicyIdentity("$0 OR $1", memberA, memberB)
		require.NoError(t, err)
		policyAuditInfo, err := boolpolicy.WrapAuditInfo([][]byte{descA.AuditInfo, descB.AuditInfo})
		require.NoError(t, err)

		verifier, err := d.GetOwnerVerifier(t.Context(), policyOwner)
		require.NoError(t, err)

		// Branch $0 (issuerA) satisfies "$0 OR $1".
		sigA, err := descA.Signer.Sign(msg)
		require.NoError(t, err)
		policySigA, err := (&boolpolicy.PolicySignature{Signatures: [][]byte{sigA, nil}}).Bytes()
		require.NoError(t, err)
		require.NoError(t, verifier.Verify(msg, policySigA))

		// Branch $1 (issuerB) also satisfies "$0 OR $1".
		sigB, err := descB.Signer.Sign(msg)
		require.NoError(t, err)
		policySigB, err := (&boolpolicy.PolicySignature{Signatures: [][]byte{nil, sigB}}).Bytes()
		require.NoError(t, err)
		require.NoError(t, verifier.Verify(msg, policySigB))
		require.Error(t, verifier.Verify([]byte("tampered"), policySigB))

		// Audit matching succeeds for the composite policy identity and rejects swapped audit info.
		require.NoError(t, d.MatchIdentity(t.Context(), policyOwner, policyAuditInfo))
		swappedAuditInfo, err := boolpolicy.WrapAuditInfo([][]byte{descB.AuditInfo, descA.AuditInfo})
		require.NoError(t, err)
		require.Error(t, d.MatchIdentity(t.Context(), policyOwner, swappedAuditInfo))
	})

	t.Run("unregistered issuer is rejected for verification and audit", func(t *testing.T) {
		desc, err := untrusted.nymKM.Identity(t.Context(), nil)
		require.NoError(t, err)
		owner, err := identity.WrapWithType(idemixnym.IdentityType, desc.Identity)
		require.NoError(t, err)

		sigma, err := desc.Signer.Sign(msg)
		require.NoError(t, err)

		verifier, err := d.GetOwnerVerifier(t.Context(), owner)
		require.NoError(t, err)
		require.Error(t, verifier.Verify(msg, sigma))
		require.Error(t, d.MatchIdentity(t.Context(), owner, desc.AuditInfo))
	})

	t.Run("mixed-curve issuers accept second issuer", func(t *testing.T) {
		mixed := newMultiIssuerDeserializer(t, untrusted, issuerB)

		desc, err := issuerB.nymKM.Identity(t.Context(), nil)
		require.NoError(t, err)
		owner, err := identity.WrapWithType(idemixnym.IdentityType, desc.Identity)
		require.NoError(t, err)

		sigma, err := desc.Signer.Sign(msg)
		require.NoError(t, err)

		verifier, err := mixed.GetOwnerVerifier(t.Context(), owner)
		require.NoError(t, err)
		require.NoError(t, verifier.Verify(msg, sigma))
		require.NoError(t, mixed.MatchIdentity(t.Context(), owner, desc.AuditInfo))
	})
}
