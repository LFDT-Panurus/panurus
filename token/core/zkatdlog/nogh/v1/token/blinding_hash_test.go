/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"crypto/sha256"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/hashsuite"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/internal/protos-go/utils"
	actions2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/actions"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	zkhashsuite "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/LFDT-Panurus/panurus/token/services/tokens/core/comm"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// legacyDerive is the derivation as it was before the hash was configurable.
func legacyDerive(c *math.Curve, tokenType string, value, r *math.Zr) *math.Zr {
	h := make([]byte, 0, 2*sha256.Size)
	for i := range byte(2) {
		d := sha256.New()
		_, _ = d.Write([]byte{i})
		writeField(d, []byte(blindingDomain))
		writeField(d, []byte(tokenType))
		writeField(d, value.Bytes())
		writeField(d, r.Bytes())
		h = d.Sum(h)
	}

	return c.NewZrFromBytes(h)
}

func TestDeriveBlindingFactor_SHA2MatchesLegacy(t *testing.T) {
	c := math.Curves[math.BN254]
	v, r := c.NewZrFromInt(10), c.NewZrFromInt(99)
	y, err := deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", v, r)
	require.NoError(t, err)
	assert.True(t, y.Equals(legacyDerive(c, "COIN", v, r)))

	y3, err := deriveBlindingFactor(hashsuite.SHA3_256(), c, "COIN", v, r)
	require.NoError(t, err)
	assert.False(t, y3.Equals(y))

	_, err = deriveBlindingFactor(nil, c, "COIN", v, r)
	require.Error(t, err)
}

// The metadata records the hash from the parameters, and a reader derives y with it.
func TestMetadataRecordsHash(t *testing.T) {
	pp := newFormatsTestPP(t, 64, "pq")
	c := math.Curves[math.BN254]
	for _, id := range []ppproto.HashID{ppproto.HashID_HASH_ID_UNSPECIFIED, ppproto.HashID_HASH_ID_SHA2_256, ppproto.HashID_HASH_ID_SHA3_256} {
		coms, metas, err := GetTokensWithWitness([]uint64{10}, "COIN", pp.PedersenGenerators, c, id)
		require.NoError(t, err)
		m := metas[0]
		assert.Equal(t, int32(zkhashsuite.Canonical(id)), m.HashID)

		raw, err := m.Serialize()
		require.NoError(t, err)
		got := &Metadata{}
		require.NoError(t, got.Deserialize(raw, math.BN254))
		assert.Equal(t, int32(zkhashsuite.Canonical(id)), got.HashID)
		assert.True(t, got.BlindingFactor.Equals(m.BlindingFactor))
		_, err = (&Token{Data: coms[0]}).ToClear(got, pp)
		require.NoError(t, err)
		assert.Equal(t, got.HashID, got.Clone().HashID)
	}
}

// Tokens made under SHA2-256 and SHA3-256 both open, whatever the current parameters select.
func TestMetadataMixedHashes(t *testing.T) {
	pp := newFormatsTestPP(t, 64, "pq")
	c := math.Curves[math.BN254]
	comOld, metaOld, err := GetTokensWithWitness([]uint64{5}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(t, err)
	comNew, metaNew, err := GetTokensWithWitness([]uint64{5}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_SHA3_256)
	require.NoError(t, err)
	pp.HashID = ppproto.HashID_HASH_ID_SHA3_256
	for i, mc := range []struct {
		com *math.G1
		m   *Metadata
	}{{comOld[0], metaOld[0]}, {comNew[0], metaNew[0]}} {
		raw, err := mc.m.Serialize()
		require.NoError(t, err, i)
		got := &Metadata{}
		require.NoError(t, got.Deserialize(raw, math.BN254))
		_, err = (&Token{Data: mc.com}).ToClear(got, pp)
		require.NoError(t, err, i)
	}
	assert.NotEqual(t, metaOld[0].HashID, metaNew[0].HashID)
}

func wireMetadata(t *testing.T, m *actions2.TokenMetadata) []byte {
	t.Helper()
	raw, err := proto.Marshal(m)
	require.NoError(t, err)
	wrapped, err := comm.WrapMetadataWithType(raw)
	require.NoError(t, err)

	return wrapped
}

func TestMetadataHashIDOnTheWire(t *testing.T) {
	c := math.Curves[math.BN254]
	value, err := utils.ToProtoZr(c.NewZrFromInt(3))
	require.NoError(t, err)
	bf, err := utils.ToProtoZr(c.NewZrFromInt(4))
	require.NoError(t, err)
	base := func(mode actions2.BlindingFactorMode, id ppproto.HashID) *actions2.TokenMetadata {
		return &actions2.TokenMetadata{Type: "COIN", Value: value, BlindingFactor: bf, BlindingFactorMode: mode, HashId: id}
	}
	hashed, direct := actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED, actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_DIRECT

	// unknown hash ID in hashed mode
	require.Error(t, (&Metadata{}).Deserialize(wireMetadata(t, base(hashed, ppproto.HashID(99))), math.BN254))
	// a hash ID has no meaning in direct mode
	require.Error(t, (&Metadata{}).Deserialize(wireMetadata(t, base(direct, ppproto.HashID_HASH_ID_SHA3_256)), math.BN254))
	// absent hash ID in hashed mode is SHA2-256: metadata written before this field keep their meaning
	m := &Metadata{}
	require.NoError(t, m.Deserialize(wireMetadata(t, base(hashed, ppproto.HashID_HASH_ID_UNSPECIFIED)), math.BN254))
	assert.True(t, m.BlindingFactor.Equals(legacyDerive(c, "COIN", m.Value, m.Randomness)))
	// explicit SHA2-256 reads as the canonical unset value and writes as unset
	require.NoError(t, m.Deserialize(wireMetadata(t, base(hashed, ppproto.HashID_HASH_ID_SHA2_256)), math.BN254))
	assert.Equal(t, int32(ppproto.HashID_HASH_ID_UNSPECIFIED), m.HashID)

	// writer side
	_, metas, err := GetTokensWithWitness([]uint64{1}, "COIN", newFormatsTestPP(t, 64, "pq").PedersenGenerators, c, ppproto.HashID_HASH_ID_SHA3_256)
	require.NoError(t, err)
	raw, err := metas[0].Serialize()
	require.NoError(t, err)
	typed, err := tokens.UnmarshalTypedToken(raw)
	require.NoError(t, err)
	wire := &actions2.TokenMetadata{}
	require.NoError(t, proto.Unmarshal(typed.Token, wire))
	assert.Equal(t, ppproto.HashID_HASH_ID_SHA3_256, wire.HashId)

	bad := metas[0].Clone()
	bad.HashID = 99
	_, err = bad.Serialize()
	require.Error(t, err)
	direct1 := &Metadata{Type: "COIN", Value: c.NewZrFromInt(1), BlindingFactor: c.NewZrFromInt(2), HashID: int32(ppproto.HashID_HASH_ID_SHA3_256)}
	_, err = direct1.Serialize()
	require.Error(t, err)
	// a nonexistent hash ID is refused when the metadata is created
	_, _, err = GetTokensWithWitness([]uint64{1}, "COIN", newFormatsTestPP(t, 64, "pq").PedersenGenerators, c, ppproto.HashID(99))
	require.Error(t, err)
}
