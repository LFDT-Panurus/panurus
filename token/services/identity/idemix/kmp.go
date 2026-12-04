/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemix

import (
	"context"

	bccsp "github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/driver"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	crypto2 "github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/membership"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
)

var logger = logging.MustGetLogger()

type NewKeyManagerFunc = func(
	conf *crypto2.Config,
	sigType bccsp.SignatureType,
	csp bccsp.BCCSP,
) (membership.KeyManager, error)

type KeyManagerProvider struct {
	issuerPublicKey []byte
	curveID         math.CurveID
	keyStore        bccsp.KeyStore

	newKeyManager NewKeyManagerFunc

	// ignoreVerifyOnlyWallet when set to true, for each wallet the service will force the load of the secrets
	ignoreVerifyOnlyWallet bool
}

func NewKeyManagerProvider(
	issuerPublicKey []byte,
	curveID math.CurveID,
	keyStore bccsp.KeyStore,
	ignoreVerifyOnlyWallet bool,
) *KeyManagerProvider {
	return NewKeyManagerProviderWithKeyManagerFactory(
		issuerPublicKey,
		curveID,
		keyStore,
		ignoreVerifyOnlyWallet,
		func(conf *crypto2.Config, sigType bccsp.SignatureType, csp bccsp.BCCSP) (membership.KeyManager, error) {
			return NewKeyManager(conf, sigType, csp)
		},
	)
}

func NewKeyManagerProviderWithKeyManagerFactory(
	issuerPublicKey []byte,
	curveID math.CurveID,
	keyStore bccsp.KeyStore,
	ignoreVerifyOnlyWallet bool,
	newKeyManager NewKeyManagerFunc,
) *KeyManagerProvider {
	return &KeyManagerProvider{
		issuerPublicKey:        issuerPublicKey,
		curveID:                curveID,
		keyStore:               keyStore,
		ignoreVerifyOnlyWallet: ignoreVerifyOnlyWallet,
		newKeyManager:          newKeyManager,
	}
}

func (l *KeyManagerProvider) Get(ctx context.Context, identityConfig *driver.IdentityConfiguration) (membership.KeyManager, error) {
	var conf *crypto2.Config
	var err error
	if len(identityConfig.Raw) != 0 {
		// load the config directly from identityConfig.Raw
		logger.Infof("load the config directly from identityConfig.Raw [%s][%s]", identityConfig.ID, utils.Hashable(identityConfig.Raw))
		conf, err = crypto2.NewConfigFromRaw(l.issuerPublicKey, identityConfig.Raw)
	} else {
		// load from URL
		logger.Infof("load the config form identityConfig.URL [%s][%s]", identityConfig.ID, identityConfig.URL)
		conf, err = crypto2.NewConfigWithIPK(l.issuerPublicKey, identityConfig.URL, l.ignoreVerifyOnlyWallet)
	}
	if err != nil {
		return nil, err
	}

	// instantiate provider from configuration
	cryptoProvider, err := crypto2.NewBCCSP(l.keyStore, l.curveID)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to instantiate crypto provider")
	}
	keyManager, err := l.newKeyManager(conf, bccsp.EidNymRhNym, cryptoProvider)
	if err != nil {
		return nil, errors.Wrapf(err, "failed instantiating idemix key manager provider from [%s]", identityConfig.URL)
	}

	// finalize identity configuration
	// remove SK and keep only SKI
	conf.Signer.Sk = nil
	identityConfigurationRawField, err := proto.Marshal(conf)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to marshal identity configuration")
	}
	identityConfig.Raw = identityConfigurationRawField

	return &WrappedKeyManager{
		KeyManager: keyManager,
		id:         identityConfig.ID,
	}, nil
}

type WrappedKeyManager struct {
	membership.KeyManager
	id string
}

func (k *WrappedKeyManager) Identity(ctx context.Context, auditInfo []byte) (*idriver.IdentityDescriptor, error) {
	if k.IsRemote() {
		return nil, errors.Errorf("cannot invoke this function, remote must register pseudonyms on wallet [%v]", k.id)
	}

	return k.KeyManager.Identity(ctx, auditInfo)
}

// DeserializeSignerNoProbe forwards to the wrapped KeyManager if it supports probe-free
// reconstruction. Embedding the membership.KeyManager interface does not promote methods outside
// that interface, so this explicit forward is required for the wrapped concrete type's
// DeserializeSignerNoProbe (e.g. idemix/idemixnym KeyManager) to be reachable through the wrapper.
func (k *WrappedKeyManager) DeserializeSignerNoProbe(ctx context.Context, raw []byte) (driver.Signer, error) {
	pf, ok := k.KeyManager.(idriver.ProbeFreeSignerDeserializer)
	if !ok {
		return nil, errors.Errorf("wrapped key manager does not support probe-free signer deserialization")
	}

	return pf.DeserializeSignerNoProbe(ctx, raw)
}

// signerDeriver is implemented by key managers that can derive a signer from audit info.
type signerDeriver interface {
	DeriveSigner(ctx context.Context, raw []byte, auditInfo []byte) (driver.Signer, error)
}

// DeriveSigner forwards to the wrapped KeyManager if it can derive signers (e.g. idemixnym).
// Embedding the membership.KeyManager interface does not promote it. A remote wallet has no key to
// derive from.
func (k *WrappedKeyManager) DeriveSigner(ctx context.Context, raw []byte, auditInfo []byte) (driver.Signer, error) {
	if k.IsRemote() {
		return nil, errors.Errorf("cannot derive signers on remote wallet [%v]", k.id)
	}
	d, ok := k.KeyManager.(signerDeriver)
	if !ok {
		return nil, errors.Errorf("wrapped key manager [%T] cannot derive signers", k.KeyManager)
	}

	return d.DeriveSigner(ctx, raw, auditInfo)
}
