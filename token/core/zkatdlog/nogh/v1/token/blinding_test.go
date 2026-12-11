/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"crypto/rand"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/hashsuite"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/utils"
	actions2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/actions"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/LFDT-Panurus/panurus/token/services/tokens/core/comm"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTokensWithWitness_HashedBlinding(t *testing.T) {
	for name, curve := range map[string]math.CurveID{"BN254": math.BN254, "BLS12_381_BBS_GURVY": math.BLS12_381_BBS_GURVY} {
		t.Run(name, func(t *testing.T) {
			pp := newFormatsTestPP(t, 64, "pq")
			pp.Curve = curve
			c := math.Curves[curve]
			for i := range pp.PedersenGenerators {
				pp.PedersenGenerators[i] = c.HashToG1([]byte{byte(i), 'p', 'q'})
			}
			coms, metas, err := GetTokensWithWitness([]uint64{10, 20}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_UNSPECIFIED)
			require.NoError(t, err)

			for i, m := range metas {
				require.NotNil(t, m.Randomness)
				y, err := deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", m.Value, m.Randomness)
				require.NoError(t, err)
				assert.True(t, y.Equals(m.BlindingFactor))

				tok := &Token{Owner: []byte("o"), Data: coms[i]}
				_, err = tok.ToClear(m, pp)
				require.NoError(t, err)
			}
			// fresh randomness each time
			assert.False(t, metas[0].Randomness.Equals(metas[1].Randomness))

			// tampered randomness yields a different y and an invalid opening
			tampered := metas[0].Clone()
			tampered.Randomness = c.NewZrFromInt(7)
			tampered.BlindingFactor, err = deriveBlindingFactor(hashsuite.SHA2_256(), c, tampered.Type, tampered.Value, tampered.Randomness)
			require.NoError(t, err)
			_, err = (&Token{Data: coms[0]}).ToClear(tampered, pp)
			require.ErrorIs(t, err, ErrTokenMismatch)
		})
	}
}

