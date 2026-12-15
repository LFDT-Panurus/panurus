/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/stretchr/testify/assert"
)

func TestAckMessage(t *testing.T) {
	raw := []byte("transaction bytes")
	tms := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}
	const txID = "tx-1"

	t.Run("is deterministic", func(t *testing.T) {
		// Signer and verifier run on different nodes: equal inputs must give equal bytes.
		assert.Equal(t, ackMessage(tms, txID, raw), ackMessage(tms, txID, append([]byte(nil), raw...)))
	})
	t.Run("is a fixed-size digest, whatever the input", func(t *testing.T) {
		for _, in := range [][]byte{nil, {}, raw, make([]byte, 1<<16)} {
			assert.Len(t, ackMessage(tms, txID, in), sha256.Size)
		}
	})
	t.Run("never equals the peer's bytes", func(t *testing.T) {
		assert.NotEqual(t, raw, ackMessage(tms, txID, raw))
	})
	t.Run("is domain separated", func(t *testing.T) {
		plain := sha256.Sum256(raw)
		assert.NotEqual(t, plain[:], ackMessage(tms, txID, raw), "must differ from the bare hash of the input")
	})
	t.Run("binds every input byte", func(t *testing.T) {
		assert.NotEqual(t, ackMessage(tms, txID, []byte("a")), ackMessage(tms, txID, []byte("b")))
		assert.NotEqual(t, ackMessage(tms, txID, nil), ackMessage(tms, txID, []byte{0}))
	})
	t.Run("binds the tms and the transaction id", func(t *testing.T) {
		base := ackMessage(tms, txID, raw)
		assert.NotEqual(t, base, ackMessage(token.TMSID{Network: "other", Channel: "ch", Namespace: "ns"}, txID, raw))
		assert.NotEqual(t, base, ackMessage(token.TMSID{Network: "net", Channel: "other", Namespace: "ns"}, txID, raw))
		assert.NotEqual(t, base, ackMessage(token.TMSID{Network: "net", Channel: "ch", Namespace: "other"}, txID, raw))
		assert.NotEqual(t, base, ackMessage(tms, "tx-2", raw))
	})
	t.Run("does not confuse field boundaries", func(t *testing.T) {
		a := ackMessage(token.TMSID{Network: "ab", Channel: "c", Namespace: "ns"}, txID, raw)
		b := ackMessage(token.TMSID{Network: "a", Channel: "bc", Namespace: "ns"}, txID, raw)
		assert.NotEqual(t, a, b)
	})
	t.Run("matches the known-answer vector", func(t *testing.T) {
		// Pins the wire format. A change breaks interop.
		assert.Equal(t, "b1f04564ec4d657ab09eceb76d2145ccf2614070689b5d290d425d2a37070e1b", hex.EncodeToString(ackMessage(tms, txID, raw)))
	})
}
