/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package hashsuite provides the hash functions that a Fiat-Shamir transcript
// (see package fiatshamir) can use. A driver chooses the suite, e.g. through its public parameters.
package hashsuite

import (
	"crypto/sha256"
	"crypto/sha3"
	"hash"
	"math/big"

	math "github.com/IBM/mathlib"
)

// Suite is a hash function family for Fiat-Shamir transcripts.
type Suite interface {
	// New returns a fresh hasher.
	New() hash.Hash
	// HashToZr maps data to a scalar of curve.
	HashToZr(curve *math.Curve, data []byte) *math.Zr
}

type sha2Suite struct{}

func (sha2Suite) New() hash.Hash { return sha256.New() }

// HashToZr delegates to mathlib's Curve.HashToZr, which is SHA2-256 reduced modulo the group order.
// Delegating keeps the legacy behavior identical on every curve.
func (sha2Suite) HashToZr(curve *math.Curve, data []byte) *math.Zr {
	return curve.HashToZr(data)
}

type sha3Suite struct{}

func (sha3Suite) New() hash.Hash { return sha3.New256() }

// HashToZr expands data to 512 bits, SHA3-256(0x00||data)||SHA3-256(0x01||data),
// and reduces it modulo the group order, so the bias is negligible.
func (sha3Suite) HashToZr(curve *math.Curve, data []byte) *math.Zr {
	var wide [64]byte
	for i := range 2 {
		h := sha3.New256()
		_, _ = h.Write([]byte{byte(i)})
		_, _ = h.Write(data)
		copy(wide[i*32:], h.Sum(nil))
	}

	return reduce(curve, wide[:])
}

func reduce(curve *math.Curve, b []byte) *math.Zr {
	x := new(big.Int).SetBytes(b)
	x.Mod(x, curve.GroupOrder.BigInt())

	return curve.NewZrFromBigInt(x)
}

// SHA2_256 returns the SHA2-256 suite. It is the default.
func SHA2_256() Suite { return sha2Suite{} } //nolint:ireturn // factory for the hash suite abstraction

// SHA3_256 returns the SHA3-256 suite.
func SHA3_256() Suite { return sha3Suite{} } //nolint:ireturn // factory for the hash suite abstraction

// OrDefault returns s, or SHA2_256() when s is nil.
func OrDefault(s Suite) Suite { //nolint:ireturn // factory for the hash suite abstraction
	if s == nil {
		return SHA2_256()
	}

	return s
}
