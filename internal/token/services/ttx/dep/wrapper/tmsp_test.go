/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenManagementService_SetTokenManagementService(t *testing.T) {
	svc := &TokenManagementService{ManagementService: &token.ManagementService{}}

	err := svc.SetTokenManagementService(nil)
	require.ErrorIs(t, err, ttx.ErrInvalidInput)

	req := &token.Request{}
	require.NoError(t, svc.SetTokenManagementService(req))

	nilInner := &TokenManagementService{}
	err = nilInner.SetTokenManagementService(req)
	require.ErrorContains(t, err, "token management service cannot be nil")
}

func TestTokenManagementServiceProvider_NilGuard(t *testing.T) {
	got, err := NewTokenManagementServiceProvider(nil).TokenManagementService()
	require.ErrorContains(t, err, "token management service provider cannot be nil")
	assert.Nil(t, got)
}

func TestAuditServiceProvider_NilGuard(t *testing.T) {
	svc, store, err := NewAuditServiceProvider(nil, nil, nil).AuditorService(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"})
	require.ErrorContains(t, err, "audit service provider dependencies cannot be nil")
	assert.Nil(t, svc)
	assert.Nil(t, store)
}

func TestNetworkProvider_NilGuard(t *testing.T) {
	got, err := NewNetworkProvider(nil).GetNetwork("n", "c")
	require.ErrorContains(t, err, "network provider cannot be nil")
	assert.Nil(t, got)
}

func TestStorageProvider_NilGuard(t *testing.T) {
	sp := NewStorageProvider(nil)
	got, err := sp.GetStorage(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"})
	require.ErrorContains(t, err, "service manager cannot be nil")
	assert.Nil(t, got)

	err = sp.CacheRequest(t.Context(), token.TMSID{}, nil)
	require.ErrorContains(t, err, "service manager cannot be nil")
}

func TestNetworkIdentityProvider_NilGuard(t *testing.T) {
	nip := NewNetworkIdentityProvider(nil, nil)
	assert.Nil(t, nip.DefaultIdentity())

	signer, err := nip.GetSigner(nil)
	require.ErrorContains(t, err, "signature service cannot be nil")
	assert.Nil(t, signer)
}
