/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto/ecdsa"
	"crypto/mldsa"
	"fmt"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

func DeserializeVerifier(id driver.Identity) (driver.Verifier, error) {
	genericPublicKey, err := PemDecodeKey(id)
	if err != nil {
		return nil, errors.Wrap(err, "failed parsing received public key")
	}
	switch publicKey := genericPublicKey.(type) {
	case *ecdsa.PublicKey:
		return NewECDSAVerifier(publicKey), nil
	case *mldsa.PublicKey:
		return NewMLDSAVerifier(publicKey), nil
	default:
		return nil, errors.Errorf("expected *ecdsa.PublicKey or *mldsa.PublicKey, got [%T]", genericPublicKey)
	}
}

func Info(raw []byte) (string, error) {
	cert, err := PemDecodeCert(raw)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("X509: [%s][%s]", driver.Identity(raw).UniqueID(), cert.Subject.CommonName), nil
}
