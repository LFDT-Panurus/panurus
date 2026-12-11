/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/mldsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	// maxOwnerCACerts caps the number of entries in each owner CA list.
	maxOwnerCACerts = 64
	// maxOwnerCACertSize caps the size of each PEM certificate entry.
	maxOwnerCACertSize = 64 * 1024
	// maxOwnerCRLs caps the number of entries in the owner CRL list.
	maxOwnerCRLs = 64
	// maxOwnerCRLSize caps the size of each PEM CRL entry.
	maxOwnerCRLSize = 512 * 1024
	// maxChainIntermediates caps the number of intermediates in a chain.
	maxChainIntermediates = 8
)

// pemBegin starts every PEM block.
var pemBegin = []byte("-----BEGIN ")

// oidNameConstraints is the X.509 name constraints extension (RFC 5280, 4.2.1.10).
var oidNameConstraints = asn1.ObjectIdentifier{2, 5, 29, 30}

// OwnerCAs holds the parsed x509 owner CA certificates and CRLs of the public parameters.
type OwnerCAs struct {
	roots         []*x509.Certificate
	intermediates []*x509.Certificate
	// revoked maps each CA certificate in roots or intermediates to the set of
	// decimal serial numbers revoked by its CRLs.
	revoked map[*x509.Certificate]map[string]struct{}
}

// NewOwnerCAs checks and parses the x509 owner CA certificates and CRLs of the public parameters.
// Each certificate entry must be exactly one PEM CERTIFICATE block with no headers and no bytes around it,
// at most 64 KiB, and a CA (basic constraints, CertSign if key usage is set, no name constraints,
// no unhandled critical extensions).
// Each CRL entry must be exactly one PEM X509 CRL block with no headers and no bytes around it,
// at most 512 KiB, with no unhandled critical extensions, signed by a root or intermediate CA
// (with CRLSign if key usage is set).
// Each list holds at most 64 entries and no certificate or CRL may appear twice.
// Every intermediate must chain to a root by signature, through at most 8 intermediates,
// honouring MaxPathLen. Validity and expiration dates of certificates and CRLs are not checked.
// Intermediates or CRLs without roots are rejected. It returns nil when all lists are empty.
func NewOwnerCAs(roots, intermediates, crls [][]byte) (*OwnerCAs, error) {
	if len(roots) == 0 {
		if len(intermediates) != 0 {
			return nil, errors.New("x509 owner intermediates set without roots")
		}
		if len(crls) != 0 {
			return nil, errors.New("x509 owner CRLs set without roots")
		}

		return nil, nil
	}
	rootCerts, err := parseCACertificates("root", roots)
	if err != nil {
		return nil, err
	}
	intermediateCerts, err := parseCACertificates("intermediate", intermediates)
	if err != nil {
		return nil, err
	}
	allCAs := append(append([]*x509.Certificate{}, rootCerts...), intermediateCerts...)
	seen := make(map[string]struct{}, len(allCAs))
	for _, c := range allCAs {
		if _, ok := seen[string(c.Raw)]; ok {
			return nil, errors.Errorf("duplicate x509 owner CA certificate [%s]", c.Subject)
		}
		seen[string(c.Raw)] = struct{}{}
	}
	for i, c := range intermediateCerts {
		if !chainsToRoot(c, intermediateCerts, rootCerts, nil) {
			return nil, errors.Errorf("x509 owner intermediate [%d] does not chain to a root", i)
		}
	}
	revoked, err := parseCRLs(crls, allCAs)
	if err != nil {
		return nil, err
	}

	return &OwnerCAs{roots: rootCerts, intermediates: intermediateCerts, revoked: revoked}, nil
}

// VerifyOwner checks that cert is not a CA, has no unhandled critical extensions,
// chains to a root by signature, and neither cert nor any intermediate on the chain is revoked.
// Validity and expiration dates of certificates and CRLs are not checked.
func (o *OwnerCAs) VerifyOwner(cert *x509.Certificate) error {
	if cert == nil {
		return errors.New("x509 owner certificate is nil")
	}
	if cert.IsCA {
		return errors.New("x509 owner certificate is a CA")
	}
	if len(cert.UnhandledCriticalExtensions) != 0 {
		return errors.Errorf("x509 owner certificate [%s] has unhandled critical extensions", cert.Subject)
	}
	if !chainsToRoot(cert, o.intermediates, o.roots, o.revoked) {
		if len(o.revoked) != 0 && chainsToRoot(cert, o.intermediates, o.roots, nil) {
			return errors.Errorf("x509 owner certificate [%s] is revoked", cert.Subject)
		}

		return errors.Errorf("x509 owner certificate [%s] does not chain to an owner root", cert.Subject)
	}

	return nil
}

