/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package hashsuite_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/hashsuite"
	pp "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	zkhashsuite "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFromID(t *testing.T) {
	for id, want := range map[pp.HashID]hashsuite.Suite{
		pp.HashID_HASH_ID_UNSPECIFIED: hashsuite.SHA2_256(),
		pp.HashID_HASH_ID_SHA2_256:    hashsuite.SHA2_256(),
		pp.HashID_HASH_ID_SHA3_256:    hashsuite.SHA3_256(),
	} {
		s, err := zkhashsuite.FromID(id)
		require.NoError(t, err)
		assert.Equal(t, want, s, "id %d", id)
	}
	_, err := zkhashsuite.FromID(pp.HashID(99))
	require.Error(t, err)
}

func TestCanonical(t *testing.T) {
	assert.Equal(t, pp.HashID_HASH_ID_UNSPECIFIED, zkhashsuite.Canonical(pp.HashID_HASH_ID_UNSPECIFIED))
	assert.Equal(t, pp.HashID_HASH_ID_UNSPECIFIED, zkhashsuite.Canonical(pp.HashID_HASH_ID_SHA2_256))
	assert.Equal(t, pp.HashID_HASH_ID_SHA3_256, zkhashsuite.Canonical(pp.HashID_HASH_ID_SHA3_256))
	// an unknown ID passes through, so FromID can still reject it
	assert.Equal(t, pp.HashID(99), zkhashsuite.Canonical(pp.HashID(99)))
}
