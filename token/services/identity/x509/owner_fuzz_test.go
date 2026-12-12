/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package x509

import (
	"crypto/mldsa"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto/x509test"
	"github.com/stretchr/testify/require"
)

// FuzzAuditInfoDeserializerWithRootsNoPanic fuzzes the identity and audit info, both peer-supplied,
// through the checked AuditInfoDeserializer and AuditInfoMatcher.
// Whatever they accept is bound to a certificate issued by the owner root.
func FuzzAuditInfoDeserializerWithRootsNoPanic(f *testing.F) {
	root := x509test.NewTestCertificate(f, x509test.NewTestCATemplate("root"), nil)
	legit := x509test.NewTestCertificate(f, x509test.NewTestLeafTemplate("victim"), root)
	revoked := x509test.NewTestCertificate(f, x509test.NewTestLeafTemplate("victim"), root)
	forged := x509test.NewTestCertificate(f, x509test.NewTestLeafTemplate("victim"), nil)
	crl := x509test.NewTestCRL(f, root, 1, time.Time{}, time.Time{}, revoked.Cert)
	checker, err := NewOwnerChainChecker([][]byte{root.PEM}, nil, [][]byte{crl}, nil)
	require.NoError(f, err)
	des := &AuditInfoDeserializer{Checker: checker}
	matchers := &AuditMatcherDeserializer{Checker: checker}

	auditInfo := func(c *x509test.TestCertificate) []byte {
		rh, err := crypto.RevocationHandleFromCert(c.Cert)
		require.NoError(f, err)
		raw, err := (&AuditInfo{EID: "victim", RH: rh}).Bytes()
		require.NoError(f, err)

		return raw
	}
	pqLegit := x509test.NewTestMLDSACertificate(f, mldsa.MLDSA65(), x509test.NewTestLeafTemplate("victim"), root)
	f.Add(legit.PEM, auditInfo(legit))
	f.Add(revoked.PEM, auditInfo(revoked))
	f.Add(pqLegit.PEM, auditInfo(pqLegit))
	f.Add(forged.PEM, auditInfo(forged))
	f.Add([]byte{}, []byte{})
	f.Add(legit.PEM[:len(legit.PEM)/2], []byte(`{"EID":"victim"}`))
	f.Add(append(append([]byte{}, legit.PEM...), forged.PEM...), auditInfo(legit))
	f.Add(root.PEM, []byte(`{"EID":"root","RH":null}`))

	f.Fuzz(func(t *testing.T, id, raw []byte) {
		require.NotPanics(t, func() {
			ai, err := des.DeserializeAuditInfo(t.Context(), id, raw)
			if err == nil {
				cert, err := crypto.ParseOwnerCertificate(id)
				require.NoError(t, err)
				require.NoError(t, checker.cas.VerifyOwner(cert))
				require.Equal(t, crypto.EnrollmentIDFromCert(cert), ai.EnrollmentID())
			}
			m, err := matchers.GetAuditInfoMatcher(t.Context(), nil, raw)
			if err == nil {
				_ = m.Match(t.Context(), id)
			}
		})
	})
}
