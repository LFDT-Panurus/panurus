/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"

	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
)

type verifyingIdentity struct {
	bccsp               bccsp.BCCSP
	SignatureHashFamily string
	cert                *x509.Certificate
	pk                  bccsp.Key
}

func (f *verifyingIdentity) Serialize() ([]byte, error) {
	pb := &pem.Block{Bytes: f.cert.Raw, Type: "CERTIFICATE"}
	pemBytes := pem.EncodeToMemory(pb)
	if pemBytes == nil {
		return nil, errors.New("encoding of identity failed")
	}

	return pemBytes, nil
}

// signedData returns the bytes that the signature scheme of the certificate key signs:
// the message itself for ML-DSA (pure mode), its digest otherwise.
func (f *verifyingIdentity) signedData(msg []byte) ([]byte, error) {
	hashOpt, err := getHashOpt(f.SignatureHashFamily)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed getting hash function options")
	}
	if f.cert != nil {
		if _, ok := f.cert.PublicKey.(*mldsa.PublicKey); ok {
			return msg, nil
		}
	}
	digest, err := f.bccsp.Hash(msg, hashOpt)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed computing digest")
	}

	return digest, nil
}

func (f *verifyingIdentity) Verify(message, sigma []byte) error {
	toVerify, err := f.signedData(message)
	if err != nil {
		return err
	}

	valid, err := f.bccsp.Verify(f.pk, sigma, toVerify, nil)
	if err != nil {
		return errors.WithMessagef(err, "could not determine the validity of the signature")
	} else if !valid {
		return errors.New("signature is invalid")
	}

	return nil
}

type fullIdentity struct {
	*verifyingIdentity
	signer crypto.Signer
}

func (f *fullIdentity) Sign(msg []byte) ([]byte, error) {
	toSign, err := f.signedData(msg)
	if err != nil {
		return nil, err
	}

	return f.signer.Sign(rand.Reader, toSign, nil)
}

func (f *fullIdentity) Serialize() ([]byte, error) {
	pb := &pem.Block{Bytes: f.cert.Raw, Type: "CERTIFICATE"}
	pemBytes := pem.EncodeToMemory(pb)
	if pemBytes == nil {
		return nil, errors.New("encoding of identity failed")
	}

	return pemBytes, nil
}

func (f *fullIdentity) Verify(message, sigma []byte) error {
	toVerify, err := f.signedData(message)
	if err != nil {
		return err
	}

	valid, err := f.bccsp.Verify(f.pk, sigma, toVerify, nil)
	if err != nil {
		return errors.WithMessagef(err, "could not determine the validity of the signature")
	} else if !valid {
		return errors.New("signature is invalid")
	}

	return nil
}

type IdentityFactory struct {
	bccsp               bccsp.BCCSP
	SignatureHashFamily string
}

func NewIdentityFactory(bccsp bccsp.BCCSP, signatureHashFamily string) *IdentityFactory {
	return &IdentityFactory{bccsp: bccsp, SignatureHashFamily: signatureHashFamily}
}

func (f *IdentityFactory) GetFullIdentity(sidInfo *SigningIdentityInfo) (*fullIdentity, error) {
	if sidInfo == nil {
		return nil, errors.New("nil signing identity info")
	}

	// Extract the public part of the identity
	idPub, pubKey, cryptoPK, err := f.getIdentityFromConf(sidInfo.PublicSigner)
	if err != nil {
		return nil, err
	}

	// Find the matching private key in the BCCSP keystore
	key, err := f.bccsp.GetKey(pubKey.SKI())
	// Less Secure: Attempt to import Private Key from KeyInfo, if BCCSP was not able to find a private key
	if err != nil || key == nil || !key.Private() {
		if sidInfo.PrivateSigner == nil || sidInfo.PrivateSigner.KeyMaterial == nil {
			return nil, errors.New("key material not found in SigningIdentityInfo")
		}
		pemKey, _ := pem.Decode(sidInfo.PrivateSigner.KeyMaterial)
		if pemKey == nil {
			return nil, errors.Errorf("%s: wrong PEM encoding", sidInfo.PrivateSigner.KeyIdentifier)
		}
		defer clear(pemKey.Bytes)
		var tempOpts, persistOpts bccsp.KeyImportOpts
		switch cryptoPK.(type) {
		case *ecdsa.PublicKey:
			tempOpts = &bccsp.ECDSAPrivateKeyImportOpts{Temporary: true}
			persistOpts = &bccsp.ECDSAPrivateKeyImportOpts{Temporary: false}
		case *mldsa.PublicKey:
			tempOpts = &bccsp.MLDSAPrivateKeyImportOpts{Temporary: true}
			persistOpts = &bccsp.MLDSAPrivateKeyImportOpts{Temporary: false}
		default:
			return nil, errors.Errorf("unsupported public key type [%T]", cryptoPK)
		}
		// Import temporarily first to verify the SKI matches the certificate before persisting.
		imported, err := f.bccsp.KeyImport(pemKey.Bytes, tempOpts)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to import private key")
		}
		if !bytes.Equal(imported.SKI(), pubKey.SKI()) {
			return nil, errors.New("private key does not match the certificate public key")
		}
		if _, err := f.bccsp.KeyImport(pemKey.Bytes, persistOpts); err != nil {
			return nil, errors.WithMessagef(err, "failed to persist private key")
		}
	}

	// get the peer signer
	identitySigner, err := NewSKIBasedSigner(f.bccsp, pubKey.SKI(), cryptoPK)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to create identity signer")
	}

	return &fullIdentity{
		verifyingIdentity: &verifyingIdentity{
			bccsp:               f.bccsp,
			SignatureHashFamily: f.SignatureHashFamily,
			cert:                idPub,
			pk:                  pubKey,
		},
		signer: identitySigner,
	}, nil
}

