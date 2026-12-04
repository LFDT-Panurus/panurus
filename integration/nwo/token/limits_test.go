/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	fscconfig "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/config"
	"github.com/stretchr/testify/require"
)

// loadLimits renders the token extension of topology and reads the limits back the way a node does.
func loadLimits(t *testing.T, topology *Topology) utils.ResourceLimits {
	t.Helper()
	ext, err := (&Platform{Topology: topology}).extension()
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "core.yaml"), []byte("fsc:\n  id: test\n"), 0o600))
	cp, err := fscconfig.NewProvider(dir)
	require.NoError(t, err)
	require.NoError(t, cp.MergeConfig([]byte(ext)))

	limits, err := config.NewResourceLimitsProvider(cp).ResourceLimits()
	require.NoError(t, err)

	return limits
}

func TestExtension_ValidationLimits(t *testing.T) {
	t.Run("unset keeps the defaults and writes no validation section", func(t *testing.T) {
		topology := NewTopology()
		ext, err := (&Platform{Topology: topology}).extension()
		require.NoError(t, err)
		require.NotContains(t, ext, "validation")
		require.Equal(t, utils.DefaultResourceLimits(), loadLimits(t, topology))
	})

	t.Run("set fields are read by the node, the others keep the default", func(t *testing.T) {
		topology := NewTopology().SetValidationLimits(utils.ResourceLimits{MaxSignatureBytes: 128 << 10, MaxRequestBytes: 4 << 20})

		want := utils.DefaultResourceLimits()
		want.MaxSignatureBytes = 128 << 10
		want.MaxRequestBytes = 4 << 20
		require.Equal(t, want, loadLimits(t, topology))
	})

	t.Run("every field", func(t *testing.T) {
		all := utils.ResourceLimits{
			MaxRequestBytes: 1, MaxActions: 2, MaxSignatures: 3, MaxSignatureBytes: 4, MaxActionBytes: 5,
			MaxInputs: 6, MaxOutputs: 7, MaxMetadataEntries: 8, MaxMetadataKeyBytes: 9, MaxMetadataValueBytes: 10,
			MaxProofBytes: 11, MaxIdentityDepth: 12, MaxIdentityComponents: 13,
		}
		require.Equal(t, all, loadLimits(t, NewTopology().SetValidationLimits(all)))
	})

	t.Run("the token selector is still rendered", func(t *testing.T) {
		topology := NewTopology().SetValidationLimits(utils.ResourceLimits{MaxActions: 2})
		topology.TokenSelector = "sherdlock"
		ext, err := (&Platform{Topology: topology}).extension()
		require.NoError(t, err)
		require.Contains(t, ext, "driver: sherdlock")
	})
}
