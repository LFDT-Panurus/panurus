/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package deserializer_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/deserializer"
	x509crypto "github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/stretchr/testify/require"
)

// Fixed self-signed P-256 test certificate (CN=alice@org1) used as a deterministic
// fuzz seed corpus entry.
const fuzzTestX509CertPEM = `-----BEGIN CERTIFICATE-----
MIIBfjCCASWgAwIBAgIUcb9cMnuRr448qroCYT6J5pYM7b0wCgYIKoZIzj0EAwIw
FTETMBEGA1UEAwwKYWxpY2VAb3JnMTAeFw0yNjEyMDEwMzU5NTlaFw0zNjExMjgw
MzU5NTlaMBUxEzARBgNVBAMMCmFsaWNlQG9yZzEwWTATBgcqhkjOPQIBBggqhkjO
PQMBBwNCAATEkk2ZdWf78Q+NywCah16z2EhmoYgPdkL0f1WlnoYh0oE/Gvxn8OvI
CmfczPyf5ju5dOoSyAN9Lc8M+3XtlSkAo1MwUTAdBgNVHQ4EFgQUqVuqfkaR1WBc
/z9q33WldOGaRgwwHwYDVR0jBBgwFoAUqVuqfkaR1WBc/z9q33WldOGaRgwwDwYD
VR0TAQH/BAUwAwEB/zAKBggqhkjOPQQDAgNHADBEAiAbI603SQZBRJVVxgAykCi+
GvgtsZgOqddOOgc7a02guQIgYxybv7kR7KkRR7m+u93dS9ctYVxiDUQw/+MbATwJ
40w=
-----END CERTIFICATE-----
`

func FuzzOwnerEIDResolver_ResolveOwnerEnrollmentID(f *testing.F) {
	r := deserializer.NewOwnerEIDResolver()
	x509Ext := deserializer.OwnerEIDExtractorFunc(x509crypto.GetEnrollmentID)
	r.AddExtractor(driver.X509IdentityType, x509Ext)
	r.SetRawFallback(x509Ext)

	certPEM := []byte(fuzzTestX509CertPEM)
	typedX509, err := identity.WrapWithType(driver.X509IdentityType, certPEM)
	require.NoError(f, err)
	unregistered, err := identity.WrapWithType(driver.IdemixIdentityType, []byte("nym"))
	require.NoError(f, err)

	f.Add([]byte(nil))
	f.Add([]byte{})
	f.Add([]byte("not-a-valid-identity"))
	f.Add([]byte("-----BEGIN CERTIFICATE-----\ntruncated\n-----END CERTIFICATE-----"))
	f.Add(certPEM)
	f.Add([]byte(typedX509))
	f.Add([]byte(unregistered))

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = r.ResolveOwnerEnrollmentID(data)
	})
}
