/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto/x509test"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
	"github.com/stretchr/testify/require"
)

type TestCertificate = x509test.TestCertificate

func GenerateTestCert(t *testing.T) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: "test.example.com",
		},
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(time.Hour),
		KeyUsage:  x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes}), priv
}

func NewTestCATemplate(cn string) *x509.Certificate {
	return x509test.NewTestCATemplate(cn)
}

func NewTestLeafTemplate(cn string) *x509.Certificate {
	return x509test.NewTestLeafTemplate(cn)
}

func NewTestCertificate(tb testing.TB, template *x509.Certificate, parent *TestCertificate) *TestCertificate {
	tb.Helper()

	return x509test.NewTestCertificate(tb, template, parent)
}

func NewTestMLDSACertificate(tb testing.TB, params mldsa.Parameters, template *x509.Certificate, parent *TestCertificate) *TestCertificate {
	tb.Helper()

	return x509test.NewTestMLDSACertificate(tb, params, template, parent)
}

func MLDSAKeyPEM(tb testing.TB, c *TestCertificate) []byte {
	tb.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(c.Signer)
	require.NoError(tb, err)

	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func NewTestCRL(tb testing.TB, issuer *TestCertificate, number int64, thisUpdate, nextUpdate time.Time, revoked ...*x509.Certificate) []byte {
	tb.Helper()

	return x509test.NewTestCRL(tb, issuer, number, thisUpdate, nextUpdate, revoked...)
}

// getSigningIdentity retrieves a signing identity from the passed arguments.
// If keyStorePath is empty, then it is assumed that the key is at configPath/keystore
func getSigningIdentity(conf *Config, bccspConfig *BCCSP, keyStore bccsp.KeyStore) (driver.FullIdentity, error) {
	if conf == nil {
		return nil, errors.New("nil config")
	}
	factory, err := getIdentityFactory(conf, bccspConfig, keyStore)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get identity factory")
	}
	signingIdentity, err := factory.GetFullIdentity(conf.SigningIdentity)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get signing identity")
	}

	return signingIdentity, nil
}
