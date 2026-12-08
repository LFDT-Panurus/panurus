/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"testing"

	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
)

// FuzzMapTxData feeds attacker-ordered transaction bytes to MapTxData. It must never panic, and a
// transaction that is not VALID is skipped whatever its bytes.
func FuzzMapTxData(f *testing.F) {
	m, setupKey := newSetupMapper(f)
	valid := unendorsedEnvelope(f, "tx1", "tns", setupKey, []byte("pp"))
	for _, tx := range [][]byte{
		valid,
		{},
		valid[:len(valid)/2],
		envelopeWithData(f, "tx0", []byte("not a transaction")),
		envelopeWithResults(f, "tx0", "tns", []byte("not an rwset")),
	} {
		f.Add(tx, byte(peer.TxValidationCode_VALID))
		f.Add(tx, byte(peer.TxValidationCode_BAD_PAYLOAD))
	}

	f.Fuzz(func(t *testing.T, tx []byte, code byte) {
		infos, err := m.MapTxData(context.Background(), tx, filterMD(peer.TxValidationCode(code)), 1, 0)
		if peer.TxValidationCode(code) != peer.TxValidationCode_VALID {
			require.NoError(t, err)
			require.Empty(t, infos)
		}
	})
}
