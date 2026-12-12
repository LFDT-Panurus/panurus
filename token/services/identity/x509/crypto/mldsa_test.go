/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto/mldsa"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto/csp"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/hyperledger/fabric-lib-go/bccsp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var mldsaParams = map[string]mldsa.Parameters{
	"ML-DSA-44": mldsa.MLDSA44(),
	"ML-DSA-65": mldsa.MLDSA65(),
	"ML-DSA-87": mldsa.MLDSA87(),
}

func TestMLDSAFullIdentity(t *testing.T) {
	for name, params := range mldsaParams {
		t.Run(name, func(t *testing.T) {
			ca := NewTestMLDSACertificate(t, params, NewTestCATemplate("ca"), nil)
			leaf := NewTestMLDSACertificate(t, params, NewTestLeafTemplate("alice"), ca)

			keyStore := csp.NewKVSStore(kvs.NewTrackedMemory())
			cspInstance, err := GetDefaultBCCSP(keyStore)
			require.NoError(t, err)
			factory := NewIdentityFactory(cspInstance, bccsp.SHA2)

			info := &SigningIdentityInfo{
				PublicSigner:  leaf.PEM,
				PrivateSigner: &KeyInfo{KeyIdentifier: "k", KeyMaterial: MLDSAKeyPEM(t, leaf)},
			}
			id, err := factory.GetFullIdentity(info)
			require.NoError(t, err)

			msg := []byte("post-quantum message")
			sig, err := id.Sign(msg)
			require.NoError(t, err)
			require.NoError(t, id.Verify(msg, sig))
			require.Error(t, id.Verify([]byte("other"), sig))

			// Pure ML-DSA: a stdlib verifier accepts the signature over the raw message.
			require.NoError(t, mldsa.Verify(leaf.Signer.Public().(*mldsa.PublicKey), msg, sig, nil))

			// The key is now in the keystore: deserialize the identity.
			raw, err := id.Serialize()
			require.NoError(t, err)
			again, err := factory.DeserializeFullIdentity(raw)
			require.NoError(t, err)
			sig2, err := again.Sign(msg)
			require.NoError(t, err)
			require.NoError(t, id.Verify(msg, sig2))

			// Verify-only path and the stand-alone deserializer.
			vid, err := factory.GetIdentity(&SigningIdentityInfo{PublicSigner: leaf.PEM})
			require.NoError(t, err)
			require.NoError(t, vid.Verify(msg, sig))
			v, err := DeserializeVerifier(raw)
			require.NoError(t, err)
			require.NoError(t, v.Verify(msg, sig))
			require.Error(t, v.Verify(msg, sig[:len(sig)-1]))
			require.Error(t, v.Verify(msg, nil))
		})
	}
}

func TestMLDSAOwnerCertificates(t *testing.T) {
	ecRoot := NewTestCertificate(t, NewTestCATemplate("ec-root"), nil)
	pqRoot := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestCATemplate("pq-root"), nil)
	pqLeaf := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestLeafTemplate("pq"), pqRoot)
	pqUnderEC := NewTestMLDSACertificate(t, mldsa.MLDSA44(), NewTestLeafTemplate("mixed"), ecRoot)
	ecUnderPQ := NewTestCertificate(t, NewTestLeafTemplate("ec"), nil)

	cas, err := NewOwnerCAs([][]byte{ecRoot.PEM, pqRoot.PEM}, nil, nil)
	require.NoError(t, err)

	for _, c := range []*TestCertificate{pqLeaf, pqUnderEC} {
		parsed, err := ParseOwnerCertificate(c.PEM)
		require.NoError(t, err)
		require.NoError(t, cas.VerifyOwner(parsed))
	}

	// A certificate not issued by a trusted root is rejected, whatever its algorithm.
	parsed, err := ParseOwnerCertificate(ecUnderPQ.PEM)
	require.NoError(t, err)
	require.Error(t, cas.VerifyOwner(parsed))
	forged := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestLeafTemplate("pq"), nil)
	parsed, err = ParseOwnerCertificate(forged.PEM)
	require.NoError(t, err)
	require.Error(t, cas.VerifyOwner(parsed))
}

func TestIsSupportedPublicKey(t *testing.T) {
	ec := NewTestCertificate(t, NewTestLeafTemplate("ec"), nil)
	pq := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestLeafTemplate("pq"), nil)
	assert.True(t, IsSupportedPublicKey(ec.Cert.PublicKey))
	assert.True(t, IsSupportedPublicKey(pq.Cert.PublicKey))
	assert.False(t, IsSupportedPublicKey("not a key"))
	assert.False(t, IsSupportedPublicKey(nil))
}

func TestMLDSAVerifier_InvalidKey(t *testing.T) {
	require.Error(t, NewMLDSAVerifier(nil).Verify([]byte("m"), []byte("s")))
	require.Error(t, NewMLDSAVerifier(&mldsa.PublicKey{}).Verify([]byte("m"), []byte("s")))
}

func TestMLDSAPrivateKeyMustMatchCertificate(t *testing.T) {
	ca := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestCATemplate("ca"), nil)
	leaf := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestLeafTemplate("alice"), ca)
	other := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestLeafTemplate("bob"), ca)

	cspInstance, err := GetDefaultBCCSP(csp.NewKVSStore(kvs.NewTrackedMemory()))
	require.NoError(t, err)
	_, err = NewIdentityFactory(cspInstance, bccsp.SHA2).GetFullIdentity(&SigningIdentityInfo{
		PublicSigner:  leaf.PEM,
		PrivateSigner: &KeyInfo{KeyIdentifier: "k", KeyMaterial: MLDSAKeyPEM(t, other)},
	})
	require.ErrorContains(t, err, "does not match")
}

func TestMLDSAInvalidHashFamilyRejected(t *testing.T) {
	ca := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestCATemplate("ca"), nil)
	leaf := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestLeafTemplate("alice"), ca)
	cspInstance, err := GetDefaultBCCSP(csp.NewKVSStore(kvs.NewTrackedMemory()))
	require.NoError(t, err)
	id, err := NewIdentityFactory(cspInstance, "INVALID").GetFullIdentity(&SigningIdentityInfo{
		PublicSigner:  leaf.PEM,
		PrivateSigner: &KeyInfo{KeyIdentifier: "k", KeyMaterial: MLDSAKeyPEM(t, leaf)},
	})
	require.NoError(t, err)
	_, err = id.Sign([]byte("m"))
	require.Error(t, err)
}
