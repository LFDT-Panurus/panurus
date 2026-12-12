/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package x509

import (
	"context"
	"fmt"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
)

const (
	IdentityType       = tdriver.X509IdentityType
	IdentityTypeString = tdriver.X509IdentityTypeString
)

var logger = logging.MustGetLogger()

// KeyManager manages X.509 identities, verifiers, and signers backed by a BCCSP keystore.
type KeyManager struct {
	sID                 tdriver.SigningIdentity
	id                  []byte
	enrollmentID        string
	identityDescriptor  *idriver.IdentityDescriptor
	bccspConfig         *crypto.BCCSP
	keyStore            bccsp.KeyStore
	csp                 bccsp.BCCSP
	signatureHashFamily string
}

// NewKeyManager returns a new X509 provider with the passed BCCSP configuration.
// If the configuration path contains the secret key,
// then the provider can generate also signatures, otherwise it cannot.
func NewKeyManager(
	path string,
	bccspConfig *crypto.BCCSP,
	keyStore crypto.KeyStore,
) (*KeyManager, *crypto.Config, error) {
	p, conf, err := NewKeyManagerFromConf(nil, path, "", bccspConfig, keyStore)
	if err != nil {
		return nil, nil, err
	}

	return p, conf, nil
}

func NewKeyManagerFromConf(
	conf *crypto.Config,
	configPath, keyStoreDirName string,
	bccspConfig *crypto.BCCSP,
	keyStore crypto.KeyStore,
) (*KeyManager, *crypto.Config, error) {
	if keyStore == nil {
		return nil, nil, errors.New("no keyStore provided")
	}
	if conf == nil {
		logger.Debugf("load x509 config from [%s]", configPath)
		var err error
		conf, err = crypto.LoadConfig(configPath, keyStoreDirName)
		if err != nil {
			logger.Errorf("failed loading x509 configuration [%+v]", err)

			return nil, nil, errors.WithMessagef(err, "could not get config from dir [%s]", configPath)
		}
	}
	logger.Debugf("load x509 config, check version...")
	// enforce version
	if conf.Version != crypto.ProtobufProtocolVersionV1 {
		return nil, nil, errors.Errorf("unsupported protocol version: %d", conf.Version)
	}
	logger.Debugf("load x509 config, new signing key manager...")
	p, strippedConf, err := newSigningKeyManager(conf, bccspConfig, keyStore)
	if err == nil {
		logger.Debugf("load x509 config, new signing key manager...done [%v]", p)

		return p, strippedConf, nil
	}
	// load as verify only
	p, conf, err = newVerifyingKeyManager(conf, bccspConfig)
	if err != nil {
		return nil, nil, err
	}

	return p, conf, nil
}

func newSigningKeyManager(conf *crypto.Config, bccspConfig *crypto.BCCSP, keyStore crypto.KeyStore) (*KeyManager, *crypto.Config, error) {
	if conf == nil {
		return nil, nil, errors.New("nil config")
	}
	if conf.CryptoConfig == nil {
		return nil, nil, errors.New("missing crypto config")
	}
	cspInstance, err := crypto.GetBCCSPFromConf(bccspConfig, keyStore)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to get bccsp from config [%v]", bccspConfig)
	}
	hashFamily := conf.CryptoConfig.SignatureHashFamily
	sID, err := crypto.NewIdentityFactory(cspInstance, hashFamily).GetFullIdentity(conf.SigningIdentity)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to get signing identity")
	}
	idRaw, err := sID.Serialize()
	if err != nil {
		return nil, nil, err
	}
	// Zero and strip private key material from conf once imported into the keystore so it is
	// never persisted into identity_configurations (idConfig.Raw) or retained in memory.
	if conf.SigningIdentity != nil && conf.SigningIdentity.PrivateSigner != nil {
		clear(conf.SigningIdentity.PrivateSigner.KeyMaterial)
	}
	strippedConf, err := crypto.RemovePrivateSigner(conf)
	if err != nil {
		return nil, nil, err
	}
	km, err := newKeyManager(sID, idRaw, bccspConfig, keyStore, cspInstance, hashFamily)
	if err != nil {
		return nil, nil, err
	}

	return km, strippedConf, nil
}

func newVerifyingKeyManager(conf *crypto.Config, bccspConfig *crypto.BCCSP) (*KeyManager, *crypto.Config, error) {
	conf, err := crypto.RemovePrivateSigner(conf)
	if err != nil {
		return nil, nil, err
	}
	idRaw, err := crypto.SerializeIdentity(conf)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to load identity")
	}
	p, err := newKeyManager(nil, idRaw, bccspConfig, nil, nil, "")
	if err != nil {
		return nil, nil, err
	}

	return p, conf, nil
}

func newKeyManager(sID tdriver.SigningIdentity, id []byte, bccspConfig *crypto.BCCSP, keyStore bccsp.KeyStore, cspInstance bccsp.BCCSP, signatureHashFamily string) (*KeyManager, error) {
	enrollmentID, err := crypto.GetEnrollmentID(id)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get enrollment id")
	}
	revocationHandle, err := crypto.GetRevocationHandle(id)
	if err != nil {
		return nil, errors.Wrapf(err, "failed getting revocation handle")
	}
	ai := &AuditInfo{
		EID: enrollmentID,
		RH:  revocationHandle,
	}
	auditInfoRaw, err := ai.Bytes()
	if err != nil {
		return nil, err
	}
	identityDescriptor := &idriver.IdentityDescriptor{
		Identity:  id,
		AuditInfo: auditInfoRaw,
		Signer:    sID,
	}

	return &KeyManager{
		identityDescriptor:  identityDescriptor,
		sID:                 sID,
		id:                  id,
		enrollmentID:        enrollmentID,
		bccspConfig:         bccspConfig,
		keyStore:            keyStore,
		csp:                 cspInstance,
		signatureHashFamily: signatureHashFamily,
	}, nil
}

func (p *KeyManager) IsRemote() bool {
	return p.sID == nil
}

func (p *KeyManager) Identity(context.Context, []byte) (*idriver.IdentityDescriptor, error) {
	return p.identityDescriptor, nil
}

func (p *KeyManager) EnrollmentID() string {
	return p.enrollmentID
}

func (p *KeyManager) DeserializeVerifier(ctx context.Context, raw []byte) (tdriver.Verifier, error) {
	return crypto.DeserializeVerifier(raw)
}

// DeserializeSigner reconstructs an X.509 signer backed by this key manager's BCCSP instance.
func (p *KeyManager) DeserializeSigner(ctx context.Context, raw []byte) (tdriver.Signer, error) {
	if p.csp != nil {
		hashFamily := p.signatureHashFamily
		if hashFamily == "" {
			hashFamily = bccsp.SHA2
		}

		return crypto.NewIdentityFactory(p.csp, hashFamily).DeserializeFullIdentity(raw)
	}

	return crypto.DeserializeIdentity(raw, p.bccspConfig, p.keyStore)
}

func (p *KeyManager) Info(ctx context.Context, raw []byte, auditInfo []byte) (string, error) {
	return crypto.Info(raw)
}

func (p *KeyManager) Anonymous() bool {
	return false
}

func (p *KeyManager) String() string {
	return fmt.Sprintf("X509 KeyManager for EID [%s]", p.enrollmentID)
}

func (p *KeyManager) IdentityType() idriver.IdentityType {
	return IdentityType
}

func (p *KeyManager) SigningIdentity() tdriver.SigningIdentity {
	return p.sID
}
