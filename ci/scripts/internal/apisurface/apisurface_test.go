/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package apisurface

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixture copies testdata/mod into a temporary root and makes it a module. The go.mod is written
// here, not checked in, so that the repository's module checks do not take the fixture for a module.
func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mod := filepath.Join(root, "mod")
	require.NoError(t, os.CopyFS(mod, os.DirFS(filepath.Join("testdata", "mod"))))
	require.NoError(t, os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module example.com/m\n\ngo 1.27\n"), 0o600))

	return root
}

func TestAnalyze(t *testing.T) {
	r, err := Analyze(fixture(t), []string{"mod"})
	require.NoError(t, err)

	const p = "mod/pub/pub.go: example.com/m/pub."
	assert.Equal(t, []string{
		p + "AliasArg: example.com/m/internal/in.T",
		p + "Embeds.I: example.com/m/internal/in.I",
		p + "Field.X: example.com/m/internal/in.T",
		p + "Iface.Take: example.com/m/internal/in.G",
		p + "Method.Get: example.com/m/internal/in.T",
		p + "Param: example.com/m/internal/in.T",
		p + "Var: example.com/m/internal/in.I",
	}, r.InternalTypes)

	assert.Equal(t, []string{
		"example.com/m/pub.Lonely",
		"example.com/m/pub.OnlyOwnTest",
		"example.com/m/user.Call",
	}, r.OwnPackageOnly)

	assert.Equal(t, []string{
		"mod/pub/fakes/doer.go",
		"mod/pub/mock/doer.go",
		"mod/pub/testmock/doer.go",
	}, r.PublicMocks)
}

func TestAnalyzeLoadError(t *testing.T) {
	_, err := Analyze(t.TempDir(), []string{"missing"})
	require.Error(t, err)
}

func TestIsInternal(t *testing.T) {
	for path, want := range map[string]bool{
		"internal":           true,
		"a/internal":         true,
		"a/internal/b":       true,
		"a/internalize":      false,
		"a/b":                false,
		"internal/poll":      true,
		"a/myinternal/b":     false,
		"example.com/m/pub":  false,
		"example.com/m/in/x": false,
	} {
		assert.Equal(t, want, isInternal(path), path)
	}
}

func TestDiff(t *testing.T) {
	added, removed := Diff([]string{"a", "b", "d"}, []string{"b", "c", "d", "e"})
	assert.Equal(t, []string{"c", "e"}, added)
	assert.Equal(t, []string{"a"}, removed)

	added, removed = Diff(nil, nil)
	assert.Empty(t, added)
	assert.Empty(t, removed)
}

func TestBaselineRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.txt")

	got, err := ReadBaseline(path)
	require.NoError(t, err)
	assert.Empty(t, got, "a missing baseline is empty")

	require.NoError(t, WriteBaseline(path, "line one\nline two", []string{"x", "y"}))
	got, err = ReadBaseline(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"x", "y"}, got)
}
