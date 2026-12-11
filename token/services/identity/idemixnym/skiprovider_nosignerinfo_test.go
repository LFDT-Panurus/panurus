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

// Verifies that with no signer info stored (GetSignerInfo returns nil, nil), e.g. a counterparty
// component, GetSKIsFromIdentity returns (nil, nil) so runtime cleanup does not fail and retry.
func TestSKIProvider_NoSignerInfoReturnsNil(t *testing.T) {
	store := &FakeIdentityStoreService{}
	store.GetSignerInfoReturns(nil, nil)

	skis, err := NewSKIProvider(store).GetSKIsFromIdentity(t.Context(), []byte("counterparty-nym"))
	require.NoError(t, err)
	assert.Nil(t, skis)
	assert.Equal(t, 1, store.GetSignerInfoCallCount())
}
