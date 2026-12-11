/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// intermediateChain returns n intermediates, each issued by the previous one, the first by root.
func intermediateChain(t *testing.T, root *TestCertificate, n int) []*TestCertificate {
	t.Helper()
	chain := make([]*TestCertificate, 0, n)
	parent := root
	for i := range n {
		c := NewTestCertificate(t, NewTestCATemplate(fmt.Sprintf("int-%d", i)), parent)
		chain = append(chain, c)
		parent = c
	}

	return chain
}

func pems(certs ...*TestCertificate) [][]byte {
	res := make([][]byte, 0, len(certs))
	for _, c := range certs {
		res = append(res, c.PEM)
	}

	return res
}

func TestNewOwnerCAs_Accepted(t *testing.T) {
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	root2 := NewTestCertificate(t, NewTestCATemplate("root2"), nil)
	chain := intermediateChain(t, root, maxChainIntermediates+1)

	noKeyUsage := NewTestCATemplate("no-key-usage")
	noKeyUsage.KeyUsage = 0
	pathLenOne := NewTestCATemplate("pathlen-one")
	pathLenOne.MaxPathLen = 1
	plRoot := NewTestCertificate(t, pathLenOne, nil)
	plInt := NewTestCertificate(t, NewTestCATemplate("pl-int"), plRoot)

	tests := []struct {
		name          string
		roots         [][]byte
		intermediates [][]byte
	}{
		{name: "empty"},
		{name: "roots only", roots: pems(root, root2)},
		{name: "root and intermediate", roots: pems(root), intermediates: pems(chain[0])},
		{name: "intermediates out of order", roots: pems(root2, root), intermediates: pems(chain[2], chain[0], chain[1])},
		{name: "max chain length", roots: pems(root), intermediates: pems(chain...)},
		{name: "ca without key usage", roots: pems(NewTestCertificate(t, noKeyUsage, nil))},
		{name: "path length honoured", roots: pems(plRoot), intermediates: pems(plInt)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewOwnerCAs(tc.roots, tc.intermediates, nil)
			require.NoError(t, err)
		})
	}
}

