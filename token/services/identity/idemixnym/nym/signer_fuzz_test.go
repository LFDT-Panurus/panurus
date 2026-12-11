/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package nym

import (
	"encoding/asn1"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

type fuzzBackedDeser struct{}

func (fuzzBackedDeser) DeserializeAgainstNymEID([]byte, []byte) (*crypto.DeserializedIdentity, error) {
	return nil, errors.New("fuzz stub")
}

func FuzzVerifierVerifyNoPanic(f *testing.F) {
	validASN1, _ := asn1.Marshal(Signature{Creator: []byte("creator"), Signature: []byte("sig")})
	f.Add([]byte{}, []byte{}, []byte{})
	f.Add([]byte("nym"), []byte("msg"), validASN1)
	f.Add([]byte("nym"), []byte("msg"), []byte("garbage"))

	f.Fuzz(func(t *testing.T, nymEID, msg, sigma []byte) {
		if len(nymEID) > 16<<10 || len(msg) > 16<<10 || len(sigma) > 64<<10 {
			return
		}
		v := &Verifier{NymEID: nymEID, Backed: fuzzBackedDeser{}}
		_ = v.Verify(msg, sigma)
	})
}
