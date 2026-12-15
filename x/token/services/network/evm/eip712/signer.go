/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package eip712

import (
	"bytes"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/crypto"
)

const (
	// signatureLength is the length in bytes of an endorsement signature: r (32) || s (32) || v (1).
	signatureLength = 65
	// privateKeyLength is the length in bytes of a secp256k1 private-key scalar.
	privateKeyLength = 32

	// vOffset is the value added to the recovery id to obtain v, per the Ethereum convention.
	vOffset = 27
)

// secp256k1HalfN is secp256k1's group order divided by two, big-endian. Signatures whose s exceeds
// it are malleable (EIP-2) and are rejected by the EndorsementVerifier contract; the signer enforces
// the same bound so the two sides can never disagree.
var secp256k1HalfN = [32]byte{
	0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
	0x5d, 0x57, 0x6e, 0x73, 0x57, 0xa4, 0x50, 0x1d, 0xdf, 0xe9, 0x2f, 0x46, 0x68, 0x1b, 0x20, 0xa0,
}

// KeyLoader loads a secp256k1 private key on demand for a single signing operation. Signer zeroes
// the returned key immediately after signing so private key material does not linger in memory.
type KeyLoader func() (*secp256k1.PrivateKey, error)

// Signer produces the endorsement signatures the EndorsementVerifier contract accepts: 65-byte
// {r,s,v} with v in {27,28} and low-s, over an EIP-712 digest. It wraps a secp256k1 private key
// (decred implementation; go-ethereum must not be linked).
//
// Byte-format notes: decred's SignCompact returns the recovery byte FIRST ({v,r,s}),
// so Sign reorders to the Ethereum wire format {r,s,v}; signing always uses the uncompressed-pubkey
// recovery convention so v stays in {27,28}; and dcrd signatures are canonical (low-s) by
// construction, but Sign asserts it anyway so a library change cannot silently reintroduce
// malleable signatures.
type Signer struct {
	key     *secp256k1.PrivateKey
	loadKey KeyLoader
	address client.Address
}

// newSigner returns a Signer over the given in-memory private key. Prefer NewSignerFromLoader in
// production so private keys are loaded on demand and zeroed after each signature rather than cached.
func newSigner(key *secp256k1.PrivateKey) *Signer {
	return &Signer{key: key, address: PubKeyToAddress(key.PubKey())}
}

// NewSignerFromLoader returns a Signer that loads its secp256k1 private key on demand via loader for
// each Sign call and zeroes it immediately afterwards, keeping private key material out of long-lived
// memory. address is the expected Ethereum address of the key.
func NewSignerFromLoader(address client.Address, loader KeyLoader) (*Signer, error) {
	if loader == nil {
		return nil, errors.New("eip712 signer: nil key loader")
	}
	if address == (client.Address{}) {
		return nil, errors.New("eip712 signer: zero signer address")
	}

	return &Signer{loadKey: loader, address: address}, nil
}

// NewSignerFromBytes returns a Signer over a raw 32-byte private-key scalar. It rejects scalars of
// the wrong length, the zero scalar (whose public key is the point at infinity), and a scalar at or
// above the curve order: secp256k1.PrivKeyFromBytes would silently reduce such a value modulo the
// order rather than erroring, producing a signer for a different key than the raw bytes represent.
func NewSignerFromBytes(raw []byte) (*Signer, error) {
	if len(raw) != privateKeyLength {
		return nil, errors.Errorf("invalid private key length: expected %d bytes, got %d", privateKeyLength, len(raw))
	}
	key, err := DecodePrivateKeyScalar(raw)
	if err != nil {
		return nil, err
	}

	return newSigner(key), nil
}