func TestNewOwnerCAs_Rejected(t *testing.T) {
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	foreign := NewTestCertificate(t, NewTestCATemplate("foreign"), nil)
	intermediate := NewTestCertificate(t, NewTestCATemplate("int"), root)
	foreignInt := NewTestCertificate(t, NewTestCATemplate("foreign-int"), foreign)
	tooLong := intermediateChain(t, root, maxChainIntermediates+2)

	leafTemplate := NewTestCATemplate("leaf")
	leafTemplate.IsCA = false
	leafTemplate.KeyUsage = x509.KeyUsageDigitalSignature
	leaf := NewTestCertificate(t, leafTemplate, root)

	noBasic := NewTestCATemplate("no-basic")
	noBasic.BasicConstraintsValid = false
	noBasic.IsCA = false

	noCertSign := NewTestCATemplate("no-certsign")
	noCertSign.KeyUsage = x509.KeyUsageDigitalSignature

	named := NewTestCATemplate("named")
	named.PermittedDNSDomains = []string{"example.com"}

	pathLenZero := NewTestCATemplate("pathlen-zero")
	pathLenZero.MaxPathLenZero = true
	plRoot := NewTestCertificate(t, pathLenZero, nil)
	plInt := NewTestCertificate(t, NewTestCATemplate("pl-int"), plRoot)

	pathLenOne := NewTestCATemplate("pathlen-one")
	pathLenOne.MaxPathLen = 1
	pl1Root := NewTestCertificate(t, pathLenOne, nil)
	pl1Chain := intermediateChain(t, pl1Root, 2)

	selfSignedInt := NewTestCertificate(t, NewTestCATemplate("self"), nil)

	block, _ := pem.Decode(root.PEM)
	withHeaders := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Headers: map[string]string{"k": "v"}, Bytes: block.Bytes})
	wrongType := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: block.Bytes})
	badDER := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte{1, 2, 3}})

	many := make([][]byte, maxOwnerCACerts+1)
	for i := range many {
		many[i] = root.PEM
	}

	tests := []struct {
		name          string
		roots         [][]byte
		intermediates [][]byte
		err           string
	}{
		{name: "intermediates without roots", intermediates: pems(intermediate), err: "intermediates set without roots"},
		{name: "non PEM", roots: [][]byte{[]byte("not a pem")}, err: "expected exactly one PEM block"},
		{name: "empty entry", roots: [][]byte{{}}, err: "expected exactly one PEM block"},
		{name: "wrong block type", roots: [][]byte{wrongType}, err: "unexpected PEM block type"},
		{name: "PEM headers", roots: [][]byte{withHeaders}, err: "unexpected PEM headers"},
		{name: "invalid DER", roots: [][]byte{badDER}, err: "failed to parse certificate"},
		{name: "multiple blocks", roots: [][]byte{append(bytes.Clone(root.PEM), foreign.PEM...)}, err: "expected exactly one PEM block"},
		{name: "leading bytes", roots: [][]byte{append([]byte("junk\n"), root.PEM...)}, err: "expected exactly one PEM block"},
		{name: "trailing bytes", roots: [][]byte{append(bytes.Clone(root.PEM), 'x')}, err: "trailing bytes"},
		{name: "too large", roots: [][]byte{make([]byte, maxOwnerCACertSize+1)}, err: "certificate too large"},
		{name: "too many roots", roots: many, err: "too many x509 owner root certificates"},
		{name: "too many intermediates", roots: pems(root), intermediates: many, err: "too many x509 owner intermediate certificates"},
		{name: "leaf as root", roots: pems(leaf), err: "is not a CA"},
		{name: "leaf as intermediate", roots: pems(root), intermediates: pems(leaf), err: "is not a CA"},
		{name: "no basic constraints", roots: pems(NewTestCertificate(t, noBasic, nil)), err: "is not a CA"},
		{name: "no CertSign", roots: pems(NewTestCertificate(t, noCertSign, nil)), err: "lacks the CertSign key usage"},
		{name: "name constraints", roots: pems(NewTestCertificate(t, named, nil)), err: "has name constraints"},
		{name: "intermediate not chaining", roots: pems(root), intermediates: pems(foreignInt), err: "intermediate [0] does not chain to a root"},
		{name: "self-signed intermediate", roots: pems(root), intermediates: pems(selfSignedInt), err: "does not chain to a root"},
		{name: "duplicate root", roots: pems(root, root), err: "duplicate x509 owner CA certificate"},
		{name: "root as intermediate", roots: pems(root), intermediates: pems(root), err: "duplicate x509 owner CA certificate"},
		{name: "duplicate intermediate", roots: pems(root), intermediates: pems(intermediate, intermediate), err: "duplicate x509 owner CA certificate"},
		{name: "path length zero", roots: pems(plRoot), intermediates: pems(plInt), err: "does not chain to a root"},
		{name: "path length one exceeded", roots: pems(pl1Root), intermediates: pems(pl1Chain...), err: "intermediate [1] does not chain to a root"},
		{name: "chain too long", roots: pems(root), intermediates: pems(tooLong...), err: fmt.Sprintf("intermediate [%d] does not chain to a root", maxChainIntermediates+1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewOwnerCAs(tc.roots, tc.intermediates, nil)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.err)
		})
	}
}

func TestChainsToRoot_DeadEnd(t *testing.T) {
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	foreign := NewTestCertificate(t, NewTestCATemplate("foreign"), nil)
	good := NewTestCertificate(t, NewTestCATemplate("int"), root)

	// deadEnd has the subject and key of good but is issued by a foreign CA.
	tmpl := NewTestCATemplate("int")
	tmpl.SerialNumber = big.NewInt(1)
	der, err := x509.CreateCertificate(rand.Reader, tmpl, foreign.Cert, &good.Key.PublicKey, foreign.Key)
	require.NoError(t, err)
	deadEnd, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	leafTemplate := NewTestCATemplate("leaf")
	leafTemplate.IsCA = false
	leafTemplate.KeyUsage = x509.KeyUsageDigitalSignature
	leaf := NewTestCertificate(t, leafTemplate, good)

	require.True(t, chainsToRoot(leaf.Cert, []*x509.Certificate{deadEnd, good.Cert}, []*x509.Certificate{root.Cert}, nil))
	require.False(t, chainsToRoot(leaf.Cert, []*x509.Certificate{deadEnd}, []*x509.Certificate{root.Cert}, nil))
}

