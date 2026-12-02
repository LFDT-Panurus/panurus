/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
)

// TestIdentityMethodsMatchFSC pins token.Identity's methods to view.Identity's.
// token.Identity is no longer an alias, so the two are separate implementations of
// the same format - and UniqueID/Hash end up in stored keys, so a drift between them
// would be a silent data incompatibility. The three token API packages cannot import
// FSC (see docs/tokenapi.md), so this lives in ttx, which sits on both sides.
func TestIdentityMethodsMatchFSC(t *testing.T) {
	for _, raw := range [][]byte{nil, {}, []byte("a"), []byte("alice"), make([]byte, 1024)} {
		tokenID, viewID := token.Identity(raw), view.Identity(raw)
		assert.Equal(t, viewID.UniqueID(), tokenID.UniqueID(), "UniqueID drifted for %q", raw)
		assert.Equal(t, viewID.Hash(), tokenID.Hash(), "Hash drifted for %q", raw)
		assert.Equal(t, viewID.String(), tokenID.String(), "String drifted for %q", raw)
		assert.Equal(t, viewID.IsNone(), tokenID.IsNone(), "IsNone drifted for %q", raw)
		assert.Equal(t, viewID.Bytes(), tokenID.Bytes(), "Bytes drifted for %q", raw)
		for _, other := range [][]byte{raw, nil, {}, []byte("other"), append([]byte{}, append(raw, 'x')...)} {
			assert.Equal(t, viewID.Equal(view.Identity(other)), tokenID.Equal(token.Identity(other)),
				"Equal drifted for %q against %q", raw, other)
		}
	}
}
