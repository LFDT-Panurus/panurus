/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/require"
)

func TestMergeTokenRequest_RejectsProtocolVersionMismatch(t *testing.T) {
	t.Parallel()

	action := &driver.TypedAction{
		Type: request.ActionType_ACTION_TYPE_TRANSFER,
		Raw:  []byte("transfer-action"),
	}

	makeTx := func(version uint32, actions []*driver.TypedAction) *Transaction {
		return &Transaction{
			Payload: &Payload{
				TokenRequest: &token.Request{
					Anchor: "tx-1",
					Actions: &driver.TokenRequest{
						Version: version,
						Actions: actions,
					},
					Metadata: &driver.TokenRequestMetadata{},
				},
			},
		}
	}

	t.Run("rejects V2 to V1 downgrade on non-empty request", func(t *testing.T) {
		t.Parallel()
		tx := makeTx(driver.ProtocolV2, []*driver.TypedAction{action})
		incoming := makeTx(driver.ProtocolV1, []*driver.TypedAction{action, action}).TokenRequest
		err := tx.mergeTokenRequest(incoming)
		require.Error(t, err)
		require.Contains(t, err.Error(), "protocol version")
	})

	t.Run("rejects V2 to V1 downgrade on empty request", func(t *testing.T) {
		t.Parallel()
		tx := makeTx(driver.ProtocolV2, nil)
		incoming := makeTx(driver.ProtocolV1, []*driver.TypedAction{action}).TokenRequest
		err := tx.mergeTokenRequest(incoming)
		require.Error(t, err)
		require.Contains(t, err.Error(), "protocol version")
	})

	t.Run("rejects V1 to V2 upgrade mismatch", func(t *testing.T) {
		t.Parallel()
		tx := makeTx(driver.ProtocolV1, []*driver.TypedAction{action})
		incoming := makeTx(driver.ProtocolV2, []*driver.TypedAction{action, action}).TokenRequest
		err := tx.mergeTokenRequest(incoming)
		require.Error(t, err)
		require.Contains(t, err.Error(), "protocol version")
	})

	t.Run("allows default 0 and explicit V2", func(t *testing.T) {
		t.Parallel()
		tx := makeTx(0, []*driver.TypedAction{action})
		incoming := makeTx(driver.ProtocolV2, []*driver.TypedAction{action, action}).TokenRequest
		require.NoError(t, tx.mergeTokenRequest(incoming))
		require.Equal(t, uint32(driver.ProtocolV2), tx.TokenRequest.Actions.Version)
	})
}