// signedCert creates a certificate from template for pub, signed by parent with parentKey.
func signedCert(t *testing.T, template *x509.Certificate, pub any, parent *x509.Certificate, parentKey any) *x509.Certificate {
	t.Helper()
	tmpl := *template
	tmpl.SerialNumber = big.NewInt(int64(len(template.Subject.CommonName)) + 1)
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, parent, pub, parentKey)
	require.NoError(t, err)
	c, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return c
}

func TestParseOwnerCertificate(t *testing.T) {
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	leaf := NewTestCertificate(t, NewTestLeafTemplate("alice"), root)
	c, err := ParseOwnerCertificate(leaf.PEM)
	require.NoError(t, err)
	require.Equal(t, leaf.Cert.Raw, c.Raw)

	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	edLeaf := signedCert(t, NewTestLeafTemplate("ed"), edPub, root.Cert, root.Key)
	edPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: edLeaf.Raw})
	block, _ := pem.Decode(leaf.PEM)

	tests := []struct {
		name string
		raw  []byte
		err  string
	}{
		{name: "empty", raw: nil, err: "expected exactly one PEM block"},
		{name: "multiple blocks", raw: append(bytes.Clone(leaf.PEM), root.PEM...), err: "expected exactly one PEM block"},
		{name: "leading bytes", raw: append([]byte("junk\n"), leaf.PEM...), err: "expected exactly one PEM block"},
		{name: "malformed block before", raw: append([]byte("-----BEGIN CERTIFICATE-----\n!!!!\n-----END CERTIFICATE-----\n"), leaf.PEM...), err: "expected exactly one PEM block"},
		{name: "trailing bytes", raw: append(bytes.Clone(leaf.PEM), '\n'), err: "trailing bytes"},
		{name: "public key block", raw: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: block.Bytes}), err: "unexpected PEM block type"},
		{name: "PEM headers", raw: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Headers: map[string]string{"k": "v"}, Bytes: block.Bytes}), err: "unexpected PEM headers"},
		{name: "non ECDSA key", raw: edPEM, err: "unsupported x509 owner public key type"},
		{name: "too large", raw: make([]byte, maxOwnerCACertSize+1), err: "certificate too large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseOwnerCertificate(tc.raw)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.err)
		})
	}
}

func TestNewOwnerCAs(t *testing.T) {
	cas, err := NewOwnerCAs(nil, nil, nil)
	require.NoError(t, err)
	require.Nil(t, cas)

	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	_, err = NewOwnerCAs(nil, pems(root), nil)
	require.ErrorContains(t, err, "intermediates set without roots")
	crl := NewTestCRL(t, root, 1, time.Time{}, time.Time{})
	_, err = NewOwnerCAs(nil, nil, [][]byte{crl})
	require.ErrorContains(t, err, "CRLs set without roots")
	_, err = NewOwnerCAs([][]byte{[]byte("garbage")}, nil, nil)
	require.ErrorContains(t, err, "expected exactly one PEM block")
}