func (f *IdentityFactory) DeserializeFullIdentity(raw []byte) (*fullIdentity, error) {
	if len(raw) == 0 {
		return nil, errors.New("nil identity")
	}

	// Extract the public part of the identity
	idPub, pubKey, cryptoPK, err := f.getIdentityFromConf(raw)
	if err != nil {
		return nil, err
	}

	// Find the matching private key in the BCCSP keystore
	key, err := f.bccsp.GetKey(pubKey.SKI())
	if err != nil {
		return nil, err
	}
	if key == nil || !key.Private() {
		return nil, errors.New("matching key in keystore is not a private key")
	}

	// get the peer signer
	identitySigner, err := NewSKIBasedSigner(f.bccsp, pubKey.SKI(), cryptoPK)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to create identity signer")
	}

	return &fullIdentity{
		verifyingIdentity: &verifyingIdentity{
			bccsp:               f.bccsp,
			SignatureHashFamily: f.SignatureHashFamily,
			cert:                idPub,
			pk:                  pubKey,
		},
		signer: identitySigner,
	}, nil
}

func (f *IdentityFactory) GetIdentity(sidInfo *SigningIdentityInfo) (*verifyingIdentity, error) {
	if sidInfo == nil {
		return nil, errors.New("nil signing identity info")
	}

	// Extract the public part of the identity
	idPub, pubKey, _, err := f.getIdentityFromConf(sidInfo.PublicSigner)
	if err != nil {
		return nil, errors.New("failed getting identity from config")
	}

	return &verifyingIdentity{
		bccsp:               f.bccsp,
		SignatureHashFamily: f.SignatureHashFamily,
		cert:                idPub,
		pk:                  pubKey,
	}, nil
}

func (f *IdentityFactory) getIdentityFromConf(idBytes []byte) (*x509.Certificate, bccsp.Key, crypto.PublicKey, error) {
	// get a cert
	cert, err := f.getCertFromPem(idBytes)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "failed getting certificate")
	}

	// get the public key in the right format
	certPubK, err := f.bccsp.KeyImport(cert, &bccsp.X509PublicKeyImportOpts{Temporary: true})
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "failed to import certificate")
	}

	cryptoPK, ok := cert.PublicKey.(crypto.PublicKey)
	if !ok {
		return nil, nil, nil, errors.Errorf("certificate public key is not a cryptographic public key")
	}

	return cert, certPubK, cryptoPK, nil
}

func (f *IdentityFactory) getCertFromPem(idBytes []byte) (*x509.Certificate, error) {
	if idBytes == nil {
		return nil, errors.New("nil id")
	}

	// Decode the pem bytes
	pemCert, _ := pem.Decode(idBytes)
	if pemCert == nil {
		return nil, errors.Errorf("could not decode pem bytes [%v]", utils.Hashable(idBytes))
	}

	// get a cert
	var cert *x509.Certificate
	cert, err := x509.ParseCertificate(pemCert.Bytes)
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse x509 cert")
	}

	return cert, nil
}

func getHashOpt(hashFamily string) (bccsp.HashOpts, error) {
	switch hashFamily {
	case bccsp.SHA2:
		return bccsp.GetHashOpt(bccsp.SHA256)
	case bccsp.SHA3:
		return bccsp.GetHashOpt(bccsp.SHA3_256)
	}

	return nil, errors.Errorf("hash family not recognized [%s]", hashFamily)
}
