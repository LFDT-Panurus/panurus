/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
)

// checkMLDSAOpts rejects hash options: ML-DSA signs the full message.
func checkMLDSAOpts(opts bccsp.SignerOpts) error {
	if opts != nil && opts.HashFunc() != 0 {
		return errors.Errorf("ML-DSA signs the full message, hash function [%v] not supported", opts.HashFunc())
	}

	return nil
}

// mldsaSigner signs the full message, not a digest.
type mldsaSigner struct{}

func (s *mldsaSigner) Sign(k bccsp.Key, msg []byte, opts bccsp.SignerOpts) ([]byte, error) {
	key, ok := k.(*mldsaPrivateKey)
	if !ok {
		return nil, errors.Errorf("invalid key type, expected *mldsaPrivateKey, got [%T]", k)
	}
	if key == nil || key.privKey == nil {
		return nil, errors.New("invalid key, *mldsaPrivateKey has no private key material")
	}
	if err := checkMLDSAOpts(opts); err != nil {
		return nil, err
	}

	return key.privKey.Sign(rand.Reader, msg, nil)
}

func verifyMLDSA(pk *mldsa.PublicKey, signature, msg []byte, opts bccsp.SignerOpts) (bool, error) {
	if pk == nil || *pk == (mldsa.PublicKey{}) {
		return false, errors.New("invalid ML-DSA public key, it must not be nil or zero")
	}
	if err := checkMLDSAOpts(opts); err != nil {
		return false, err
	}

	return mldsa.Verify(pk, msg, signature, nil) == nil, nil
}

type mldsaPrivateKeyVerifier struct{}

func (v *mldsaPrivateKeyVerifier) Verify(k bccsp.Key, signature, msg []byte, opts bccsp.SignerOpts) (bool, error) {
	key, ok := k.(*mldsaPrivateKey)
	if !ok {
		return false, errors.Errorf("invalid key type, expected *mldsaPrivateKey, got [%T]", k)
	}
	if key == nil || key.privKey == nil {
		return false, errors.New("invalid key, *mldsaPrivateKey has no private key material")
	}

	return verifyMLDSA(key.privKey.PublicKey(), signature, msg, opts)
}

type mldsaPublicKeyKeyVerifier struct{}

func (v *mldsaPublicKeyKeyVerifier) Verify(k bccsp.Key, signature, msg []byte, opts bccsp.SignerOpts) (bool, error) {
	key, ok := k.(*mldsaPublicKey)
	if !ok {
		return false, errors.Errorf("invalid key type, expected *mldsaPublicKey, got [%T]", k)
	}
	if key == nil || key.pubKey == nil {
		return false, errors.New("invalid key, *mldsaPublicKey has no public key material")
	}

	return verifyMLDSA(key.pubKey, signature, msg, opts)
}

type mldsaKeyGenerator struct {
	params mldsa.Parameters
}

func (kg *mldsaKeyGenerator) KeyGen(bccsp.KeyGenOpts) (bccsp.Key, error) {
	sk, err := mldsa.GenerateKey(kg.params)
	if err != nil {
		return nil, errors.Wrapf(err, "failed generating %s key", kg.params)
	}

	return &mldsaPrivateKey{sk}, nil
}

type mldsaPrivateKeyImportOptsKeyImporter struct{}

func (*mldsaPrivateKeyImportOptsKeyImporter) KeyImport(raw any, _ bccsp.KeyImportOpts) (bccsp.Key, error) {
	der, ok := raw.([]byte)
	if !ok {
		return nil, errors.New("invalid raw material, expected byte array")
	}
	if len(der) == 0 {
		return nil, errors.New("invalid raw, it must not be nil")
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.Wrap(err, "failed converting PKCS#8 to ML-DSA private key")
	}
	sk, ok := key.(*mldsa.PrivateKey)
	if !ok {
		return nil, errors.Errorf("failed casting to ML-DSA private key, got [%T]", key)
	}

	return &mldsaPrivateKey{sk}, nil
}

type mldsaGoPublicKeyImportOptsKeyImporter struct{}

func (*mldsaGoPublicKeyImportOptsKeyImporter) KeyImport(raw any, _ bccsp.KeyImportOpts) (bccsp.Key, error) {
	pk, ok := raw.(*mldsa.PublicKey)
	if !ok || pk == nil {
		return nil, errors.New("invalid raw material, expected *mldsa.PublicKey")
	}

	return &mldsaPublicKey{pk}, nil
}
