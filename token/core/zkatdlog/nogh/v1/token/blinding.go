/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// blindingDomain separates the hash used to derive blinding factors from any other use of SHA-256.
const blindingDomain = "panurus/zkatdlog/hashed-blinding-factor/v1"

// deriveBlindingFactor computes y = H(type, value, r) in Zr.
// H is domain-separated SHA-256 over length-prefixed fields, expanded to 512 bits
// and reduced modulo the group order, which keeps the bias negligible.
// Tying y to type and value prevents a discrete-log-capable adversary from opening
// a commitment to other attributes by shifting y.
func deriveBlindingFactor(c *math.Curve, tokenType token.Type, value, r *math.Zr) (*math.Zr, error) {
	if c == nil || value == nil || r == nil {
		return nil, errors.New("cannot derive blinding factor: nil input")
	}
	h := make([]byte, 0, 2*sha256.Size)
	for i := byte(0); i < 2; i++ {
		d := sha256.New()
		_, _ = d.Write([]byte{i}) // hash.Hash.Write never returns an error
		writeField(d, []byte(blindingDomain))
		writeField(d, []byte(tokenType))
		writeField(d, value.Bytes())
		writeField(d, r.Bytes())
		h = d.Sum(h)
	}

	return c.NewZrFromBytes(h), nil
}

// writeField writes a length-prefixed field, so that the encoding is injective.
// It ignores the Write results because hash.Hash.Write never returns an error.
func writeField(w hash.Hash, b []byte) {
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(b))) //nolint:gosec // lengths are small
	_, _ = w.Write(l[:])
	_, _ = w.Write(b)
}