// ParseOwnerCertificate parses an x509 owner certificate strictly:
// exactly one PEM CERTIFICATE block with no headers and no bytes around it, and an ECDSA or ML-DSA public key.
func ParseOwnerCertificate(raw []byte) (*x509.Certificate, error) {
	c, err := parseStrictPEMCertificate(raw)
	if err != nil {
		return nil, err
	}
	if !IsSupportedPublicKey(c.PublicKey) {
		return nil, errors.Errorf("unsupported x509 owner public key type [%T]", c.PublicKey)
	}

	return c, nil
}

// parseCACertificates parses and checks a list of owner CA certificates.
func parseCACertificates(kind string, raws [][]byte) ([]*x509.Certificate, error) {
	if len(raws) > maxOwnerCACerts {
		return nil, errors.Errorf("too many x509 owner %s certificates [%d], max [%d]", kind, len(raws), maxOwnerCACerts)
	}
	certs := make([]*x509.Certificate, 0, len(raws))
	for i, raw := range raws {
		c, err := parseStrictPEMCertificate(raw)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid x509 owner %s [%d]", kind, i)
		}
		if !c.BasicConstraintsValid || !c.IsCA {
			return nil, errors.Errorf("x509 owner %s [%d] is not a CA", kind, i)
		}
		if c.KeyUsage != 0 && c.KeyUsage&x509.KeyUsageCertSign == 0 {
			return nil, errors.Errorf("x509 owner %s [%d] lacks the CertSign key usage", kind, i)
		}
		if len(c.UnhandledCriticalExtensions) != 0 {
			return nil, errors.Errorf("x509 owner %s [%d] has unhandled critical extensions", kind, i)
		}
		for _, ext := range c.Extensions {
			if ext.Id.Equal(oidNameConstraints) {
				return nil, errors.Errorf("x509 owner %s [%d] has name constraints, not supported", kind, i)
			}
		}
		certs = append(certs, c)
	}

	return certs, nil
}

// parseStrictPEMCertificate parses exactly one PEM CERTIFICATE block with no headers and no bytes around it.
func parseStrictPEMCertificate(raw []byte) (*x509.Certificate, error) {
	der, err := decodeStrictPEMBlock(raw, "CERTIFICATE", maxOwnerCACertSize, "certificate")
	if err != nil {
		return nil, err
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse certificate")
	}

	return c, nil
}

// parseCRLs parses and verifies a list of owner CRLs against allCAs.
// Validity dates (ThisUpdate, NextUpdate, RevocationTime) are not checked.
func parseCRLs(raws [][]byte, allCAs []*x509.Certificate) (map[*x509.Certificate]map[string]struct{}, error) {
	if len(raws) == 0 {
		return nil, nil
	}
	if len(raws) > maxOwnerCRLs {
		return nil, errors.Errorf("too many x509 owner CRLs [%d], max [%d]", len(raws), maxOwnerCRLs)
	}
	seen := make(map[string]struct{}, len(raws))
	revoked := make(map[*x509.Certificate]map[string]struct{})
	for i, raw := range raws {
		crl, err := parseStrictPEMCRL(raw)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid x509 owner CRL [%d]", i)
		}
		if _, ok := seen[string(crl.Raw)]; ok {
			return nil, errors.Errorf("duplicate x509 owner CRL [%s]", crl.Issuer)
		}
		seen[string(crl.Raw)] = struct{}{}
		for _, ext := range crl.Extensions {
			if ext.Critical {
				return nil, errors.Errorf("x509 owner CRL [%d] has unhandled critical extension [%s]", i, ext.Id)
			}
		}
		for j, entry := range crl.RevokedCertificateEntries {
			if entry.SerialNumber == nil {
				return nil, errors.Errorf("x509 owner CRL [%d] entry [%d] has nil serial number", i, j)
			}
			for _, ext := range entry.Extensions {
				if ext.Critical {
					return nil, errors.Errorf("x509 owner CRL [%d] entry [%d] has unhandled critical extension [%s]", i, j, ext.Id)
				}
			}
		}
		matched := false
		for _, ca := range allCAs {
			if !bytes.Equal(crl.RawIssuer, ca.RawSubject) {
				continue
			}
			if ca.KeyUsage != 0 && ca.KeyUsage&x509.KeyUsageCRLSign == 0 {
				continue
			}
			if crl.CheckSignatureFrom(ca) != nil {
				continue
			}
			matched = true
			if len(crl.RevokedCertificateEntries) == 0 {
				continue
			}
			set := revoked[ca]
			if set == nil {
				set = make(map[string]struct{}, len(crl.RevokedCertificateEntries))
				revoked[ca] = set
			}
			for _, entry := range crl.RevokedCertificateEntries {
				set[entry.SerialNumber.String()] = struct{}{}
			}
		}
		if !matched {
			return nil, errors.Errorf("x509 owner CRL [%d] is not signed by any owner CA", i)
		}
	}

	return revoked, nil
}

