/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger/fabric-lib-go/bccsp"
)

// SerializeIdentity serializes the public signing identity from conf.
func SerializeIdentity(conf *Config) ([]byte, error) {
	if conf == nil {
		return nil, errors.New("nil config")
	}
	factory, err := getIdentityFactory(conf, nil, nil)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get identity factory")
	}
	signingIdentity, err := factory.GetIdentity(conf.SigningIdentity)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get signing identity")
	}

	return signingIdentity.Serialize()
}

// GetSigningIdentity retrieves a signing identity from the passed arguments.
// If keyStorePath is empty, then it is assumed that the key is at configPath/keystore
func GetSigningIdentity(conf *Config, bccspConfig *BCCSP, keyStore bccsp.KeyStore) (driver.FullIdentity, error) {
	if conf == nil {
		return nil, errors.New("nil config")
	}
	factory, err := getIdentityFactory(conf, bccspConfig, keyStore)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get identity factory")
	}
	signingIdentity, err := factory.GetFullIdentity(conf.SigningIdentity)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get signing identity")
	}

	return signingIdentity, nil
}

func DeserializeIdentity(raw []byte, bccspConfig *BCCSP, keyStore bccsp.KeyStore) (driver.FullIdentity, error) {
	factory, err := getIdentityFactory(&Config{
		CryptoConfig: &CryptoConfig{
			SignatureHashFamily: bccsp.SHA2,
		},
	}, bccspConfig, keyStore)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get identity factory")
	}
	signingIdentity, err := factory.DeserializeFullIdentity(raw)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get signing identity")
	}

	return signingIdentity, nil
}

// getIdentityFactory instantiates a new IdentityFactory for the passed parameters.
func getIdentityFactory(conf *Config, bccspConfig *BCCSP, keyStore bccsp.KeyStore) (*IdentityFactory, error) {
	if conf == nil || conf.CryptoConfig == nil {
		return nil, errors.New("missing crypto config")
	}
	csp, err := GetBCCSPFromConf(bccspConfig, keyStore)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get bccsp from config [%v]", bccspConfig)
	}

	return NewIdentityFactory(csp, conf.CryptoConfig.SignatureHashFamily), nil
}
