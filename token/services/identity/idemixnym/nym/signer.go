/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package nym

import (
	"encoding/asn1"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/marshal"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Signature carries the creator's Idemix identity alongside the pseudonym signature.
type Signature struct {
	Creator   []byte
	Signature []byte
}

// Signer signs messages using an underlying Idemix pseudonym signer and wraps the creator identity.
type Signer struct {
	Creator []byte
	Signer  driver.Signer
}

// Sign signs message and encodes the creator identity and signature in ASN.1 DER.
func (s *Signer) Sign(message []byte) ([]byte, error) {
	signature, err := s.Signer.Sign(message)
	if err != nil {
		return nil, err
	}

	return asn1.Marshal(Signature{
		Creator:   s.Creator,
		Signature: signature,
	})
}

// Verifier verifies the signature of a message under a given commitment of an Enrollment ID
type Verifier struct {
	NymEID []byte // This is the PK against which the verifier verifies signature
	Backed backedDeserializer
}

// Verify verifies sigma over message against the verifier's NymEID commitment.
func (v *Verifier) Verify(message, sigma []byte) error {
	if len(v.NymEID) == 0 {
		return errors.New("cannot verify idemix-plus signature: empty nym EID")
	}
	if v.Backed == nil {
		return errors.New("cannot verify idemix-plus signature: nil backend deserializer")
	}
	sig := &Signature{}
	if err := marshal.UnmarshalCanonicalDER(sigma, sig); err != nil {
		return errors.Wrapf(
			err,
			"failed to verify idemix-plus signature [len=%d][%s]",
			len(sigma),
			utils.Hashable(sigma),
		)
	}

	id, err := v.Backed.DeserializeAgainstNymEID(sig.Creator, v.NymEID)
	if err != nil {
		return errors.Wrapf(err, "failed to get idemix deserializer")
	}

	return id.Identity.Verify(message, sig.Signature)
}
