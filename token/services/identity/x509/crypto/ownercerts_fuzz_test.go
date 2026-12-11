/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"bytes"
	"crypto/mldsa"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// FuzzOwnerCertificatesNoPanic fuzzes the x509 owner CA and CRL validation, the strict owner certificate parser
// and the chain walk. The CA and CRL lists come from the public parameters, the owner certificate from peers.
func FuzzOwnerCertificatesNoPanic(f *testing.F) {
	root := NewTestCertificate(f, NewTestCATemplate("root"), nil)
	intermediate := NewTestCertificate(f, NewTestCATemplate("int"), root)
	leaf := NewTestCertificate(f, NewTestLeafTemplate("alice"), intermediate)
	revokedLeaf := NewTestCertificate(f, NewTestLeafTemplate("bob"), intermediate)
	forged := NewTestCertificate(f, NewTestLeafTemplate("alice"), nil)
	crl := NewTestCRL(f, intermediate, 1, time.Time{}, time.Time{}, revokedLeaf.Cert)
	cas, err := NewOwnerCAs([][]byte{root.PEM}, [][]byte{intermediate.PEM}, [][]byte{crl})
	require.NoError(f, err)

	pqRoot := NewTestMLDSACertificate(f, mldsa.MLDSA65(), NewTestCATemplate("pq-root"), nil)
	pqLeaf := NewTestMLDSACertificate(f, mldsa.MLDSA44(), NewTestLeafTemplate("pq"), pqRoot)

	f.Add(root.PEM, intermediate.PEM, crl, leaf.PEM)
	f.Add(root.PEM, intermediate.PEM, crl, revokedLeaf.PEM)
	f.Add(pqRoot.PEM, intermediate.PEM, []byte{}, pqLeaf.PEM)
	f.Add(root.PEM, pqRoot.PEM, crl[:len(crl)/2], pqLeaf.PEM[:len(pqLeaf.PEM)/2])
	f.Add(root.PEM, intermediate.PEM, crl, forged.PEM)
	f.Add([]byte{}, []byte{}, []byte{}, []byte{})
	f.Add(root.PEM[:len(root.PEM)/2], intermediate.PEM[:10], []byte("garbage"), leaf.PEM[:len(leaf.PEM)-5])
	f.Add(append(bytes.Clone(root.PEM), intermediate.PEM...), []byte("garbage"), append(bytes.Clone(crl), 'x'), append(bytes.Clone(leaf.PEM), 'x'))
	f.Add(leaf.PEM, root.PEM, root.PEM, root.PEM)

	f.Fuzz(func(t *testing.T, rootRaw, intermediateRaw, crlRaw, leafRaw []byte) {
		require.NotPanics(t, func() {
			_, _ = NewOwnerCAs([][]byte{rootRaw}, [][]byte{intermediateRaw}, [][]byte{crlRaw})
			_, _ = NewOwnerCAs([][]byte{root.PEM}, [][]byte{intermediateRaw}, [][]byte{crlRaw})
			if fuzzed, err := NewOwnerCAs([][]byte{root.PEM}, [][]byte{intermediate.PEM}, [][]byte{crlRaw}); err == nil && fuzzed != nil {
				_ = fuzzed.VerifyOwner(leaf.Cert)
				_ = fuzzed.VerifyOwner(revokedLeaf.Cert)
			}
			if fuzzed, err := NewOwnerCAs([][]byte{rootRaw}, nil, nil); err == nil && fuzzed != nil {
				_ = fuzzed.VerifyOwner(leaf.Cert)
			}
			cert, err := ParseOwnerCertificate(leafRaw)
			if err != nil {
				return
			}
			_ = cas.VerifyOwner(cert)
			_ = EnrollmentIDFromCert(cert)
			_, _ = RevocationHandleFromCert(cert)
		})
	})
}

// FuzzDeserializeVerifierNoPanic fuzzes the verifier deserializer, which takes peer-supplied identities,
// and the verification of arbitrary signatures with the verifiers it returns.
func FuzzDeserializeVerifierNoPanic(f *testing.F) {
	ec := NewTestCertificate(f, NewTestLeafTemplate("ec"), nil)
	pq := NewTestMLDSACertificate(f, mldsa.MLDSA65(), NewTestLeafTemplate("pq"), nil)

	f.Add(ec.PEM, []byte("sig"))
	f.Add(pq.PEM, []byte("sig"))
	f.Add(pq.PEM[:len(pq.PEM)/2], []byte{})
	f.Add([]byte{}, []byte{})
	f.Add([]byte("-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n"), []byte{0})

	f.Fuzz(func(t *testing.T, id, sig []byte) {
		require.NotPanics(t, func() {
			v, err := DeserializeVerifier(id)
			if err != nil {
				return
			}
			_ = v.Verify([]byte("message"), sig)
		})
	})
}
