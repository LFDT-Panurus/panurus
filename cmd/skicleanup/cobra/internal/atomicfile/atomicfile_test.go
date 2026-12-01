/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package atomicfile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names
}

// The temp file is removed and the target untouched when the rename fails.
func TestWrite_RenameFailure(t *testing.T) {
	dir := t.TempDir()
	// A non-empty directory as target makes the rename fail.
	target := filepath.Join(dir, "target")
	require.NoError(t, os.Mkdir(target, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), nil, 0o600))

	err := Write(target, []byte("data"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rename temp file")
	assert.Equal(t, []string{"target"}, dirEntries(t, dir), "temp file removed")
}

// A missing target directory fails before any file is created.
func TestWrite_MissingDir(t *testing.T) {
	err := Write(filepath.Join(t.TempDir(), "nope", "skis.txt"), []byte("data"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create temp file")
}
