/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	"crypto/ecdsa"
	"crypto/mldsa"
	"crypto/x509"
	"reflect"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
	"github.com/hyperledger/fabric-lib-go/bccsp/sw"
)

type ecdsaPKIXPublicKeyImportOptsKeyImporter struct{}

func (*ecdsaPKIXPublicKeyImportOptsKeyImporter) KeyImport(raw any, opts bccsp.KeyImportOpts) (bccsp.Key, error) {
	der, ok := raw.([]byte)
	if !ok {
		return nil, errors.New("invalid raw material, expected byte array")
	}

	if len(der) == 0 {
		return nil, errors.New("invalid raw, it must not be nil")
	}

	lowLevelKey, err := derToPublicKey(der)
	if err != nil {
		return nil, errors.Wrapf(err, "failed converting DER to ECDSA private key")
	}

	ecdsaPK, ok := lowLevelKey.(*ecdsa.PublicKey)
	if !ok {
		return nil, errors.New("failed casting to ECDSA public key, invalid raw material")
	}

	return &ecdsaPublicKey{ecdsaPK}, nil
}

type ecdsaPrivateKeyImportOptsKeyImporter struct{}

func (*ecdsaPrivateKeyImportOptsKeyImporter) KeyImport(raw any, opts bccsp.KeyImportOpts) (bccsp.Key, error) {
	der, ok := raw.([]byte)
	if !ok {
		return nil, errors.New("invalid raw material, expected byte array")
	}

	if len(der) == 0 {
		return nil, errors.New("invalid raw, it must not be nil")
	}

	lowLevelKey, err := derToPrivateKey(der)
	if err != nil {
		return nil, errors.Wrapf(err, "failed converting DER to ECDSA private key")
	}

	ecdsaSK, ok := lowLevelKey.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("failed casting to ECDSA private key, invalid raw material")
	}

	return &ecdsaPrivateKey{ecdsaSK}, nil
}

type ecdsaGoPublicKeyImportOptsKeyImporter struct{}

func (*ecdsaGoPublicKeyImportOptsKeyImporter) KeyImport(raw any, opts bccsp.KeyImportOpts) (bccsp.Key, error) {
	lowLevelKey, ok := raw.(*ecdsa.PublicKey)
	if !ok || lowLevelKey == nil {
		return nil, errors.New("invalid raw material, expected non-nil *ecdsa.PublicKey")
	}

	return &ecdsaPublicKey{lowLevelKey}, nil
}

type x509PublicKeyImportOptsKeyImporter struct {
	csp *sw.CSP
}

func (ki *x509PublicKeyImportOptsKeyImporter) KeyImport(raw any, opts bccsp.KeyImportOpts) (bccsp.Key, error) {
	x509Cert, ok := raw.(*x509.Certificate)
	if !ok || x509Cert == nil {
		return nil, errors.New("invalid raw material, expected non-nil *x509.Certificate")
	}
	if opts == nil {
		return nil, errors.New("invalid opts, must not be nil")
	}

	pk := x509Cert.PublicKey

	switch pk := pk.(type) {
	case *ecdsa.PublicKey:
		return ki.csp.KeyImporters[reflect.TypeFor[*bccsp.ECDSAGoPublicKeyImportOpts]()].KeyImport(
			pk,
			&bccsp.ECDSAGoPublicKeyImportOpts{Temporary: opts.Ephemeral()})
	case *mldsa.PublicKey:
		return ki.csp.KeyImporters[reflect.TypeFor[*bccsp.MLDSAGoPublicKeyImportOpts]()].KeyImport(
			pk,
			&bccsp.MLDSAGoPublicKeyImportOpts{Temporary: opts.Ephemeral()})
	default:
		return nil, errors.New("certificate's public key type not recognized, supported keys: [ECDSA, ML-DSA]")
	}
}
