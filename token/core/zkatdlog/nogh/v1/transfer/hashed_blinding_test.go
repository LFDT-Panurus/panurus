/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTransferLegacyInputsProducesHashedBlindingOutputs spends legacy (DIRECT) inputs, whose
// blinding factors are free, and checks that each output is sent in HASHED mode, and that
// the recipient derives a blinding factor that opens the output commitment.
func TestTransferLegacyInputsProducesHashedBlindingOutputs(t *testing.T) {
	pp, err := setupWithProofType(TestBits, TestCurve, rp.RangeProofType)
	require.NoError(t, err)
	env, err := newSenderEnvWithProofType(pp, 2, 2, rp.RangeProofType)
	require.NoError(t, err)

	action, metas, err := env.sender.GenerateZKTransfer(t.Context(), env.outvalues, env.owners)
	require.NoError(t, err)
	require.Len(t, metas, 2)
	require.Len(t, action.Outputs, 2)
	for i, m := range metas {
		require.NotNil(t, m.Randomness, "outputs must carry randomness")
		raw, err := m.Serialize()
		require.NoError(t, err)

		typed, err := tokens.UnmarshalTypedToken(raw)
		require.NoError(t, err)
		wire := &actions.TokenMetadata{}
		require.NoError(t, proto.Unmarshal(typed.Token, wire))
		assert.Equal(t, actions.BlindingFactorMode_BLINDING_FACTOR_MODE_HASHED, wire.BlindingFactorMode)

		// the recipient derives y from r, and it opens the output
		got := &token.Metadata{}
		require.NoError(t, got.Deserialize(raw, pp.Curve))
		assert.True(t, got.Randomness.Equals(m.Randomness))
		assert.True(t, got.BlindingFactor.Equals(m.BlindingFactor))
		_, err = action.Outputs[i].ToClear(got, pp)
		require.NoError(t, err)
	}
}