// parseStrictPEMCRL parses exactly one PEM X509 CRL block with no headers and no bytes around it.
func parseStrictPEMCRL(raw []byte) (*x509.RevocationList, error) {
	der, err := decodeStrictPEMBlock(raw, "X509 CRL", maxOwnerCRLSize, "CRL")
	if err != nil {
		return nil, err
	}
	crl, err := x509.ParseRevocationList(der)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse CRL")
	}

	return crl, nil
}

// decodeStrictPEMBlock validates and decodes exactly one PEM block of blockType with no headers
// and no bytes around it, bounded by maxSize.
func decodeStrictPEMBlock(raw []byte, blockType string, maxSize int, noun string) ([]byte, error) {
	if len(raw) > maxSize {
		return nil, errors.Errorf("%s too large [%d], max [%d]", noun, len(raw), maxSize)
	}
	// pem.Decode skips leading bytes and malformed blocks: reject them
	if !bytes.HasPrefix(raw, pemBegin) || bytes.Count(raw, pemBegin) != 1 {
		return nil, errors.New("expected exactly one PEM block and no leading bytes")
	}
	block, rest := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	if block.Type != blockType {
		return nil, errors.Errorf("unexpected PEM block type [%s]", block.Type)
	}
	if len(block.Headers) != 0 {
		return nil, errors.New("unexpected PEM headers")
	}
	if len(rest) != 0 {
		return nil, errors.New("trailing bytes after PEM block")
	}

	return block.Bytes, nil
}

// chainsToRoot reports whether cert chains to one of roots via intermediates.
// Only signatures, CA flags, MaxPathLen, unhandled critical extensions of the parents,
// and revocation against revoked (when non-nil) are checked; validity periods are not.
// As in RFC 5280, self-issued CA certificates do not count towards MaxPathLen.
func chainsToRoot(cert *x509.Certificate, intermediates, roots []*x509.Certificate, revoked map[*x509.Certificate]map[string]struct{}) bool {
	caBelow := 0
	if cert.IsCA {
		caBelow = pathLenCost(cert)
	}

	return walkChain(cert, caBelow, 0, intermediates, roots, revoked, map[chainState]struct{}{})
}

// pathLenCost returns 0 for a self-issued CA certificate and 1 otherwise.
func pathLenCost(ca *x509.Certificate) int {
	if bytes.Equal(ca.RawSubject, ca.RawIssuer) {
		return 0
	}

	return 1
}

// chainState identifies a DFS node: a certificate reached after a given number of intermediates,
// with a given number of CA certificates counted towards MaxPathLen.
type chainState struct {
	cert    *x509.Certificate
	depth   int
	caBelow int
}

// walkChain is a depth-first search towards a root.
// caBelow counts the CA certificates in the path below the next parent.
// visited records the states already explored; the result depends on the state only.
func walkChain(cert *x509.Certificate, caBelow, depth int, intermediates, roots []*x509.Certificate, revoked map[*x509.Certificate]map[string]struct{}, visited map[chainState]struct{}) bool {
	for _, r := range roots {
		if isIssuedBy(cert, r, caBelow, revoked) {
			return true
		}
	}
	if depth >= maxChainIntermediates {
		return false
	}
	for _, ic := range intermediates {
		next := caBelow + pathLenCost(ic)
		s := chainState{cert: ic, depth: depth + 1, caBelow: next}
		if _, ok := visited[s]; ok {
			continue
		}
		if !isIssuedBy(cert, ic, caBelow, revoked) {
			continue
		}
		visited[s] = struct{}{}
		if walkChain(ic, next, depth+1, intermediates, roots, revoked, visited) {
			return true
		}
	}

	return false
}

// isIssuedBy reports whether parent signed cert, has not revoked cert, and allows caBelow CA certificates below it.
// A parent with unhandled critical extensions issues nothing.
func isIssuedBy(cert, parent *x509.Certificate, caBelow int, revoked map[*x509.Certificate]map[string]struct{}) bool {
	if cert == parent || len(parent.UnhandledCriticalExtensions) != 0 || !bytes.Equal(cert.RawIssuer, parent.RawSubject) {
		return false
	}
	if (parent.MaxPathLen > 0 || parent.MaxPathLenZero) && caBelow > parent.MaxPathLen {
		return false
	}
	if isRevoked(cert, parent, revoked) {
		return false
	}

	return cert.CheckSignatureFrom(parent) == nil
}

// isRevoked reports whether cert's serial number is listed as revoked by parent.
func isRevoked(cert, parent *x509.Certificate, revoked map[*x509.Certificate]map[string]struct{}) bool {
	if cert.SerialNumber == nil || len(revoked) == 0 {
		return false
	}
	serials, ok := revoked[parent]
	if !ok {
		return false
	}
	_, found := serials[cert.SerialNumber.String()]

	return found
}

// IsSupportedPublicKey returns true if pub is an ECDSA or an ML-DSA public key.
func IsSupportedPublicKey(pub any) bool {
	switch pub.(type) {
	case *ecdsa.PublicKey, *mldsa.PublicKey:
		return true
	default:
		return false
	}
}
