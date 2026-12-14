/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"errors"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
)

type fakeScannedTx struct{ code peer.TxValidationCode }

func (fakeScannedTx) TxID() string            { return "tx" }
func (fakeScannedTx) Results() []byte         { return nil }
func (f fakeScannedTx) ValidationCode() int32 { return int32(f.code) }

var errInspected = errors.New("rwset inspected")

type countingInspector struct{ calls int }

func (c *countingInspector) InspectRWSet(context.Context, []byte, ...driver.Namespace) (*fabric.RWSet, error) {
	c.calls++

	return nil, errInspected
}

// The fallback block scan skips transactions Fabric found invalid.
func TestScanTxSkipsInvalidTransactions(t *testing.T) {
	t.Run("VALID is inspected", func(t *testing.T) {
		v := &countingInspector{}
		remainingByNS := map[driver.Namespace]collections.Set[driver.PKey]{"ns": collections.NewSet[driver.PKey]("k")}
		done, err := scanTx(t.Context(), v, fakeScannedTx{peer.TxValidationCode_VALID}, remainingByNS, make(chan []KeyInfo, 1))
		require.NoError(t, err)
		require.False(t, done)
		require.Equal(t, 1, v.calls)
	})

	for code := range peer.TxValidationCode_name {
		if peer.TxValidationCode(code) == peer.TxValidationCode_VALID {
			continue
		}
		t.Run(peer.TxValidationCode(code).String(), func(t *testing.T) {
			v := &countingInspector{}
			ch := make(chan []KeyInfo, 1)
			remainingByNS := map[driver.Namespace]collections.Set[driver.PKey]{"ns": collections.NewSet[driver.PKey]("k")}
			done, err := scanTx(t.Context(), v, fakeScannedTx{peer.TxValidationCode(code)}, remainingByNS, ch)
			require.NoError(t, err)
			require.False(t, done, "keep scanning")
			require.Zero(t, v.calls, "writes of an invalid transaction are never read")
			require.Empty(t, ch)
		})
	}
}
