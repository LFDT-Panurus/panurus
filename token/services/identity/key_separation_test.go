/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package identity_test

// Follow-up to GHSA-fp75-wf9h-gh57: tests two claims a review of the ttx ack fix made about two
// sibling signing sites (endorse.go's token-request signer and interop/htlc's ClaimSigner) that
// also sign with a token-provider-resolved identity:
//  1. by default, Provider's signer resolution is disjoint from the FSC node's default identity
//     (the key the FSC remote view API accepts a command signature from), so neither sibling site
//     can be driven with the node's view-API key;
//  2. that separation is a property of key *registration*, not of the key material: an operator
//     who imports the FSC node's own cert and key into an x509 wallet does get back a working
//     signer for that identity.
//
// This does not attempt to shape either sibling site's signed bytes into a parseable FSC command;
// that is left open.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	stdx509 "crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/id"
	kmsdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/id/kms/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/sig"
	"github.com/stretchr/testify/require"
)

func newECDSAKeyPair(t *testing.T) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &stdx509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-node"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     stdx509.KeyUsageDigitalSignature,
	}
	der, err := stdx509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := stdx509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	return certPEM, keyPEM
}

// fscConfig is the minimal kmsdriver.Config the file KMS driver needs: fsc.identity.cert/key.file.
type fscConfig struct{ paths map[string]string }

func (c fscConfig) GetPath(k string) string      { return c.paths[k] }
func (fscConfig) GetStringSlice(string) []string { return nil }
func (fscConfig) TranslatePath(p string) string  { return p }

type testFileKMSDriver struct{}

func (testFileKMSDriver) Load(_ context.Context, c kmsdriver.Config) (*kmsdriver.Identity, error) {
	certPEM, err := os.ReadFile(c.GetPath("fsc.identity.cert.file"))
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(c.GetPath("fsc.identity.key.file"))
	if err != nil {
		return nil, err
	}
	signer, err := sig.NewSigner(keyPEM)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, stdx509.CertificateInvalidError{}
	}
	cert, err := stdx509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	verifier, err := sig.NewVerifier(cert.PublicKey)
	if err != nil {
		return nil, err
	}

	return &kmsdriver.Identity{
		ID:       view.Identity(certPEM),
		Signer:   signer,
		Verifier: verifier,
	}, nil
}

// fscNodeIdentity loads an id.Service the way the FSC SDK does, with testFileKMSDriver, a local
// copy of FSC's file KMS driver, and returns its default identity: the one whose signature the
// remote view API accepts as a command.
func fscNodeIdentity(t *testing.T, certPEM, keyPEM []byte) (driver.Identity, string, string) {
	t.Helper()

	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))

	des := sig.NewMultiplexDeserializer()
	sigService := sig.NewService(des, nil, nil)
	idp, err := id.NewService(t.Context(), fscConfig{paths: map[string]string{
		"fsc.identity.cert.file": certFile,
		"fsc.identity.key.file":  keyFile,
	}}, sigService, nil, testFileKMSDriver{})
	require.NoError(t, err)

	return driver.Identity(idp.DefaultIdentity()), certFile, keyFile
}

// newX509KeyManager loads a real x509 token wallet from the given cert and key PEMs.
func newX509KeyManager(t *testing.T, certPEM, keyPEM []byte) *x509.KeyManager {
	t.Helper()

	mspDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(mspDir, "signcerts"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(mspDir, "keystore"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(mspDir, "signcerts", "cert.pem"), certPEM, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(mspDir, "keystore", "priv_sk"), keyPEM, 0o600))

	ks := x509.NewKeyStore(kvs.NewTrackedMemory())
	km, _, err := x509.NewKeyManager(mspDir, nil, ks)
	require.NoError(t, err, "an x509 wallet with valid cert+key must load")

	return km
}

