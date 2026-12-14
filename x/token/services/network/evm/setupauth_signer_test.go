/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	ix509 "github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	crypto2 "github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
)

// testSigner is an ephemeral P-256 signer with a wrapped x509 identity.
type testSigner struct {
	Signer tdriver.Signer
	ID     tdriver.Identity
}

// newECDSASigner returns a testSigner with a fresh key and self-signed certificate.
func newECDSASigner() (*testSigner, error) {
	sk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "evm-test-signer"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &sk.PublicKey, sk)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create self-signed certificate")
	}
	id, err := identity.WrapWithType(ix509.IdentityType, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if err != nil {
		return nil, errors.Wrap(err, "failed wrapping identity")
	}

	return &testSigner{Signer: crypto2.NewEcdsaSigner(sk), ID: id}, nil
}

// Sign signs message with the underlying signer.
func (s *testSigner) Sign(message []byte) ([]byte, error) { return s.Signer.Sign(message) }

// Serialize returns the wrapped x509 identity.
func (s *testSigner) Serialize() ([]byte, error) { return s.ID, nil }
