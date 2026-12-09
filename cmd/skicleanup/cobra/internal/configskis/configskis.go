/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package configskis derives the SKIs of a stored identity configuration without
// opening a keystore or a key manager.
package configskis

import (
	"crypto/ecdsa"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"slices"

	idemixconfig "github.com/LFDT-Panurus/panurus/internal/token/services/identity/idemix/crypto/protos-go/config"
	idemixcrypto "github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	x509crypto "github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
)

// SKIsFromConfiguration returns the sorted, de-duplicated, hex-encoded SKIs of the
// configuration whose Raw column is raw. An empty raw yields no SKIs and no error.
//
// The kind is detected by trial parsing, because the type column holds the role.
//   - x509: the SKI is hex(sha256(ECDH bytes)) of the ECDSA public key, or hex(sha256(raw public key))
//     of the ML-DSA public key, of the signing certificate.
//   - idemix: the SKI is the user-key Signer.Ski. It is an error when it is absent.
//
// An error means the row could not be interpreted; the caller decides how to report it.
func SKIsFromConfiguration(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	ski, x509Err := x509SKI(raw)
	if x509Err == nil {
		return []string{ski}, nil
	}

	skis, idemixErr := idemixSKIs(raw)
	if idemixErr == nil {
		slices.Sort(skis)

		return slices.Compact(skis), nil
	}
	if errors.Is(idemixErr, errNoIdemixSKI) {
		return nil, idemixErr
	}

	return nil, errors.Errorf("unrecognised configuration (x509: %v; idemix: %v)", x509Err, idemixErr)
}

var errNoIdemixSKI = errors.New("idemix config has no SKI")

func x509SKI(raw []byte) (string, error) {
	conf, err := x509crypto.UnmarshalConfig(raw)
	if err != nil {
		return "", err
	}
	if conf.SigningIdentity == nil || len(conf.SigningIdentity.PublicSigner) == 0 {
		return "", errors.New("no signing identity")
	}
	block, _ := pem.Decode(conf.SigningIdentity.PublicSigner)
	if block == nil {
		return "", errors.New("signing identity is not PEM encoded")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", errors.Wrap(err, "parse certificate")
	}
	var pubBytes []byte
	switch pub := cert.PublicKey.(type) {
	case *ecdsa.PublicKey:
		ecdhKey, err := pub.ECDH()
		if err != nil {
			return "", errors.Wrap(err, "convert public key")
		}
		pubBytes = ecdhKey.Bytes()
	case *mldsa.PublicKey:
		pubBytes = pub.Bytes()
	default:
		return "", errors.Errorf("unsupported public key type [%T]", cert.PublicKey)
	}
	h := sha256.Sum256(pubBytes)

	return hex.EncodeToString(h[:]), nil
}

func idemixSKIs(raw []byte) ([]string, error) {
	conf := &idemixconfig.IdemixConfig{}
	if err := proto.Unmarshal(raw, conf); err != nil {
		return nil, errors.Wrap(err, "unmarshal idemix config")
	}
	if len(conf.Ipk) == 0 || conf.Version != idemixcrypto.ProtobufProtocolVersionV1 {
		return nil, errors.New("not an idemix config")
	}
	if conf.Signer == nil || len(conf.Signer.Ski) == 0 {
		return nil, errNoIdemixSKI
	}

	return []string{hex.EncodeToString(conf.Signer.Ski)}, nil
}