func TestOwnerCAs_VerifyOwner(t *testing.T) {
	expired := func(tmpl *x509.Certificate) *x509.Certificate {
		tmpl.NotBefore = time.Now().Add(-2 * time.Hour)
		tmpl.NotAfter = time.Now().Add(-time.Hour)

		return tmpl
	}
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	intermediate := NewTestCertificate(t, NewTestCATemplate("int"), root)
	expiredRoot := NewTestCertificate(t, expired(NewTestCATemplate("expired-root")), nil)
	expiredInt := NewTestCertificate(t, expired(NewTestCATemplate("expired-int")), root)
	foreignRoot := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	pathLenZero := NewTestCATemplate("pathlen-zero")
	pathLenZero.MaxPathLenZero = true
	plRoot := NewTestCertificate(t, pathLenZero, nil)
	chain := intermediateChain(t, root, maxChainIntermediates+1)

	cas, err := NewOwnerCAs(pems(root, expiredRoot, plRoot), pems(append([]*TestCertificate{intermediate, expiredInt}, chain...)...), nil)
	require.NoError(t, err)

	accepted := map[string]*TestCertificate{
		"root to leaf":                       NewTestCertificate(t, NewTestLeafTemplate("alice"), root),
		"root to intermediate to leaf":       NewTestCertificate(t, NewTestLeafTemplate("alice"), intermediate),
		"expired leaf":                       NewTestCertificate(t, expired(NewTestLeafTemplate("alice")), root),
		"expired intermediate":               NewTestCertificate(t, NewTestLeafTemplate("alice"), expiredInt),
		"expired root":                       NewTestCertificate(t, NewTestLeafTemplate("alice"), expiredRoot),
		"path length zero, no intermediates": NewTestCertificate(t, NewTestLeafTemplate("alice"), plRoot),
		"max chain length":                   NewTestCertificate(t, NewTestLeafTemplate("alice"), chain[maxChainIntermediates-1]),
	}
	for name, leaf := range accepted {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, cas.VerifyOwner(leaf.Cert))
		})
	}

	// plInt is not among the intermediates of cas: build a dedicated set to test MaxPathLen on leaves.
	plInt := NewTestCertificate(t, NewTestCATemplate("pl-int"), plRoot)
	plCAs := &OwnerCAs{roots: []*x509.Certificate{plRoot.Cert}, intermediates: []*x509.Certificate{plInt.Cert}}
	require.ErrorContains(t, plCAs.VerifyOwner(NewTestCertificate(t, NewTestLeafTemplate("alice"), plInt).Cert), "does not chain")

	rejected := map[string]struct {
		cert *x509.Certificate
		err  string
	}{
		"self-signed victim":                 {NewTestCertificate(t, NewTestLeafTemplate("victim"), nil).Cert, "does not chain"},
		"foreign CA with the same issuer DN": {NewTestCertificate(t, NewTestLeafTemplate("victim"), foreignRoot).Cert, "does not chain"},
		"root as leaf":                       {root.Cert, "is a CA"},
		"intermediate as leaf":               {intermediate.Cert, "is a CA"},
		"chain too long":                     {NewTestCertificate(t, NewTestLeafTemplate("alice"), chain[maxChainIntermediates]).Cert, "does not chain"},
	}
	for name, tc := range rejected {
		t.Run(name, func(t *testing.T) {
			require.ErrorContains(t, cas.VerifyOwner(tc.cert), tc.err)
		})
	}
}

// TestOwnerCAs_SelfIssuedPathLen checks that self-issued CA certificates (key rollover) do not count towards MaxPathLen.
func TestOwnerCAs_SelfIssuedPathLen(t *testing.T) {
	pathLenZero := NewTestCATemplate("pathlen-zero")
	pathLenZero.MaxPathLenZero = true
	root := NewTestCertificate(t, pathLenZero, nil)
	// rollover has the subject of root and a new key: it is self-issued.
	rollover := NewTestCertificate(t, NewTestCATemplate("pathlen-zero"), root)
	other := NewTestCertificate(t, NewTestCATemplate("other"), rollover)

	cas, err := NewOwnerCAs(pems(root), pems(rollover), nil)
	require.NoError(t, err)
	require.NoError(t, cas.VerifyOwner(NewTestCertificate(t, NewTestLeafTemplate("alice"), rollover).Cert))

	// other is not self-issued: it counts and exceeds the path length of root.
	_, err = NewOwnerCAs(pems(root), pems(rollover, other), nil)
	require.Error(t, err)
	cas = &OwnerCAs{roots: []*x509.Certificate{root.Cert}, intermediates: []*x509.Certificate{rollover.Cert, other.Cert}}
	require.ErrorContains(t, cas.VerifyOwner(NewTestCertificate(t, NewTestLeafTemplate("alice"), other).Cert), "does not chain")
}

