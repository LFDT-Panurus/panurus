/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package hashsuite_test

import (
	"testing"

	math "github.com/IBM/mathlib"
	pp "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSHA2MatchesMathlib(t *testing.T) {
	for _, id := range []math.CurveID{math.BN254, math.BLS12_381_BBS_GURVY, math.FP256BN_AMCL} {
		c := math.Curves[id]
		for _, in := range [][]byte{nil, {}, []byte("USD"), make([]byte, 1000)} {
			assert.True(t, c.HashToZr(in).Equals(hashsuite.SHA2_256().HashToZr(c, in)))
		}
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
