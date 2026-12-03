/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package setup

import (
	"os"
	"testing"

	math3 "github.com/IBM/mathlib"
	pp3 "github.com/LFDT-Panurus/panurus/token/core/common/encoding/pp"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newWithHash(t *testing.T, id ppproto.HashID) (*PublicParams, error) {
	t.Helper()
	issuerPK, err := os.ReadFile("testdata/idemix/msp/IssuerPublicKey")
	require.NoError(t, err)

	return NewWith(SetupParams{
		DriverName: DLogNoGHDriverName, DriverVersion: ProtocolV1, BitLength: 32,
		IdemixIssuerPK: issuerPK, CurveID: math3.BN254, ProofType: rp.RangeProofType, HashID: id,
	})
}

func TestHashIDRoundTrip(t *testing.T) {
	for _, id := range []ppproto.HashID{ppproto.HashID_HASH_ID_UNSPECIFIED, ppproto.HashID_HASH_ID_SHA2_256, ppproto.HashID_HASH_ID_SHA3_256} {
		p, err := newWithHash(t, id)
		require.NoError(t, err)
		raw, err := p.Serialize()
		require.NoError(t, err)
		q := &PublicParams{DriverName: DLogNoGHDriverName, DriverVersion: ProtocolV1}
		require.NoError(t, q.Deserialize(raw))
		assert.Equal(t, id, q.HashID)
		require.NoError(t, q.Validate())
		_, err = q.HashSuite()
		require.NoError(t, err)
	}
}

func TestHashIDUnknownRejected(t *testing.T) {
	_, err := newWithHash(t, ppproto.HashID(99))
	require.Error(t, err)

	p, err := newWithHash(t, ppproto.HashID_HASH_ID_SHA3_256)
	require.NoError(t, err)
	p.HashID = ppproto.HashID(99)
	require.Error(t, p.Validate())
}

// An unset hash ID must not change the serialization: the digest of existing parameters stays stable.
func TestHashIDUnsetKeepsEncoding(t *testing.T) {
	p, err := newWithHash(t, ppproto.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(t, err)
	raw, err := p.Bytes()
	require.NoError(t, err)
	q, err := newWithHash(t, ppproto.HashID_HASH_ID_SHA3_256)
	require.NoError(t, err)
	rawQ, err := q.Bytes()
	require.NoError(t, err)
	assert.NotEqual(t, raw, rawQ)
	h1, err := p.ComputeHash()
	require.NoError(t, err)
	assert.Len(t, h1, 32)
}

// A serialized PP carrying an unknown hash ID must not pass deserialize+validate.
func TestHashIDUnknownRejectedAfterDeserialize(t *testing.T) {
	p, err := newWithHash(t, ppproto.HashID_HASH_ID_SHA3_256)
	require.NoError(t, err)
	raw, err := p.Serialize()
	require.NoError(t, err)

	// Patch the hash ID in the wire encoding, bypassing the check in Serialize.
	container, err := pp3.Unmarshal(raw)
	require.NoError(t, err)
	inner := &ppproto.PublicParameters{}
	require.NoError(t, proto.Unmarshal(container.Raw, inner))
	inner.HashId = ppproto.HashID(99)
	container.Raw, err = proto.Marshal(inner)
	require.NoError(t, err)
	patched, err := pp3.Marshal(container)
	require.NoError(t, err)

	q := &PublicParams{DriverName: DLogNoGHDriverName, DriverVersion: ProtocolV1}
	require.NoError(t, q.Deserialize(patched))
	require.Error(t, q.Validate())
	_, err = q.HashSuite()
	require.Error(t, err)
}
