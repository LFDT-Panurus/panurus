/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
)

// mldsaSKI is the SHA-256 of the FIPS 204 public key encoding, as in the fabric-lib-go SW BCCSP.
func mldsaSKI(pk *mldsa.PublicKey) []byte {
	h := sha256.Sum256(pk.Bytes())

	return h[:]
}

type mldsaPrivateKey struct {
	privKey *mldsa.PrivateKey
}

// Bytes is not supported for private keys.
func (k *mldsaPrivateKey) Bytes() ([]byte, error) {
	return nil, errors.New("not supported")
}

// SKI returns the subject key identifier of this key.
func (k *mldsaPrivateKey) SKI() []byte {
	if k.privKey == nil {
		return nil
	}

	return mldsaSKI(k.privKey.PublicKey())
}

// Symmetric returns false.
func (k *mldsaPrivateKey) Symmetric() bool { return false }

// Private returns true.
func (k *mldsaPrivateKey) Private() bool { return true }

// PublicKey returns the public part of this key.
func (k *mldsaPrivateKey) PublicKey() (bccsp.Key, error) {
	if k.privKey == nil {
		return nil, errors.New("invalid ML-DSA private key, it must not be nil")
	}

	return &mldsaPublicKey{k.privKey.PublicKey()}, nil
}

// marshall returns the PKCS#8 PEM encoding of the private key.
func (k *mldsaPrivateKey) marshall() ([]byte, error) {
	if k.privKey == nil {
		return nil, errors.New("invalid ML-DSA private key, it must not be nil")
	}
	der, err := x509.MarshalPKCS8PrivateKey(k.privKey)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal ML-DSA private key")
	}

	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// unmarshall decodes the PKCS#8 PEM encoding of an ML-DSA private key.
func (k *mldsaPrivateKey) unmarshall(raw []byte) error {
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" {
		return errors.New("failed to decode PEM block containing ML-DSA private key")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return errors.Wrap(err, "failed to unmarshal private key")
	}
	sk, ok := key.(*mldsa.PrivateKey)
	if !ok {
		return errors.Errorf("key is not of type *mldsa.PrivateKey, got [%T]", key)
	}
	k.privKey = sk

	return nil
}

type mldsaPublicKey struct {
	pubKey *mldsa.PublicKey
}

// Bytes returns the PKIX encoding of the key.
func (k *mldsaPublicKey) Bytes() ([]byte, error) {
	if k.pubKey == nil {
		return nil, errors.New("invalid ML-DSA public key, it must not be nil")
	}
	raw, err := x509.MarshalPKIXPublicKey(k.pubKey)
	if err != nil {
		return nil, errors.Wrap(err, "failed marshalling key")
	}

	return raw, nil
}

// SKI returns the subject key identifier of this key.
func (k *mldsaPublicKey) SKI() []byte {
	if k.pubKey == nil {
		return nil
	}

	return mldsaSKI(k.pubKey)
}

// Symmetric returns false.
func (k *mldsaPublicKey) Symmetric() bool { return false }

// Private returns false.
func (k *mldsaPublicKey) Private() bool { return false }

// PublicKey returns the key itself.
func (k *mldsaPublicKey) PublicKey() (bccsp.Key, error) { return k, nil }

// marshall returns the PKIX PEM encoding of the public key.
func (k *mldsaPublicKey) marshall() ([]byte, error) {
	raw, err := k.Bytes()
	if err != nil {
		return nil, err
	}

	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}), nil
}

// unmarshall decodes the PKIX PEM encoding of an ML-DSA public key.
func (k *mldsaPublicKey) unmarshall(raw []byte) error {
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "PUBLIC KEY" {
		return errors.New("failed to decode PEM block containing ML-DSA public key")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return errors.Wrap(err, "failed to parse public key")
	}
	pk, ok := key.(*mldsa.PublicKey)
	if !ok {
		return errors.Errorf("key is not of type *mldsa.PublicKey, got [%T]", key)
	}
	k.pubKey = pk

	return nil
}