// TestOwnerCAs_VerifyOwner_Loop checks that a cross-signed loop of intermediates terminates.
func TestOwnerCAs_VerifyOwner_Loop(t *testing.T) {
	keyA := NewTestCertificate(t, NewTestCATemplate("a"), nil)
	keyB := NewTestCertificate(t, NewTestCATemplate("b"), nil)
	// a is issued by b and b by a: a loop with no root.
	a := signedCert(t, NewTestCATemplate("a"), &keyA.Key.PublicKey, keyB.Cert, keyB.Key)
	b := signedCert(t, NewTestCATemplate("b"), &keyB.Key.PublicKey, keyA.Cert, keyA.Key)
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	leaf := NewTestCertificate(t, NewTestLeafTemplate("alice"), keyA)

	cas := &OwnerCAs{roots: []*x509.Certificate{root.Cert}, intermediates: []*x509.Certificate{a, b}}
	require.ErrorContains(t, cas.VerifyOwner(leaf.Cert), "does not chain")
}

// withUnknownCriticalExtension adds a critical extension that crypto/x509 does not handle.
func withUnknownCriticalExtension(tmpl *x509.Certificate) *x509.Certificate {
	tmpl.ExtraExtensions = append(tmpl.ExtraExtensions, pkix.Extension{
		Id:       asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1},
		Critical: true,
		Value:    []byte{0x05, 0x00},
	})

	return tmpl
}

func TestOwnerCAs_UnhandledCriticalExtensions(t *testing.T) {
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	critRoot := NewTestCertificate(t, withUnknownCriticalExtension(NewTestCATemplate("crit-root")), nil)
	critInt := NewTestCertificate(t, withUnknownCriticalExtension(NewTestCATemplate("crit-int")), root)
	require.NotEmpty(t, critRoot.Cert.UnhandledCriticalExtensions)

	_, err := NewOwnerCAs(pems(critRoot), nil, nil)
	require.ErrorContains(t, err, "x509 owner root [0] has unhandled critical extensions")
	_, err = NewOwnerCAs(pems(root), pems(critInt), nil)
	require.ErrorContains(t, err, "x509 owner intermediate [0] has unhandled critical extensions")

	cas, err := NewOwnerCAs(pems(root), nil, nil)
	require.NoError(t, err)
	critLeaf := NewTestCertificate(t, withUnknownCriticalExtension(NewTestLeafTemplate("alice")), root)
	require.ErrorContains(t, cas.VerifyOwner(critLeaf.Cert), "has unhandled critical extensions")

	// The chain walk rejects such CAs even when they bypass NewOwnerCAs.
	raw := &OwnerCAs{roots: []*x509.Certificate{critRoot.Cert, root.Cert}, intermediates: []*x509.Certificate{critInt.Cert}}
	require.ErrorContains(t, raw.VerifyOwner(NewTestCertificate(t, NewTestLeafTemplate("alice"), critRoot).Cert), "does not chain")
	require.ErrorContains(t, raw.VerifyOwner(NewTestCertificate(t, NewTestLeafTemplate("alice"), critInt).Cert), "does not chain")
	require.NoError(t, raw.VerifyOwner(NewTestCertificate(t, NewTestLeafTemplate("alice"), root).Cert))
}

