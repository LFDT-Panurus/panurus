/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package hashsuite_test

import (
	"math/big"
	"testing"

	math "github.com/IBM/mathlib"
	pp "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSHA2MatchesMathlib(t *testing.T) {
	for _, id := range []math.CurveID{math.BN254, math.BLS12_381_BBS_GURVY, math.FP256BN_AMCL, math.BLS12_381_GURVY, math.BLS12_377_GURVY} {
		c := math.Curves[id]
		for _, in := range [][]byte{nil, {}, []byte("USD"), make([]byte, 1000)} {
			assert.True(t, c.HashToZr(in).Equals(hashsuite.SHA2_256().HashToZr(c, in)))
		}
	}
}

// TestSHA3KnownAnswer pins the SHA3 expansion SHA3-256(0x00||d)||SHA3-256(0x01||d), reduced mod the group order.
// The vector comes from Python's hashlib, independent of this package.
func TestSHA3KnownAnswer(t *testing.T) {
	const wide = "dcbc9f23c59a02fc6d08c88d0581f529f788e86681860168c40c55034c58bdb603ce663defddbb255c3eced7bc53153c886ab4bd676439cfa852b2061d9793f1"
	for _, id := range []math.CurveID{math.BN254, math.BLS12_381_BBS_GURVY, math.FP256BN_AMCL} {
		c := math.Curves[id]
		x, ok := new(big.Int).SetString(wide, 16)
		require.True(t, ok)
		x.Mod(x, c.GroupOrder.BigInt())
		assert.True(t, c.NewZrFromBigInt(x).Equals(hashsuite.SHA3_256().HashToZr(c, []byte("USD"))), "curve %d", id)
	}
}

func TestSHA3DiffersAndIsDeterministic(t *testing.T) {
	c := math.Curves[math.BN254]
	a := hashsuite.SHA3_256().HashToZr(c, []byte("x"))
	assert.True(t, a.Equals(hashsuite.SHA3_256().HashToZr(c, []byte("x"))))
	assert.False(t, a.Equals(hashsuite.SHA2_256().HashToZr(c, []byte("x"))))
	assert.False(t, a.Equals(hashsuite.SHA3_256().HashToZr(c, []byte("y"))))
}

func TestFromID(t *testing.T) {
	s, err := hashsuite.FromID(pp.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(t, err)
	assert.Equal(t, pp.HashID_HASH_ID_SHA2_256, s.ID())
	s, err = hashsuite.FromID(pp.HashID_HASH_ID_SHA3_256)
	require.NoError(t, err)
	assert.Equal(t, pp.HashID_HASH_ID_SHA3_256, s.ID())
	_, err = hashsuite.FromID(pp.HashID(99))
	require.Error(t, err)
}

func TestOrDefault(t *testing.T) {
	require.Equal(t, pp.HashID_HASH_ID_SHA2_256, hashsuite.OrDefault(nil).ID())
	require.Equal(t, pp.HashID_HASH_ID_SHA3_256, hashsuite.OrDefault(hashsuite.SHA3_256()).ID())
}

func TestCanonical(t *testing.T) {
	assert.Equal(t, pp.HashID_HASH_ID_UNSPECIFIED, hashsuite.Canonical(pp.HashID_HASH_ID_UNSPECIFIED))
	assert.Equal(t, pp.HashID_HASH_ID_UNSPECIFIED, hashsuite.Canonical(pp.HashID_HASH_ID_SHA2_256))
	assert.Equal(t, pp.HashID_HASH_ID_SHA3_256, hashsuite.Canonical(pp.HashID_HASH_ID_SHA3_256))
	// an unknown ID passes through, so FromID can still reject it
	assert.Equal(t, pp.HashID(99), hashsuite.Canonical(pp.HashID(99)))
}