// TestIdentityProviderDoesNotResolveTheFSCNodeIdentity is claim 1: a real token identity.Provider
// backed by real KVS storage and a real x509 wallet (with its own distinct keypair) resolves its
// own wallet identity but neither claims nor resolves a signer for the FSC node's default identity.
func TestIdentityProviderDoesNotResolveTheFSCNodeIdentity(t *testing.T) {
	nodeCertPEM, nodeKeyPEM := newECDSAKeyPair(t)
	nodeIdentity, _, _ := fscNodeIdentity(t, nodeCertPEM, nodeKeyPEM)

	// A normally configured token x509 wallet has its own keypair, distinct from the FSC node key.
	walletCertPEM, walletKeyPEM := newECDSAKeyPair(t)
	km := newX509KeyManager(t, walletCertPEM, walletKeyPEM)
	walletID, err := km.Identity(t.Context(), nil)
	require.NoError(t, err)

	memKVS, err := kvs.NewInMemory()
	require.NoError(t, err)
	storage := kvs.NewIdentityStore(memKVS, token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"})
	provider := identity.NewProvider(logging.MustGetLogger(), storage, km, nil, nil, nil)
	walletVerifier, err := km.DeserializeVerifier(t.Context(), walletID.Identity)
	require.NoError(t, err)
	require.NoError(t, provider.RegisterSigner(t.Context(), walletID.Identity, km.SigningIdentity(), walletVerifier, nil, false))

	// Sanity check: the provider is live and resolves its own registered wallet identity.
	isWalletMe, err := provider.IsMe(t.Context(), walletID.Identity)
	require.NoError(t, err)
	require.True(t, isWalletMe, "the token provider must recognize its own registered wallet identity")
	walletSigner, err := provider.GetSigner(t.Context(), walletID.Identity)
	require.NoError(t, err)
	require.NotNil(t, walletSigner)

	// Claim 1: the FSC node identity is not registered in the token provider and cannot be resolved.
	isMe, err := provider.IsMe(t.Context(), nodeIdentity)
	require.NoError(t, err, "IsMe must not error just because the identity is unknown")
	require.False(t, isMe, "the token provider must not claim the FSC node identity as its own")

	_, err = provider.GetSigner(t.Context(), nodeIdentity)
	require.Error(t, err, "the token provider must not produce a signer for the FSC node identity")
}

// TestX509WalletCanBeMisconfiguredToShareTheFSCNodeKey is claim 2: the separation above is not
// inherent to the key material. An operator who points an x509 wallet's signcerts/keystore at the
// very same cert.pem/key.pem files used for fsc.identity.cert.file/key.file gets back a wallet
// whose identity is the FSC node identity and whose signer works -- the precondition a review
// flagged as unverified. This requires a deliberate operator misconfiguration; it is not the default
// (see the previous test).
func TestX509WalletCanBeMisconfiguredToShareTheFSCNodeKey(t *testing.T) {
	certPEM, keyPEM := newECDSAKeyPair(t)
	nodeIdentity, _, _ := fscNodeIdentity(t, certPEM, keyPEM)

	km := newX509KeyManager(t, certPEM, keyPEM)

	walletIdentity, err := km.Identity(t.Context(), nil)
	require.NoError(t, err)
	require.Equal(t, nodeIdentity.UniqueID(), walletIdentity.Identity.UniqueID(),
		"the misconfigured wallet's identity must be the FSC node identity")

	signer := km.SigningIdentity()
	require.NotNil(t, signer, "the misconfigured wallet must be able to sign as the FSC node")
	sigma, err := signer.Sign([]byte("anything a peer chooses"))
	require.NoError(t, err)
	require.NotEmpty(t, sigma)

	// and DeserializeSigner, the path Provider.resolveSigner falls back to, resolves it too
	signerFromRaw, err := km.DeserializeSigner(t.Context(), walletIdentity.Identity)
	require.NoError(t, err)
	sigma2, err := signerFromRaw.Sign([]byte("anything a peer chooses"))
	require.NoError(t, err)
	require.NotEmpty(t, sigma2)
}