func TestNewOwnerCAs_CRLs_Accepted(t *testing.T) {
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	intermediate := NewTestCertificate(t, NewTestCATemplate("int"), root)
	leaf := NewTestCertificate(t, NewTestLeafTemplate("alice"), root)
	intLeaf := NewTestCertificate(t, NewTestLeafTemplate("bob"), intermediate)

	noKeyUsage := NewTestCATemplate("no-ku")
	noKeyUsage.KeyUsage = 0
	// CreateRevocationList requires KeyUsageCRLSign on the issuer template passed to it,
	// so sign with a helper copy that has KeyUsageCRLSign set while keeping the actual CA cert with KeyUsage=0.
	noKURoot := NewTestCertificate(t, noKeyUsage, nil)
	noKUIssuer := *noKURoot.Cert
	noKUIssuer.KeyUsage = x509.KeyUsageCRLSign
	noKUCRL := NewTestCRL(t, &TestCertificate{Cert: &noKUIssuer, Key: noKURoot.Key, Signer: noKURoot.Signer}, 1, time.Time{}, time.Time{})

	pqRoot := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestCATemplate("pq-root"), nil)
	pqLeaf := NewTestMLDSACertificate(t, mldsa.MLDSA44(), NewTestLeafTemplate("pq-alice"), pqRoot)
	pqCRL := NewTestCRL(t, pqRoot, 1, time.Time{}, time.Time{}, pqLeaf.Cert)

	now := time.Now()
	expiredCRL := NewTestCRL(t, root, 1, now.Add(-48*time.Hour), now.Add(-24*time.Hour), leaf.Cert)
	futureCRL := NewTestCRL(t, root, 2, now.Add(24*time.Hour), now.Add(48*time.Hour), leaf.Cert)
	emptyCRL := NewTestCRL(t, root, 3, time.Time{}, time.Time{})
	intCRL := NewTestCRL(t, intermediate, 1, time.Time{}, time.Time{}, intLeaf.Cert)

	tests := []struct {
		name          string
		roots         [][]byte
		intermediates [][]byte
		crls          [][]byte
	}{
		{name: "empty CRL", roots: pems(root), crls: [][]byte{emptyCRL}},
		{name: "root and intermediate CRLs", roots: pems(root), intermediates: pems(intermediate), crls: [][]byte{emptyCRL, intCRL}},
		{name: "multiple CRLs from same CA", roots: pems(root), crls: [][]byte{expiredCRL, futureCRL}},
		{name: "expired CRL accepted", roots: pems(root), crls: [][]byte{expiredCRL}},
		{name: "future CRL accepted", roots: pems(root), crls: [][]byte{futureCRL}},
		{name: "CA without key usage", roots: pems(noKURoot), crls: [][]byte{noKUCRL}},
		{name: "ML-DSA CRL", roots: pems(pqRoot), crls: [][]byte{pqCRL}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewOwnerCAs(tc.roots, tc.intermediates, tc.crls)
			require.NoError(t, err)
		})
	}
}

