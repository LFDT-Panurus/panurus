/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"encoding/binary"

	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/crypto"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
)

// setupAuthorizationLabel domain-separates the message an issuer signs to authorize a
// public-parameters update from every other message the same key signs.
const setupAuthorizationLabel = "panurus/evm/setup-authorization/v1"

// SetupAuthorizationMessage returns the message a current issuer signs to authorize replacing
// currentRaw with newRaw on the TokenState named by domain:
//
//	label || domainSeparator || currentVersion (8 bytes, big endian) || SHA-256(currentRaw) || SHA-256(newRaw)
//
// Binding the domain stops replay on another chain or TokenState. Binding the current parameters and
// their version stops replay once they have changed, including a return to the same bytes (A to B to
// A): the version only grows. currentRaw is the chain's parameters, so it is never empty for a
// re-setup.
func SetupAuthorizationMessage(domain eip712.Domain, currentVersion uint64, currentRaw, newRaw []byte) []byte {
	sep := domain.Separator()
	current := crypto.SHA256(currentRaw)
	next := crypto.SHA256(newRaw)

	msg := make([]byte, 0, len(setupAuthorizationLabel)+len(sep)+8+len(current)+len(next))
	msg = append(msg, setupAuthorizationLabel...)
	msg = append(msg, sep[:]...)
	msg = binary.BigEndian.AppendUint64(msg, currentVersion)
	msg = append(msg, current...)
	msg = append(msg, next...)

	return msg
}
