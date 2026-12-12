/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Verifies that with no signer info stored (GetSignerInfo returns nil, nil), GetSKIsFromIdentity
// returns an error rather than silently returning no SKIs. Callers that build keep-lists (such as
// skicleanup) rely on this strictness to distinguish missing rows (via SignerInfoExists) from
// presence-marker rows with nil info, and to reject top-level idemixnym owners without signer info.
func TestSKIProvider_NoSignerInfoErrors(t *testing.T) {
	store := &FakeIdentityStoreService{}
	store.GetSignerInfoReturns(nil, nil)

	skis, err := NewSKIProvider(store).GetSKIsFromIdentity(t.Context(), []byte("counterparty-nym"))
	require.Error(t, err)
	assert.Nil(t, skis)
	assert.Contains(t, err.Error(), "failed to deserialize audit info")
	assert.Equal(t, 1, store.GetSignerInfoCallCount())
}
