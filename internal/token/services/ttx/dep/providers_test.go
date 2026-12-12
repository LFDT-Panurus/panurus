/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package dep_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type serviceProvider struct {
	service any
	err     error
}

func (s serviceProvider) GetService(any) (any, error) { return s.service, s.err }

func TestGetResourceLimitsProvider(t *testing.T) {
	limits := utils.DefaultResourceLimits()

	p, err := dep.GetResourceLimitsProvider(serviceProvider{service: utils.ResourceLimitsProvider(utils.StaticResourceLimits(limits))})
	require.NoError(t, err)
	got, err := p.ResourceLimits()
	require.NoError(t, err)
	assert.Equal(t, limits, got)

	_, err = dep.GetResourceLimitsProvider(serviceProvider{err: errors.New("not registered")})
	require.ErrorContains(t, err, "not registered")

	_, err = dep.GetResourceLimitsProvider(serviceProvider{service: "a string"})
	require.ErrorContains(t, err, "unexpected service type")
}
