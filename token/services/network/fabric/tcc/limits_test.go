/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package tcc

import (
	"strconv"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnvResourceLimitsProvider_Unset(t *testing.T) {
	p := &envResourceLimitsProvider{Getenv: func(string) string { return "" }}
	limits, err := p.ResourceLimits()
	require.NoError(t, err)
	assert.Equal(t, utils.DefaultResourceLimits(), limits)
}

func TestEnvResourceLimitsProvider_PartialOverride(t *testing.T) {
	env := map[string]string{
		envMaxActions:    "2",
		envMaxProofBytes: "1024",
	}
	p := &envResourceLimitsProvider{Getenv: func(key string) string { return env[key] }}

	limits, err := p.ResourceLimits()
	require.NoError(t, err)

	want := utils.DefaultResourceLimits()
	want.MaxActions = 2
	want.MaxProofBytes = 1024
	assert.Equal(t, want, limits)
}

func TestEnvResourceLimitsProvider_AllOverridden(t *testing.T) {
	env := map[string]string{
		envMaxRequestBytes:       "1",
		envMaxActions:            "2",
		envMaxSignatures:         "3",
		envMaxSignatureBytes:     "4",
		envMaxActionBytes:        "5",
		envMaxInputs:             "6",
		envMaxOutputs:            "7",
		envMaxMetadataEntries:    "8",
		envMaxMetadataKeyBytes:   "9",
		envMaxMetadataValueBytes: "10",
		envMaxProofBytes:         "11",
		envMaxIdentityDepth:      "12",
		envMaxIdentityComponents: "13",
	}
	p := &envResourceLimitsProvider{Getenv: func(key string) string { return env[key] }}

	limits, err := p.ResourceLimits()
	require.NoError(t, err)
	assert.Equal(t, utils.ResourceLimits{
		MaxRequestBytes:       1,
		MaxActions:            2,
		MaxSignatures:         3,
		MaxSignatureBytes:     4,
		MaxActionBytes:        5,
		MaxInputs:             6,
		MaxOutputs:            7,
		MaxMetadataEntries:    8,
		MaxMetadataKeyBytes:   9,
		MaxMetadataValueBytes: 10,
		MaxProofBytes:         11,
		MaxIdentityDepth:      12,
		MaxIdentityComponents: 13,
	}, limits)
}

func TestEnvResourceLimitsProvider_InvalidValue(t *testing.T) {
	p := &envResourceLimitsProvider{Getenv: func(key string) string {
		if key == envMaxActions {
			return "not-a-number"
		}

		return ""
	}}

	_, err := p.ResourceLimits()
	require.Error(t, err)
	assert.Contains(t, err.Error(), envMaxActions)
	var numErr *strconv.NumError
	assert.ErrorAs(t, err, &numErr)
}

func TestNewEnvResourceLimitsProvider_DefaultsToOsGetenv(t *testing.T) {
	p := NewEnvResourceLimitsProvider()
	require.NotNil(t, p.Getenv)
	limits, err := p.ResourceLimits()
	require.NoError(t, err)
	assert.Equal(t, utils.DefaultResourceLimits(), limits)
}
