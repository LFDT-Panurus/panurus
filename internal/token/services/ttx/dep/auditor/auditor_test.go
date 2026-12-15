/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package auditor_test

import (
	"reflect"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/auditor"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubServiceProvider struct {
	service any
	err     error
	lastKey any
}

func (s *stubServiceProvider) GetService(key any) (any, error) {
	s.lastKey = key

	return s.service, s.err
}

type stubAuditorServiceProvider struct{}

func (stubAuditorServiceProvider) AuditorService(token.TMSID) (auditor.Service, auditor.StoreService, error) {
	return nil, nil, nil
}

func TestGetServiceProvider(t *testing.T) {
	expected := &stubAuditorServiceProvider{}
	sp := &stubServiceProvider{service: expected}
	got, err := auditor.GetServiceProvider(sp)
	require.NoError(t, err)
	assert.Equal(t, reflect.TypeFor[*auditor.ServiceProvider](), sp.lastKey)
	assert.Same(t, expected, got)

	_, err = auditor.GetServiceProvider(nil)
	require.ErrorContains(t, err, "service provider cannot be nil")

	_, err = auditor.GetServiceProvider(&stubServiceProvider{err: errors.New("not registered")})
	require.ErrorContains(t, err, "not registered")

	_, err = auditor.GetServiceProvider(&stubServiceProvider{service: "wrong"})
	require.ErrorContains(t, err, "unexpected service type")
}
