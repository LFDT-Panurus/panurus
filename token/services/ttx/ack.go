/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"crypto/sha256"
	"encoding/binary"
	"math"

	"github.com/LFDT-Panurus/panurus/token"
)

// ackDomain separates the acknowledgement signature from every other signature the node
// identity makes. The node identity also authenticates commands of the FSC remote view API,
// which are signed over raw protobuf bytes. An ack over peer-chosen bytes would be a valid
// command signature. See docs/services/ttx/ttx_responder_security.md.
const ackDomain = "panurus/ttx/ack/v1"

// ackMessage returns the bytes that a node signs to acknowledge the receipt of raw,
// the transaction txID of the token management service tmsID:
// SHA-256(ackDomain || tmsID || txID || SHA-256(raw)), each variable field length-prefixed.
// The result is 32 bytes that the peer cannot choose, so the peer cannot make them parse
// as another protocol's message. The ack is also bound to one TMS and one transaction.
func ackMessage(tmsID token.TMSID, txID string, raw []byte) []byte {
	h := sha256.New()
	h.Write([]byte(ackDomain))
	for _, f := range []string{tmsID.Network, tmsID.Channel, tmsID.Namespace, txID} {
		if len(f) > math.MaxUint32 {
			panic("ackMessage field length exceeds uint32")
		}
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(f))) //nolint:gosec // length is bounded by math.MaxUint32 above
		h.Write(l[:])
		h.Write([]byte(f))
	}
	rh := sha256.Sum256(raw)
	h.Write(rh[:])

	return h.Sum(nil)
}