func TestNewOwnerCAs_CRLs_Rejected(t *testing.T) {
	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	foreign := NewTestCertificate(t, NewTestCATemplate("foreign"), nil)
	leaf := NewTestCertificate(t, NewTestLeafTemplate("alice"), root)
	crl := NewTestCRL(t, root, 1, time.Time{}, time.Time{}, leaf.Cert)
	foreignCRL := NewTestCRL(t, foreign, 1, time.Time{}, time.Time{}, leaf.Cert)

	noCRLSign := NewTestCATemplate("no-crlsign")
	noCRLSign.KeyUsage = x509.KeyUsageCertSign
	noCRLSignRoot := NewTestCertificate(t, noCRLSign, nil)
	noCRLSignIssuer := *noCRLSignRoot.Cert
	noCRLSignIssuer.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	noCRLSignCRL := NewTestCRL(t, &TestCertificate{Cert: &noCRLSignIssuer, Key: noCRLSignRoot.Key, Signer: noCRLSignRoot.Signer}, 1, time.Time{}, time.Time{})

	// CRL with an unhandled critical extension
	critExtDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:     big.NewInt(10),
		ThisUpdate: time.Now().Add(-time.Hour),
		NextUpdate: time.Now().Add(time.Hour),
		ExtraExtensions: []pkix.Extension{{
			Id:       asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 2},
			Critical: true,
			Value:    []byte{0x05, 0x00},
		}},
	}, root.Cert, root.Signer)
	require.NoError(t, err)
	critExtCRL := pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: critExtDER})

	// CRL entry with an unhandled critical extension
	critEntryDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:     big.NewInt(11),
		ThisUpdate: time.Now().Add(-time.Hour),
		NextUpdate: time.Now().Add(time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{{
			SerialNumber:   leaf.Cert.SerialNumber,
			RevocationTime: time.Now(),
			ExtraExtensions: []pkix.Extension{{
				Id:       asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 3},
				Critical: true,
				Value:    []byte{0x05, 0x00},
			}},
		}},
	}, root.Cert, root.Signer)
	require.NoError(t, err)
	critEntryCRL := pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: critEntryDER})

	block, _ := pem.Decode(crl)
	withHeaders := pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Headers: map[string]string{"k": "v"}, Bytes: block.Bytes})
	wrongType := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: block.Bytes})
	badDER := pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: []byte{1, 2, 3}})

	many := make([][]byte, maxOwnerCRLs+1)
	for i := range many {
		many[i] = crl
	}

	tests := []struct {
		name  string
		roots [][]byte
		crls  [][]byte
		err   string
	}{
		{name: "CRLs without roots", crls: [][]byte{crl}, err: "CRLs set without roots"},
		{name: "non PEM", roots: pems(root), crls: [][]byte{[]byte("not a pem")}, err: "expected exactly one PEM block"},
		{name: "empty entry", roots: pems(root), crls: [][]byte{{}}, err: "expected exactly one PEM block"},
		{name: "wrong block type", roots: pems(root), crls: [][]byte{wrongType}, err: "unexpected PEM block type"},
		{name: "PEM headers", roots: pems(root), crls: [][]byte{withHeaders}, err: "unexpected PEM headers"},
		{name: "invalid DER", roots: pems(root), crls: [][]byte{badDER}, err: "failed to parse CRL"},
		{name: "multiple blocks", roots: pems(root), crls: [][]byte{append(bytes.Clone(crl), crl...)}, err: "expected exactly one PEM block"},
		{name: "leading bytes", roots: pems(root), crls: [][]byte{append([]byte("junk\n"), crl...)}, err: "expected exactly one PEM block"},
		{name: "trailing bytes", roots: pems(root), crls: [][]byte{append(bytes.Clone(crl), 'x')}, err: "trailing bytes"},
		{name: "too large", roots: pems(root), crls: [][]byte{make([]byte, maxOwnerCRLSize+1)}, err: "CRL too large"},
		{name: "too many CRLs", roots: pems(root), crls: many, err: "too many x509 owner CRLs"},
		{name: "duplicate CRL", roots: pems(root), crls: [][]byte{crl, crl}, err: "duplicate x509 owner CRL"},
		{name: "foreign CRL", roots: pems(root), crls: [][]byte{foreignCRL}, err: "is not signed by any owner CA"},
		{name: "CA lacks CRLSign", roots: pems(noCRLSignRoot), crls: [][]byte{noCRLSignCRL}, err: "is not signed by any owner CA"},
		{name: "critical CRL extension", roots: pems(root), crls: [][]byte{critExtCRL}, err: "has unhandled critical extension"},
		{name: "critical CRL entry extension", roots: pems(root), crls: [][]byte{critEntryCRL}, err: "has unhandled critical extension"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewOwnerCAs(tc.roots, nil, tc.crls)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.err)
		})
	}
}

