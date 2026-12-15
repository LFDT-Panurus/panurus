/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package dep_test

import (
	"reflect"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type serviceProvider struct {
	service any
	err     error
	lastKey any
}

func (s *serviceProvider) GetService(key any) (any, error) {
	s.lastKey = key

	return s.service, s.err
}

func TestGetResourceLimitsProvider(t *testing.T) {
	limits := utils.DefaultResourceLimits()
	sp := &serviceProvider{service: utils.ResourceLimitsProvider(utils.StaticResourceLimits(limits))}

	p, err := dep.GetResourceLimitsProvider(sp)
	require.NoError(t, err)
	assert.Equal(t, reflect.TypeFor[*utils.ResourceLimitsProvider](), sp.lastKey)
	got, err := p.ResourceLimits()
	require.NoError(t, err)
	assert.Equal(t, limits, got)

	_, err = dep.GetResourceLimitsProvider(nil)
	require.ErrorContains(t, err, "service provider cannot be nil")

	_, err = dep.GetResourceLimitsProvider(&serviceProvider{err: errors.New("not registered")})
	require.ErrorContains(t, err, "not registered")

	_, err = dep.GetResourceLimitsProvider(&serviceProvider{service: "a string"})
	require.ErrorContains(t, err, "unexpected service type")
}

func TestGetNetworkProvider(t *testing.T) {
	np := &mock.NetworkProvider{}
	sp := &serviceProvider{service: np}
	got, err := dep.GetNetworkProvider(sp)
	require.NoError(t, err)
	assert.Equal(t, reflect.TypeFor[*dep.NetworkProvider](), sp.lastKey)
	assert.Same(t, np, got)

	_, err = dep.GetNetworkProvider(nil)
	require.ErrorContains(t, err, "service provider cannot be nil")

	_, err = dep.GetNetworkProvider(&serviceProvider{err: errors.New("not registered")})
	require.ErrorContains(t, err, "not registered")

	_, err = dep.GetNetworkProvider(&serviceProvider{service: "wrong"})
	require.ErrorContains(t, err, "unexpected service type")
}

func TestGetManagementService(t *testing.T) {
	tms := &mock.TokenManagementServiceWithExtensions{}
	tmsp := &mock.TokenManagementServiceProvider{}
	tmsp.TokenManagementServiceReturns(tms, nil)
	sp := &serviceProvider{service: tmsp}

	got, err := dep.GetManagementService(sp, token.WithNetwork("net"))
	require.NoError(t, err)
	assert.Equal(t, reflect.TypeFor[*dep.TokenManagementServiceProvider](), sp.lastKey)
	assert.Same(t, tms, got)
	assert.Equal(t, 1, tmsp.TokenManagementServiceCallCount())

	wantErr := errors.New("tms lookup failed")
	tmsp.TokenManagementServiceReturns(nil, wantErr)
	_, err = dep.GetManagementService(sp)
	require.ErrorIs(t, err, wantErr)

	_, err = dep.GetManagementService(nil)
	require.ErrorContains(t, err, "service provider cannot be nil")

	_, err = dep.GetManagementService(&serviceProvider{err: errors.New("not registered")})
	require.ErrorContains(t, err, "not registered")

	_, err = dep.GetManagementService(&serviceProvider{service: "wrong"})
	require.ErrorContains(t, err, "unexpected service type")
}

func TestGetNetworkIdentityProvider(t *testing.T) {
	nip := &mock.NetworkIdentityProvider{}
	sp := &serviceProvider{service: nip}
	got, err := dep.GetNetworkIdentityProvider(sp)
	require.NoError(t, err)
	assert.Equal(t, reflect.TypeFor[*dep.NetworkIdentityProvider](), sp.lastKey)
	assert.Same(t, nip, got)

	_, err = dep.GetNetworkIdentityProvider(nil)
	require.ErrorContains(t, err, "service provider cannot be nil")

	_, err = dep.GetNetworkIdentityProvider(&serviceProvider{err: errors.New("not registered")})
	require.ErrorContains(t, err, "not registered")

	_, err = dep.GetNetworkIdentityProvider(&serviceProvider{service: "wrong"})
	require.ErrorContains(t, err, "unexpected service type")
}

func TestGetTransactionDB(t *testing.T) {
	txDB := &mock.TransactionDB{}
	provider := &mock.TransactionDBProvider{}
	provider.TransactionDBReturns(txDB, nil)
	tmsID := token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}
	sp := &serviceProvider{service: provider}

	got, err := dep.GetTransactionDB(sp, tmsID)
	require.NoError(t, err)
	assert.Equal(t, reflect.TypeFor[*dep.TransactionDBProvider](), sp.lastKey)
	assert.Same(t, txDB, got)
	assert.Equal(t, tmsID, provider.TransactionDBArgsForCall(0))

	wantErr := errors.New("db lookup failed")
	provider.TransactionDBReturns(nil, wantErr)
	_, err = dep.GetTransactionDB(sp, tmsID)
	require.ErrorIs(t, err, wantErr)

	_, err = dep.GetTransactionDB(nil, tmsID)
	require.ErrorContains(t, err, "service provider cannot be nil")

	_, err = dep.GetTransactionDB(&serviceProvider{err: errors.New("not registered")}, tmsID)
	require.ErrorContains(t, err, "not registered")

	_, err = dep.GetTransactionDB(&serviceProvider{service: "wrong"}, tmsID)
	require.ErrorContains(t, err, "unexpected service type")
}

func TestGetAuditDB(t *testing.T) {
	auditDB := &mock.TransactionDB{}
	provider := &mock.AuditDBProvider{}
	provider.AuditDBReturns(auditDB, nil)
	tmsID := token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}
	sp := &serviceProvider{service: provider}

	got, err := dep.GetAuditDB(sp, tmsID)
	require.NoError(t, err)
	assert.Equal(t, reflect.TypeFor[*dep.AuditDBProvider](), sp.lastKey)
	assert.Same(t, auditDB, got)
	assert.Equal(t, tmsID, provider.AuditDBArgsForCall(0))

	wantErr := errors.New("audit db lookup failed")
	provider.AuditDBReturns(nil, wantErr)
	_, err = dep.GetAuditDB(sp, tmsID)
	require.ErrorIs(t, err, wantErr)

	_, err = dep.GetAuditDB(nil, tmsID)
	require.ErrorContains(t, err, "service provider cannot be nil")

	_, err = dep.GetAuditDB(&serviceProvider{err: errors.New("not registered")}, tmsID)
	require.ErrorContains(t, err, "not registered")

	_, err = dep.GetAuditDB(&serviceProvider{service: "wrong"}, tmsID)
	require.ErrorContains(t, err, "unexpected service type")
}
