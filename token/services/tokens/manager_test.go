/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tokens_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceManager(t *testing.T) {
	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}
	mockTMSProv := &FakeTMSProvider{}
	mockStoreServProv := &FakeStoreServiceManager{}

	mockNetProv := &FakeNetworkProvider{}
	mockPub := &FakePublisher{}

	manager := tokens.NewServiceManager(mockTMSProv, mockStoreServProv, mockNetProv, mockPub)
	require.NotNil(t, manager)

	// Test ServiceByTMSId
	service, err := manager.ServiceByTMSId(tmsID)
	require.NoError(t, err)
	assert.NotNil(t, service)
	assert.Equal(t, mockTMSProv, service.TMSProvider)
	assert.Equal(t, mockNetProv, service.NetworkProvider)

	// Test GetService helper
	sp := &FakeServiceProvider{}
	sp.GetServiceReturns(manager, nil)

	service2, err := tokens.GetService(sp, tmsID)
	require.NoError(t, err)
	assert.Equal(t, service, service2)

	// Test GetService error
	spErr := &FakeServiceProvider{}
	spErr.GetServiceReturns(nil, assert.AnError)

	_, err = tokens.GetService(spErr, tmsID)
	require.Error(t, err)

	// Test GetService wrong service type
	spWrongType := &FakeServiceProvider{}
	spWrongType.GetServiceReturns(&FakeCache{}, nil)

	serviceWrong, err := tokens.GetService(spWrongType, tmsID)
	assert.Nil(t, serviceWrong)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid manager service")
}
