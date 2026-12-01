/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto/mldsa"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

type mldsaVerifier struct {
	pk *mldsa.PublicKey
}

// NewMLDSAVerifier returns a verifier for pure ML-DSA signatures over the full message.
func NewMLDSAVerifier(pk *mldsa.PublicKey) *mldsaVerifier {
	return &mldsaVerifier{pk: pk}
}

// Verify checks that sigma is a valid ML-DSA signature of message.
func (v *mldsaVerifier) Verify(message, sigma []byte) error {
	if v.pk == nil || *v.pk == (mldsa.PublicKey{}) {
		return errors.New("invalid ML-DSA public key")
	}
	if err := mldsa.Verify(v.pk, message, sigma, nil); err != nil {
		return errors.Wrap(err, "signature not valid")
	}

	return nil
}
