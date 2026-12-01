/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	zkatdriver "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeTestX509PEM(t *testing.T, cn string) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestNewOwnerEIDResolver_X509Only(t *testing.T) {
	resolver := zkatdriver.NewOwnerEIDResolver()

	t.Run("extracts EID from typed X.509 owner", func(t *testing.T) {
		owner, err := identity.WrapWithType(driver.X509IdentityType, makeTestX509PEM(t, "alice@org1"))
		require.NoError(t, err)

		eID, err := resolver.ResolveOwnerEnrollmentID(owner)
		require.NoError(t, err)
		assert.Equal(t, "alice", eID)
	})

	t.Run("extracts EID from raw X.509 PEM owner", func(t *testing.T) {
		eID, err := resolver.ResolveOwnerEnrollmentID(makeTestX509PEM(t, "bob"))
		require.NoError(t, err)
		assert.Equal(t, "bob", eID)
	})

	t.Run("returns ErrUnresolvableIdentity for non-X.509 typed owner", func(t *testing.T) {
		owner, err := identity.WrapWithType(driver.IdemixIdentityType, []byte("nym"))
		require.NoError(t, err)

		_, err = resolver.ResolveOwnerEnrollmentID(owner)
		require.ErrorIs(t, err, driver.ErrUnresolvableIdentity)
	})
}
