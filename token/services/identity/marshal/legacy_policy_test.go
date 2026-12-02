/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package marshal_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/marshal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A string-typed "policy" identity is folded to the integer policy type, like
// the other legacy string types.
func TestDecodeIdentity_LegacyPolicyStringFolded(t *testing.T) {
	raw := marshal.Encode(marshal.Result{
		Str:  driver.PolicyIdentityTypeString,
		Data: []byte("an_identity"),
	})

	res, err := marshal.DecodeIdentity(raw)
	require.NoError(t, err)
	assert.True(t, res.IsInt)
	assert.Equal(t, driver.PolicyIdentityType, res.Int32)
	assert.Equal(t, []byte("an_identity"), res.Data)

	ti, err := identity.UnmarshalTypedIdentity(raw)
	require.NoError(t, err)
	assert.Equal(t, driver.PolicyIdentityType, ti.Type)
	assert.Equal(t, []byte("an_identity"), ti.Identity.Bytes())
}

func TestDecodeIdentity_LegacyPolicyPrintableStringFolded(t *testing.T) {
	// PrintableString "policy": 0x13 0x06 ...
	raw := []byte{0x30, 0x0b, 0x13, 0x06, 'p', 'o', 'l', 'i', 'c', 'y', 0x04, 0x01, 0xAA}

	res, err := marshal.DecodeIdentity(raw)
	require.NoError(t, err)
	assert.True(t, res.IsInt)
	assert.Equal(t, driver.PolicyIdentityType, res.Int32)
}

func TestDecodeIdentity_PolicyIntegerEncoding(t *testing.T) {
	ti, err := identity.UnmarshalTypedIdentity(marshal.EncodeIdentity(driver.PolicyIdentityType, []byte("an_identity")))
	require.NoError(t, err)
	assert.Equal(t, driver.PolicyIdentityType, ti.Type)
}

func TestDecodeIdentity_NearMissPolicyStringNotFolded(t *testing.T) {
	for _, s := range []string{"Policy", "policy2", "polic", ""} {
		res, err := marshal.DecodeIdentity(marshal.Encode(marshal.Result{Str: s, Data: []byte("x")}))
		require.NoError(t, err)
		assert.False(t, res.IsInt, s)
	}
}