func TestMetadataSerialization_HashedBlinding(t *testing.T) {
	pp := newFormatsTestPP(t, 64, "pq")
	c := math.Curves[math.BN254]
	_, metas, err := GetTokensWithWitness([]uint64{10}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(t, err)
	m := metas[0]
	m.Issuer = []byte("issuer")

	raw, err := m.Serialize()
	require.NoError(t, err)
	typed, err := tokens.UnmarshalTypedToken(raw)
	require.NoError(t, err)
	assert.Equal(t, comm.Type, typed.Type)

	// the wire field carries r, not y, and the mode says so
	assert.Equal(t, actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED, mustMetadataProto(t, typed.Token).BlindingFactorMode)
	wire := &actions2.TokenMetadata{}
	require.NoError(t, proto.Unmarshal(typed.Token, wire))
	wireBF, err := utils.FromZrProto(wire.BlindingFactor, math.BN254)
	require.NoError(t, err)
	assert.True(t, wireBF.Equals(m.Randomness))
	assert.False(t, wireBF.Equals(m.BlindingFactor))

	got := &Metadata{}
	require.NoError(t, got.Deserialize(raw, math.BN254))
	assert.True(t, got.Randomness.Equals(m.Randomness))
	assert.True(t, got.BlindingFactor.Equals(m.BlindingFactor))
	assert.True(t, got.Value.Equals(m.Value))
	assert.Equal(t, m.Type, got.Type)
	assert.Equal(t, m.Issuer, got.Issuer)
	cloned := got.Clone()
	assert.True(t, got.Randomness.Equals(cloned.Randomness))
	assert.NotSame(t, got.Randomness, cloned.Randomness)
}

func TestMetadataSerialization_Legacy(t *testing.T) {
	c := math.Curves[math.BN254]
	m := &Metadata{Type: "COIN", Value: c.NewZrFromInt(5), BlindingFactor: c.NewZrFromInt(9)}
	raw, err := m.Serialize()
	require.NoError(t, err)
	typed, err := tokens.UnmarshalTypedToken(raw)
	require.NoError(t, err)
	assert.Equal(t, comm.Type, typed.Type)
	assert.Equal(t, actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_DIRECT, mustMetadataProto(t, typed.Token).BlindingFactorMode)

	got := &Metadata{Randomness: c.NewZrFromInt(1)}
	require.NoError(t, got.Deserialize(raw, math.BN254))
	assert.Nil(t, got.Randomness)
	assert.True(t, got.BlindingFactor.Equals(m.BlindingFactor))

	bad, err := tokens.WrapWithType(9, typed.Token)
	require.NoError(t, err)
	require.Error(t, (&Metadata{}).Deserialize(bad, math.BN254))
}

// TestTokenBytesIndependentOfCommitmentType pins that the ledger token does not carry the commitment type.
func TestTokenBytesIndependentOfCommitmentType(t *testing.T) {
	c := math.Curves[math.BN254]
	raw, err := (&Token{Owner: []byte("o"), Data: c.GenG1}).Serialize()
	require.NoError(t, err)
	typed, err := tokens.UnmarshalTypedToken(raw)
	require.NoError(t, err)
	assert.Equal(t, comm.Type, typed.Type)
}

func mustMetadataProto(t *testing.T, raw []byte) *actions2.TokenMetadata {
	t.Helper()
	m := &actions2.TokenMetadata{}
	require.NoError(t, proto.Unmarshal(raw, m))

	return m
}

func TestMetadataDeserialize_MissingBlindingFactor(t *testing.T) {
	c := math.Curves[math.BN254]
	value, err := utils.ToProtoZr(c.NewZrFromInt(1))
	require.NoError(t, err)
	for _, mode := range []actions2.BlindingFactorMode{
		actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_DIRECT,
		actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED,
	} {
		raw, err := proto.Marshal(&actions2.TokenMetadata{Type: "COIN", Value: value, BlindingFactorMode: mode})
		require.NoError(t, err)
		typed, err := comm.WrapTokenWithType(raw)
		require.NoError(t, err)
		require.NotPanics(t, func() { err = (&Metadata{}).Deserialize(typed, math.BN254) })
		require.ErrorIs(t, err, ErrEmptyBlindingFactor)
	}
}

func TestMetadataDeserialize_MissingValue(t *testing.T) {
	c := math.Curves[math.BN254]
	bf, err := utils.ToProtoZr(c.NewZrFromInt(2))
	require.NoError(t, err)
	for _, mode := range []actions2.BlindingFactorMode{
		actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_DIRECT,
		actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED,
	} {
		raw, err := proto.Marshal(&actions2.TokenMetadata{Type: "COIN", BlindingFactor: bf, BlindingFactorMode: mode})
		require.NoError(t, err)
		typed, err := comm.WrapTokenWithType(raw)
		require.NoError(t, err)
		require.NotPanics(t, func() { err = (&Metadata{}).Deserialize(typed, math.BN254) })
		require.ErrorIs(t, err, ErrEmptyValue)
	}
}

// TestMetadataDeserialize_LeavesMetadataOnError pins that a failed Deserialize does not change m.
func TestMetadataDeserialize_LeavesMetadataOnError(t *testing.T) {
	c := math.Curves[math.BN254]
	value, err := utils.ToProtoZr(c.NewZrFromInt(1))
	require.NoError(t, err)
	raw, err := proto.Marshal(&actions2.TokenMetadata{Type: "COIN", Value: value})
	require.NoError(t, err)
	typed, err := comm.WrapTokenWithType(raw)
	require.NoError(t, err)

	m := &Metadata{Type: "EUR", Value: c.NewZrFromInt(5), BlindingFactor: c.NewZrFromInt(6)}
	require.Error(t, m.Deserialize(typed, math.BN254))
	assert.Equal(t, "EUR", string(m.Type))
	assert.True(t, m.Value.Equals(c.NewZrFromInt(5)))
	assert.True(t, m.BlindingFactor.Equals(c.NewZrFromInt(6)))
}

// TestMetadataDeserialize_RejectsOtherCurve pins that the wire scalars must be on the passed curve.
func TestMetadataDeserialize_RejectsOtherCurve(t *testing.T) {
	bn := math.Curves[math.BN254]
	bls := math.Curves[math.BLS12_381_BBS_GURVY]
	value, err := utils.ToProtoZr(bn.NewZrFromInt(1))
	require.NoError(t, err)
	foreign, err := utils.ToProtoZr(bls.NewZrFromInt(2))
	require.NoError(t, err)
	raw, err := proto.Marshal(&actions2.TokenMetadata{
		Type: "COIN", Value: value, BlindingFactor: foreign,
		BlindingFactorMode: actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED,
	})
	require.NoError(t, err)
	typed, err := comm.WrapTokenWithType(raw)
	require.NoError(t, err)
	require.Error(t, (&Metadata{}).Deserialize(typed, math.BN254))
}

// TestMetadataDeserialize_Mode pins that an absent mode means direct (existing metadata),
// and that an unknown mode is rejected rather than read as direct.
func TestMetadataDeserialize_Mode(t *testing.T) {
	c := math.Curves[math.BN254]
	value, err := utils.ToProtoZr(c.NewZrFromInt(1))
	require.NoError(t, err)
	bf, err := utils.ToProtoZr(c.NewZrFromInt(2))
	require.NoError(t, err)
	wrap := func(mode actions2.BlindingFactorMode) []byte {
		raw, err := proto.Marshal(&actions2.TokenMetadata{Type: "COIN", Value: value, BlindingFactor: bf, BlindingFactorMode: mode})
		require.NoError(t, err)
		typed, err := comm.WrapTokenWithType(raw)
		require.NoError(t, err)

		return typed
	}

	// absent field: metadata created before the mode existed
	oldRaw, err := proto.Marshal(&actions2.TokenMetadata{Type: "COIN", Value: value, BlindingFactor: bf})
	require.NoError(t, err)
	oldTyped, err := comm.WrapTokenWithType(oldRaw)
	require.NoError(t, err)
	m := &Metadata{}
	require.NoError(t, m.Deserialize(oldTyped, math.BN254))
	assert.Nil(t, m.Randomness)
	assert.True(t, m.BlindingFactor.Equals(c.NewZrFromInt(2)))

	m = &Metadata{}
	require.NoError(t, m.Deserialize(wrap(actions2.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED), math.BN254))
	assert.True(t, m.Randomness.Equals(c.NewZrFromInt(2)))
	assert.False(t, m.BlindingFactor.Equals(c.NewZrFromInt(2)))

	require.Error(t, (&Metadata{}).Deserialize(wrap(actions2.BlindingFactorMode(7)), math.BN254))
}

func TestDeriveBlindingFactor(t *testing.T) {
	c := math.Curves[math.BN254]
	v, r := c.NewZrFromInt(10), c.NewZrFromInt(99)
	y, err := deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", v, r)
	require.NoError(t, err)
	y2, err := deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", v, r)
	require.NoError(t, err)
	assert.True(t, y.Equals(y2))

	for name, f := range map[string]func() (*math.Zr, error){
		"type": func() (*math.Zr, error) { return deriveBlindingFactor(hashsuite.SHA2_256(), c, "EUR", v, r) },
		"value": func() (*math.Zr, error) {
			return deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", c.NewZrFromInt(11), r)
		},
		"r": func() (*math.Zr, error) {
			return deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", v, c.NewZrFromInt(100))
		},
	} {
		other, err := f()
		require.NoError(t, err)
		assert.False(t, y.Equals(other), name)
	}
	_, err = deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", nil, r)
	require.Error(t, err)
	_, err = deriveBlindingFactor(hashsuite.SHA2_256(), c, "COIN", v, nil)
	require.Error(t, err)
	_, err = deriveBlindingFactor(hashsuite.SHA2_256(), nil, "COIN", v, r)
	require.Error(t, err)
}

// TestDLogAttackFails shows the attack of the paper: with the discrete log d of Q = P1^d, a free
// blinding factor y' = y + (x - x')/d opens a commitment to another value.
// In hashed mode, the forged y' cannot be sent, and an attacker-chosen r derives a y that does not open.
func TestDLogAttackFails(t *testing.T) {
	c := math.Curves[math.BN254]
	pp := newFormatsTestPP(t, 64, "attack")
	d := c.NewRandomZr(rand.Reader)
	p0, p1 := c.GenG1.Mul(c.NewRandomZr(rand.Reader)), c.GenG1.Mul(c.NewRandomZr(rand.Reader))
	pp.PedersenGenerators = []*math.G1{p0, p1, p1.Mul(d)}

	coms, metas, err := GetTokensWithWitness([]uint64{100}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(t, err)
	tok := &Token{Owner: []byte("o"), Data: coms[0]}
	x, xp := metas[0].Value, c.NewZrFromInt(1000)
	dinv := d.Copy()
	dinv.InvModP(c.GroupOrder)
	yp := c.ModAdd(metas[0].BlindingFactor, c.ModMul(dinv, c.ModSub(x, xp, c.GroupOrder), c.GroupOrder), c.GroupOrder)

	// with a free blinding factor (DIRECT), the forgery opens the commitment to x'
	forged := &Metadata{Type: "COIN", Value: xp, BlindingFactor: yp}
	_, err = tok.ToClear(forged, pp)
	require.NoError(t, err, "the free-y forgery is a valid plain Pedersen opening")

	// in HASHED mode, the forged y' cannot be paired with any r on the wire
	forged.Randomness = metas[0].Randomness
	_, err = forged.Serialize()
	require.Error(t, err)

	// an attacker-chosen r for x' derives a y that does not open the commitment
	attempt := &Metadata{Type: "COIN", Value: xp, Randomness: c.NewRandomZr(rand.Reader)}
	attempt.BlindingFactor, err = deriveBlindingFactor(hashsuite.SHA2_256(), c, attempt.Type, attempt.Value, attempt.Randomness)
	require.NoError(t, err)
	raw, err := attempt.Serialize()
	require.NoError(t, err)
	got := &Metadata{}
	require.NoError(t, got.Deserialize(raw, math.BN254))
	_, err = tok.ToClear(got, pp)
	require.ErrorIs(t, err, ErrTokenMismatch)
}

// TestMetadataSerialize_RejectsInconsistentHashed pins that Serialize refuses hashed metadata
// whose blinding factor is not H(type, value, randomness), since the reader could not open it.
func TestMetadataSerialize_RejectsInconsistentHashed(t *testing.T) {
	pp := newFormatsTestPP(t, 64, "pq")
	c := math.Curves[math.BN254]
	_, metas, err := GetTokensWithWitness([]uint64{10}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(t, err)
	_, err = metas[0].Serialize()
	require.NoError(t, err)

	for name, mutate := range map[string]func(m *Metadata){
		"type":           func(m *Metadata) { m.Type = "EUR" },
		"value":          func(m *Metadata) { m.Value = c.NewZrFromInt(11) },
		"blindingFactor": func(m *Metadata) { m.BlindingFactor = c.NewZrFromInt(3) },
		"randomness":     func(m *Metadata) { m.Randomness = c.NewZrFromInt(3) },
		"nilBF":          func(m *Metadata) { m.BlindingFactor = nil },
		"nilValue":       func(m *Metadata) { m.Value = nil },
		"otherCurve": func(m *Metadata) {
			m.Randomness = math.Curves[math.BLS12_381_BBS_GURVY].NewZrFromInt(3)
		},
		"otherCurveBF": func(m *Metadata) {
			m.BlindingFactor = math.Curves[math.BLS12_381_BBS_GURVY].NewZrFromInt(3)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := metas[0].Clone()
			mutate(m)
			_, err := m.Serialize()
			require.Error(t, err)
		})
	}
}

func FuzzMetadataDeserialize(f *testing.F) {
	c := math.Curves[math.BN254]
	pp := newFormatsTestPP(f, 64, "fuzz")
	_, metas, err := GetTokensWithWitness([]uint64{1}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(f, err)
	good, err := metas[0].Serialize()
	require.NoError(f, err)
	legacy, err := (&Metadata{Type: "COIN", Value: c.NewZrFromInt(1), BlindingFactor: c.NewZrFromInt(2)}).Serialize()
	require.NoError(f, err)
	_, metasSHA3, err := GetTokensWithWitness([]uint64{1}, "COIN", pp.PedersenGenerators, c, ppproto.HashID_HASH_ID_SHA3_256)
	require.NoError(f, err)
	goodSHA3, err := metasSHA3[0].Serialize()
	require.NoError(f, err)
	f.Add(good)
	f.Add(goodSHA3)
	f.Add(legacy)
	f.Add([]byte{})
	f.Add(good[:len(good)/2])
	f.Fuzz(func(t *testing.T, b []byte) {
		m := &Metadata{}
		if err := m.Deserialize(b, math.BN254); err != nil {
			return
		}
		// a decoded metadata must survive a round trip unchanged
		raw, err := m.Serialize()
		require.NoError(t, err)
		got := &Metadata{}
		require.NoError(t, got.Deserialize(raw, math.BN254))
		require.Equal(t, m.Type, got.Type)
		require.Equal(t, m.Issuer, got.Issuer)
		requireZrEqual(t, m.Value, got.Value)
		requireZrEqual(t, m.BlindingFactor, got.BlindingFactor)
		requireZrEqual(t, m.Randomness, got.Randomness)
		require.Equal(t, m.HashID, got.HashID)
	})
}

// requireZrEqual asserts that a and b are both nil, or that they are equal.
func requireZrEqual(t *testing.T, a, b *math.Zr) {
	t.Helper()
	if a == nil || b == nil {
		require.Nil(t, a)
		require.Nil(t, b)

		return
	}
	require.True(t, a.Equals(b))
}
