/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/sha512"
	errors2 "errors"
	"reflect"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
	"github.com/hyperledger/fabric-lib-go/bccsp/sw"
	"golang.org/x/crypto/sha3"
)

type CSP struct {
	*sw.CSP
}

func NewCSP(keyStore bccsp.KeyStore) (*CSP, error) {
	base, err := sw.New(keyStore)
	if err != nil {
		return nil, errors.Wrap(err, "failed instantiating base crypto csp")
	}

	// Notice that errors are ignored here because some test will fail if one
	// of the following call fails.

	// Set the Encryptors

	// Set the Decryptors

	err = errors2.Join(
		// Set the Signers
		base.AddWrapper(reflect.TypeFor[*ecdsaPrivateKey](), &ecdsaSigner{}),
		base.AddWrapper(reflect.TypeFor[*mldsaPrivateKey](), &mldsaSigner{}),
		// Set the Verifiers
		base.AddWrapper(reflect.TypeFor[*ecdsaPrivateKey](), &ecdsaPrivateKeyVerifier{}),
		base.AddWrapper(reflect.TypeFor[*ecdsaPublicKey](), &ecdsaPublicKeyKeyVerifier{}),
		base.AddWrapper(reflect.TypeFor[*mldsaPrivateKey](), &mldsaPrivateKeyVerifier{}),
		base.AddWrapper(reflect.TypeFor[*mldsaPublicKey](), &mldsaPublicKeyKeyVerifier{}),

		// Set the Hashers
		base.AddWrapper(reflect.TypeFor[*bccsp.SHAOpts](), &hasher{hash: sha256.New}),
		base.AddWrapper(reflect.TypeFor[*bccsp.SHA256Opts](), &hasher{hash: sha256.New}),
		base.AddWrapper(reflect.TypeFor[*bccsp.SHA384Opts](), &hasher{hash: sha512.New384}),
		base.AddWrapper(reflect.TypeFor[*bccsp.SHA3_256Opts](), &hasher{hash: sha3.New256}),
		base.AddWrapper(reflect.TypeFor[*bccsp.SHA3_384Opts](), &hasher{hash: sha3.New384}),

		// Set the key generators
		base.AddWrapper(reflect.TypeFor[*bccsp.ECDSAKeyGenOpts](), &ecdsaKeyGenerator{curve: elliptic.P256()}),
		base.AddWrapper(reflect.TypeFor[*bccsp.ECDSAP256KeyGenOpts](), &ecdsaKeyGenerator{curve: elliptic.P256()}),
		base.AddWrapper(reflect.TypeFor[*bccsp.ECDSAP384KeyGenOpts](), &ecdsaKeyGenerator{curve: elliptic.P384()}),
		base.AddWrapper(reflect.TypeFor[*bccsp.MLDSA44KeyGenOpts](), &mldsaKeyGenerator{params: mldsa.MLDSA44()}),
		base.AddWrapper(reflect.TypeFor[*bccsp.MLDSA65KeyGenOpts](), &mldsaKeyGenerator{params: mldsa.MLDSA65()}),
		base.AddWrapper(reflect.TypeFor[*bccsp.MLDSA87KeyGenOpts](), &mldsaKeyGenerator{params: mldsa.MLDSA87()}),

		// Set the key importers
		base.AddWrapper(reflect.TypeFor[*bccsp.ECDSAPKIXPublicKeyImportOpts](), &ecdsaPKIXPublicKeyImportOptsKeyImporter{}),
		base.AddWrapper(reflect.TypeFor[*bccsp.ECDSAPrivateKeyImportOpts](), &ecdsaPrivateKeyImportOptsKeyImporter{}),
		base.AddWrapper(reflect.TypeFor[*bccsp.ECDSAGoPublicKeyImportOpts](), &ecdsaGoPublicKeyImportOptsKeyImporter{}),
		base.AddWrapper(reflect.TypeFor[*bccsp.MLDSAPrivateKeyImportOpts](), &mldsaPrivateKeyImportOptsKeyImporter{}),
		base.AddWrapper(reflect.TypeFor[*bccsp.MLDSAGoPublicKeyImportOpts](), &mldsaGoPublicKeyImportOptsKeyImporter{}),
		base.AddWrapper(reflect.TypeFor[*bccsp.X509PublicKeyImportOpts](), &x509PublicKeyImportOptsKeyImporter{csp: base}),
	)
	if err != nil {
		return nil, errors.Wrap(err, "failed instantiating base crypto csp")
	}

	return &CSP{
		CSP: base,
	}, nil
}