func TestOwnerCAs_VerifyOwner_CRLs(t *testing.T) {
	now := time.Now()
	expired := func(tmpl *x509.Certificate) *x509.Certificate {
		tmpl.NotBefore = now.Add(-4 * time.Hour)
		tmpl.NotAfter = now.Add(-2 * time.Hour)

		return tmpl
	}

	root := NewTestCertificate(t, NewTestCATemplate("root"), nil)
	intGood := NewTestCertificate(t, NewTestCATemplate("int-good"), root)
	intRevoked := NewTestCertificate(t, NewTestCATemplate("int-revoked"), root)

	leafOK := NewTestCertificate(t, NewTestLeafTemplate("alice"), root)
	leafRevoked := NewTestCertificate(t, NewTestLeafTemplate("bob"), root)
	leafExpiredOK := NewTestCertificate(t, expired(NewTestLeafTemplate("expired-ok")), root)
	leafExpiredRevoked := NewTestCertificate(t, expired(NewTestLeafTemplate("expired-revoked")), root)

	intLeafOK := NewTestCertificate(t, NewTestLeafTemplate("carol"), intGood)
	intLeafRevoked := NewTestCertificate(t, NewTestLeafTemplate("dave"), intGood)
	underRevokedInt := NewTestCertificate(t, NewTestLeafTemplate("eve"), intRevoked)

	// Cross-issuer serial collision: intGood issues a leaf with the exact same serial as leafRevoked (revoked by root).
	// It must NOT be treated as revoked because root's CRL applies only to certificates issued by root.
	sameSerialTmpl := NewTestLeafTemplate("same-serial")
	sameSerialTmpl.SerialNumber = new(big.Int).Set(leafRevoked.Cert.SerialNumber)
	sameSerialKey := NewTestCertificate(t, NewTestLeafTemplate("tmp"), nil)
	sameSerialDER, err := x509.CreateCertificate(rand.Reader, sameSerialTmpl, intGood.Cert, &sameSerialKey.Key.PublicKey, intGood.Key)
	require.NoError(t, err)
	sameSerialLeaf, err := x509.ParseCertificate(sameSerialDER)
	require.NoError(t, err)

	// Expired CRL from root revoking leafRevoked and intRevoked; future CRL from root revoking leafExpiredRevoked.
	rootExpiredCRL := NewTestCRL(t, root, 1, now.Add(-48*time.Hour), now.Add(-24*time.Hour), leafRevoked.Cert, intRevoked.Cert)
	rootFutureCRL := NewTestCRL(t, root, 2, now.Add(24*time.Hour), now.Add(48*time.Hour), leafExpiredRevoked.Cert)
	intCRL := NewTestCRL(t, intGood, 1, time.Time{}, time.Time{}, intLeafRevoked.Cert)

	cas, err := NewOwnerCAs(pems(root), pems(intGood, intRevoked), [][]byte{rootExpiredCRL, rootFutureCRL, intCRL})
	require.NoError(t, err)

	require.NoError(t, cas.VerifyOwner(leafOK.Cert))
	require.NoError(t, cas.VerifyOwner(leafExpiredOK.Cert))
	require.NoError(t, cas.VerifyOwner(intLeafOK.Cert))
	require.NoError(t, cas.VerifyOwner(sameSerialLeaf))

	require.ErrorContains(t, cas.VerifyOwner(leafRevoked.Cert), "is revoked")
	require.ErrorContains(t, cas.VerifyOwner(leafExpiredRevoked.Cert), "is revoked")
	require.ErrorContains(t, cas.VerifyOwner(intLeafRevoked.Cert), "is revoked")
	require.ErrorContains(t, cas.VerifyOwner(underRevokedInt.Cert), "is revoked")

	// Alternative path: leaf issued by an intermediate that has two certs (same key & subject),
	// one revoked by root and one not revoked -> leaf still chains via the unrevoked intermediate.
	altRevokedDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber:          big.NewInt(500),
		Subject:               intGood.Cert.Subject,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}, root.Cert, &intGood.Key.PublicKey, root.Key)
	require.NoError(t, err)
	altRevokedCert, err := x509.ParseCertificate(altRevokedDER)
	require.NoError(t, err)
	altRevokedPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: altRevokedDER})
	altCRL := NewTestCRL(t, root, 3, time.Time{}, time.Time{}, altRevokedCert)
	altCAs, err := NewOwnerCAs(pems(root), [][]byte{altRevokedPEM, intGood.PEM}, [][]byte{altCRL})
	require.NoError(t, err)
	require.NoError(t, altCAs.VerifyOwner(intLeafOK.Cert))

	// ML-DSA revocation
	pqRoot := NewTestMLDSACertificate(t, mldsa.MLDSA65(), NewTestCATemplate("pq-root"), nil)
	pqOK := NewTestMLDSACertificate(t, mldsa.MLDSA44(), NewTestLeafTemplate("pq-ok"), pqRoot)
	pqRevoked := NewTestMLDSACertificate(t, mldsa.MLDSA44(), NewTestLeafTemplate("pq-revoked"), pqRoot)
	pqCRL := NewTestCRL(t, pqRoot, 1, now.Add(-48*time.Hour), now.Add(-24*time.Hour), pqRevoked.Cert)
	pqCAs, err := NewOwnerCAs(pems(pqRoot), nil, [][]byte{pqCRL})
	require.NoError(t, err)
	require.NoError(t, pqCAs.VerifyOwner(pqOK.Cert))
	require.ErrorContains(t, pqCAs.VerifyOwner(pqRevoked.Cert), "is revoked")
}
