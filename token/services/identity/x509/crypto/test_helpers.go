/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto"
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

	"github.com/stretchr/testify/require"
)

// generateTestCertWithCNAndKey is the base helper that generates a test certificate with a given CommonName
// and returns both the PEM-encoded certificate and the matching private key.
func generateTestCertWithCNAndKey(t *testing.T, cn string) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: cn,
		},
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(time.Hour),
		KeyUsage:  x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})

	return certPEM, priv
}

// GenerateTestCertWithCN generates a test certificate with a given CommonName.
// Returns only the PEM-encoded certificate (without the private key).
// This is a convenience wrapper for tests that only need the certificate.
func GenerateTestCertWithCN(t *testing.T, cn string) []byte {
	t.Helper()
	certPEM, _ := generateTestCertWithCNAndKey(t, cn)

	return certPEM
}

// generateTestCert generates a test certificate with a default CommonName and returns both
// the PEM-encoded certificate and the matching private key.
// This is a convenience wrapper for tests that need both the certificate and key.
func GenerateTestCert(t *testing.T) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()

	return generateTestCertWithCNAndKey(t, "test.example.com")
}

// TestCertificate is a test certificate with its key and PEM encoding.
type TestCertificate struct {
	Cert *x509.Certificate
	// Key is the ECDSA private key, nil for an ML-DSA certificate.
	Key *ecdsa.PrivateKey
	// Signer is the private key, ECDSA or ML-DSA.
	Signer crypto.Signer
	PEM    []byte
}

// NewTestCATemplate returns a CA certificate template with the given CommonName.
func NewTestCATemplate(cn string) *x509.Certificate {
	return &x509.Certificate{
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
}

// NewTestLeafTemplate returns a non-CA certificate template with the given CommonName.
func NewTestLeafTemplate(cn string) *x509.Certificate {
	return &x509.Certificate{
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
}

// NewTestCertificate creates a certificate from template with a fresh P-256 key and a random serial.
// It is signed by parent, or self-signed if parent is nil.
func NewTestCertificate(tb testing.TB, template *x509.Certificate, parent *TestCertificate) *TestCertificate {
	tb.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(tb, err)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	require.NoError(tb, err)
	tmpl := *template
	tmpl.SerialNumber = serial

	issuer, signer := &tmpl, priv
	if parent != nil {
		issuer, signer = parent.Cert, parent.Key
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, issuer, &priv.PublicKey, signer)
	require.NoError(tb, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(tb, err)

	return &TestCertificate{
		Cert:   cert,
		Key:    priv,
		Signer: priv,
		PEM:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}
}

// NewTestMLDSACertificate creates a certificate from template with a fresh ML-DSA key of the given parameters.
// It is signed by parent, which can be an ECDSA or an ML-DSA certificate, or self-signed if parent is nil.
func NewTestMLDSACertificate(tb testing.TB, params mldsa.Parameters, template *x509.Certificate, parent *TestCertificate) *TestCertificate {
	tb.Helper()
	priv, err := mldsa.GenerateKey(params)
	require.NoError(tb, err)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	require.NoError(tb, err)
	tmpl := *template
	tmpl.SerialNumber = serial

	issuer, signer := &tmpl, crypto.Signer(priv)
	if parent != nil {
		issuer, signer = parent.Cert, parent.Signer
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, issuer, priv.PublicKey(), signer)
	require.NoError(tb, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(tb, err)

	return &TestCertificate{
		Cert:   cert,
		Signer: priv,
		PEM:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}
}

// MLDSAKeyPEM returns the PKCS#8 PEM encoding of the ML-DSA private key of c.
func MLDSAKeyPEM(tb testing.TB, c *TestCertificate) []byte {
	tb.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(c.Signer)
	require.NoError(tb, err)

	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

// NewTestCRL creates a PEM-encoded X.509 v2 CRL signed by issuer revoking the passed certificates.
// If thisUpdate or nextUpdate is zero, a default validity window around now is used.
func NewTestCRL(tb testing.TB, issuer *TestCertificate, number int64, thisUpdate, nextUpdate time.Time, revoked ...*x509.Certificate) []byte {
	tb.Helper()
	now := time.Now()
	if thisUpdate.IsZero() {
		thisUpdate = now.Add(-time.Hour)
	}
	if nextUpdate.IsZero() {
		nextUpdate = now.Add(time.Hour)
	}
	entries := make([]x509.RevocationListEntry, 0, len(revoked))
	for _, c := range revoked {
		entries = append(entries, x509.RevocationListEntry{
			SerialNumber:   c.SerialNumber,
			RevocationTime: thisUpdate,
		})
	}
	tmpl := &x509.RevocationList{
		Number:                    big.NewInt(number),
		ThisUpdate:                thisUpdate,
		NextUpdate:                nextUpdate,
		RevokedCertificateEntries: entries,
	}
	der, err := x509.CreateRevocationList(rand.Reader, tmpl, issuer.Cert, issuer.Signer)
	require.NoError(tb, err)

	return pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der})
}
