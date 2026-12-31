/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package identity_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTypedIdentity_Bytes(t *testing.T) {
	ti := identity.TypedIdentity{
		Type:     identity.Type(5),
		Identity: driver.Identity("testIdentity"),
	}

	bytes, err := ti.Bytes()
	require.NoError(t, err)
	assert.NotNil(t, bytes)
}

func TestUnmarshalTypedIdentity(t *testing.T) {
	ti := identity.TypedIdentity{
		Type:     identity.Type(5),
		Identity: driver.Identity("testIdentity"),
	}

	bytes, err := ti.Bytes()
	require.NoError(t, err)

	unmarshaledTI, err := identity.UnmarshalTypedIdentity(bytes)
	require.NoError(t, err)
	assert.Equal(t, ti, *unmarshaledTI)
}

func TestUnmarshalTypedIdentity_Error(t *testing.T) {
	invalidBytes := []byte{0xff, 0xfe, 0xfd}

	_, err := identity.UnmarshalTypedIdentity(invalidBytes)
	require.Error(t, err)
}

func TestWrapWithType(t *testing.T) {
	idType := identity.Type(5)
	id := driver.Identity("testIdentity")

	wrappedID, err := identity.WrapWithType(idType, id)
	require.NoError(t, err)
	assert.NotNil(t, wrappedID)

	unmarshaledTI, err := identity.UnmarshalTypedIdentity(wrappedID)
	require.NoError(t, err)
	assert.Equal(t, idType, unmarshaledTI.Type)
	assert.Equal(t, id, unmarshaledTI.Identity)
}

func TestIdentityTypeValues(t *testing.T) {
	// Numeric IdentityType values are persisted in wire-encoded TypedIdentity
	// envelopes (e.g., token owner fields); pin them so they are never renumbered.
	tests := []struct {
		name string
		got  driver.IdentityType
		want driver.IdentityType
	}{
		{"zero", driver.ZeroIdentityType, 0},
		{"idemix", driver.IdemixIdentityType, 1},
		{"x509", driver.X509IdentityType, 2},
		{"idemixnym", driver.IdemixNymIdentityType, 3},
		{"htlc", driver.HTLCScriptIdentityType, 4},
		{"multisig", driver.MultiSigIdentityType, 5},
		{"policy", driver.PolicyIdentityType, 6},
		{"pqidemix", driver.PQIdemixIdentityType, 7},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.got)
		})
	}
}

func TestTypeToString(t *testing.T) {
	tests := []struct {
		typ  identity.Type
		want string
	}{
		{driver.IdemixIdentityType, driver.IdemixIdentityTypeString},
		{driver.IdemixNymIdentityType, driver.IdemixNymIdentityTypeString},
		{driver.X509IdentityType, driver.X509IdentityTypeString},
		{driver.MultiSigIdentityType, driver.MultiSigIdentityTypeString},
		{driver.HTLCScriptIdentityType, driver.HTLCScriptIdentityTypeString},
		{driver.PolicyIdentityType, driver.PolicyIdentityTypeString},
		{driver.PQIdemixIdentityType, driver.PQIdemixIdentityTypeString},
		{identity.Type(100), "Type (100)"},
	}
	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			assert.Equal(t, tc.want, identity.TypeToString(tc.typ))
		})
	}
}