// DecodePrivateKeyScalar parses raw as a private-key scalar, rejecting the zero scalar and anything
// that overflows the curve order instead of silently reducing it modulo the order.
func DecodePrivateKeyScalar(raw []byte) (*secp256k1.PrivateKey, error) {
	var scalar secp256k1.ModNScalar
	defer scalar.Zero()
	if overflow := scalar.SetByteSlice(raw); overflow {
		return nil, errors.New("invalid private key: scalar is not less than the curve order")
	}
	if scalar.IsZero() {
		return nil, errors.New("invalid private key: zero scalar")
	}

	return secp256k1.NewPrivateKey(&scalar), nil
}

// Address returns the Ethereum address of the signer, as registered in the EndorsementVerifier.
func (s *Signer) Address() client.Address {
	return s.address
}

// Sign signs an EIP-712 digest and returns the 65-byte {r,s,v} signature the contract verifies.
func (s *Signer) Sign(digest [32]byte) ([]byte, error) {
	key := s.key
	if s.loadKey != nil {
		loaded, err := s.loadKey()
		if err != nil {
			return nil, errors.Wrap(err, "failed to load signing key")
		}
		if loaded == nil {
			return nil, errors.New("eip712 signer: key loader returned a nil key")
		}
		defer loaded.Zero()
		if got := PubKeyToAddress(loaded.PubKey()); got != s.address {
			return nil, errors.Errorf("eip712 signer: loaded key derives address %s, expected %s", got, s.address)
		}
		key = loaded
	}
	if key == nil {
		return nil, errors.New("eip712 signer: no signing key available")
	}

	// SignCompact returns {v, r, s} with v = 27 + recovery id (+4 if the compressed-pubkey
	// convention were requested; it never is here, keeping v in {27,28}).
	compact := ecdsa.SignCompact(key, digest[:], false)
	if len(compact) != signatureLength {
		return nil, errors.Errorf("unexpected compact signature length %d", len(compact))
	}

	sig := make([]byte, signatureLength)
	copy(sig[:64], compact[1:])
	sig[64] = compact[0]

	if err := checkSignatureFormat(sig); err != nil {
		return nil, errors.Wrapf(err, "signing produced a non-canonical signature")
	}

	return sig, nil
}

// PubKeyToAddress derives the Ethereum address of a secp256k1 public key:
// keccak256 of the 64-byte uncompressed key X || Y (the leading 0x04 byte stripped), low 20 bytes.
func PubKeyToAddress(pub *secp256k1.PublicKey) client.Address {
	uncompressed := pub.SerializeUncompressed() // 65 bytes: 0x04 || X || Y
	digest := crypto.Keccak256(uncompressed[1:])

	return client.BytesToAddress(digest[12:])
}

// RecoverAddress recovers the signer address of a 65-byte {r,s,v} signature over digest. It
// enforces the same format rules as the EndorsementVerifier contract (length, v in {27,28}, low-s),
// so an endorsement accepted here is accepted on-chain and vice versa.
func RecoverAddress(digest [32]byte, sig []byte) (client.Address, error) {
	if err := checkSignatureFormat(sig); err != nil {
		return client.Address{}, err
	}

	// RecoverCompact expects decred's {v, r, s} layout.
	compact := make([]byte, signatureLength)
	compact[0] = sig[64]
	copy(compact[1:], sig[:64])

	pub, _, err := ecdsa.RecoverCompact(compact, digest[:])
	if err != nil {
		return client.Address{}, errors.Wrapf(err, "failed to recover public key")
	}

	return PubKeyToAddress(pub), nil
}

// checkSignatureFormat enforces the contract's signature rules: 65 bytes, v in {27,28}, low-s.
func checkSignatureFormat(sig []byte) error {
	if len(sig) != signatureLength {
		return errors.Errorf("invalid signature length: expected %d bytes, got %d", signatureLength, len(sig))
	}
	if v := sig[64]; v != vOffset && v != vOffset+1 {
		return errors.Errorf("invalid signature v: expected 27 or 28, got %d", sig[64])
	}
	if bytes.Compare(sig[32:64], secp256k1HalfN[:]) > 0 {
		return errors.New("invalid signature: s is in the upper half of the group order (malleable)")
	}

	return nil
}
