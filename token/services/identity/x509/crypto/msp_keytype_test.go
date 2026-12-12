/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
	"github.com/stretchr/testify/require"
)

type stubKey struct{}

func (stubKey) Bytes() ([]byte, error) { return nil, nil }
func (stubKey) SKI() []byte            { return []byte("ski") }
func (stubKey) Symmetric() bool        { return false }
func (stubKey) Private() bool          { return false }
func (stubKey) PublicKey() (bccsp.Key, error) {
	return stubKey{}, nil
}

// permissiveBCCSP accepts any certificate and holds no private key.
type permissiveBCCSP struct{ bccsp.BCCSP }

func (permissiveBCCSP) KeyImport(any, bccsp.KeyImportOpts) (bccsp.Key, error) { return stubKey{}, nil }
func (permissiveBCCSP) GetKey([]byte) (bccsp.Key, error)                      { return nil, errors.New("not found") }

// noMLDSABCCSP mimics a provider without ML-DSA support, such as the PKCS#11 one.
type noMLDSABCCSP struct{ bccsp.BCCSP }

func (b noMLDSABCCSP) KeyImport(raw any, opts bccsp.KeyImportOpts) (bccsp.Key, error) {
	if cert, ok := raw.(*x509.Certificate); ok {
		if _, isMLDSA := cert.PublicKey.(*mldsa.PublicKey); isMLDSA {
			return nil, errors.New("ML-DSA not supported")
		}
	}
	switch opts.(type) {
	case *bccsp.MLDSAPrivateKeyImportOpts, *bccsp.MLDSAGoPublicKeyImportOpts:
		return nil, errors.New("ML-DSA not supported")
	}

	return b.BCCSP.KeyImport(raw, opts)
}

func TestGetFullIdentityUnsupportedKeyType(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	tmpl := NewTestLeafTemplate("ed")
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)

	factory := NewIdentityFactory(permissiveBCCSP{}, bccsp.SHA2)
	_, err = factory.GetFullIdentity(&SigningIdentityInfo{
		PublicSigner:  certPEM,
		PrivateSigner: &KeyInfo{KeyIdentifier: "k", KeyMaterial: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})},
	})
	require.ErrorContains(t, err, "unsupported public key type")
}

func TestMLDSAWithBCCSPWithoutMLDSASupport(t *testing.T) {
	ca := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestCATemplate("ca"), nil)
	leaf := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestLeafTemplate("alice"), ca)

	base, err := GetDefaultBCCSP(nil)
	require.NoError(t, err)
	factory := NewIdentityFactory(noMLDSABCCSP{BCCSP: base}, bccsp.SHA2)

	_, err = factory.GetFullIdentity(&SigningIdentityInfo{
		PublicSigner:  leaf.PEM,
		PrivateSigner: &KeyInfo{KeyIdentifier: "k", KeyMaterial: MLDSAKeyPEM(t, leaf)},
	})
	require.Error(t, err)

	_, err = factory.GetIdentity(&SigningIdentityInfo{PublicSigner: leaf.PEM})
	require.Error(t, err)

	_, err = factory.DeserializeFullIdentity(leaf.PEM)
	require.Error(t, err)
}

func TestSignedDataWithoutCertificate(t *testing.T) {
	base, err := GetDefaultBCCSP(nil)
	require.NoError(t, err)
	id := &verifyingIdentity{bccsp: base, SignatureHashFamily: bccsp.SHA2}
	require.NotPanics(t, func() {
		d, err := id.signedData([]byte("msg"))
		require.NoError(t, err)
		require.Len(t, d, 32) // digest: the ECDSA mode
	})
}

func TestGetFullIdentityMismatchedKeyNotPersisted(t *testing.T) {
	certA := NewTestCertificate(t, NewTestLeafTemplate("alice"), nil)
	certB := NewTestCertificate(t, NewTestLeafTemplate("bob"), nil)
	keyBDER, err := x509.MarshalECPrivateKey(certB.Key)
	require.NoError(t, err)
	keyBPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBDER})

	ks := &FakeKeyStore{}
	ks.GetKeyReturns(nil, errors.New("not found"))
	ks.StoreKeyReturns(nil)
	base, err := GetDefaultBCCSP(ks)
	require.NoError(t, err)

	factory := NewIdentityFactory(base, bccsp.SHA2)
	_, err = factory.GetFullIdentity(&SigningIdentityInfo{
		PublicSigner:  certA.PEM,
		PrivateSigner: &KeyInfo{KeyIdentifier: "wrong", KeyMaterial: keyBPEM},
	})
	require.ErrorContains(t, err, "private key does not match")
	require.Equal(t, 0, ks.StoreKeyCallCount(), "mismatched private key must not be persisted to keystore")
}

func TestDeserializeFullIdentityRejectsNonPrivateKey(t *testing.T) {
	cert := NewTestCertificate(t, NewTestLeafTemplate("alice"), nil)
	ks := &FakeKeyStore{}
	ks.GetKeyReturns(stubKey{}, nil)
	base, err := GetDefaultBCCSP(ks)
	require.NoError(t, err)

	factory := NewIdentityFactory(base, bccsp.SHA2)
	_, err = factory.DeserializeFullIdentity(cert.PEM)
	require.ErrorContains(t, err, "not a private key")
}

func TestECDSAVerifierRejectsTrailingBytes(t *testing.T) {
	certPEM, priv := GenerateTestCert(t)
	_ = certPEM
	signer := NewEcdsaSigner(priv)
	verifier := NewECDSAVerifier(&priv.PublicKey)

	msg := []byte("canonical-check")
	sig, err := signer.Sign(msg)
	require.NoError(t, err)
	require.NoError(t, verifier.Verify(msg, sig))
	require.Error(t, verifier.Verify(msg, append(sig, 0x00)))
}
