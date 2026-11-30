/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package packaging tests .goreleaser.yaml and .github/workflows/release.yml against the real repository.
package packaging

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func TestMain(m *testing.M) {
	os.Exit(scripttest.Main(m))
}

type goreleaser struct {
	Version int     `yaml:"version"`
	Builds  []build `yaml:"builds"`
}

type build struct {
	ID     string `yaml:"id"`
	Dir    string `yaml:"dir"`
	Main   string `yaml:"main"`
	Binary string `yaml:"binary"`
}

// repoRoot returns the real repository root, with symlinks resolved.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	root, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	require.NoError(t, err)

	return root
}

func loadGoreleaser(t *testing.T) goreleaser {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".goreleaser.yaml"))
	require.NoError(t, err)
	var g goreleaser
	require.NoError(t, yaml.Unmarshal(data, &g))

	return g
}

// releasedTools returns the GO_MODULES entries that release_is_tool of the shared lib accepts.
// It uses the lib, so the test parses GO_MODULES as the release scripts do.
func releasedTools(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("bash", "-c", `set -euo pipefail
source ci/scripts/lib/release-common.sh
release_parse_go_modules "$(cat Makefile)" || { echo "GO_MODULES: $RELEASE_ERR" >&2; exit 1; }
for m in "${RELEASE_MODULES[@]}"; do if release_is_tool "$m"; then echo "$m"; fi; done`)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, stderr.String())

	return strings.Fields(string(out))
}

// mainPackages returns the main package directories of module dir, relative to root.
func mainPackages(t *testing.T, root, dir string) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "-f", `{{if eq .Name "main"}}{{.Dir}}{{end}}`, "./...")
	cmd.Dir = filepath.Join(root, dir)
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "go list in %s: %s", dir, stderr.String())
	var pkgs []string
	for line := range strings.FieldsSeq(string(out)) {
		abs, err := filepath.EvalSymlinks(line)
		require.NoError(t, err)
		rel, err := filepath.Rel(root, abs)
		require.NoError(t, err)
		pkgs = append(pkgs, filepath.ToSlash(rel))
	}

	return pkgs
}

// TestBuildsMatchMainPackages checks that .goreleaser.yaml builds exactly the main packages of the tool modules in GO_MODULES (E2).
func TestBuildsMatchMainPackages(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	var want []string
	for _, m := range releasedTools(t, root) {
		want = append(want, mainPackages(t, root, m)...)
	}
	require.NotEmpty(t, want, "no main package in the cmd/* modules of GO_MODULES")

	var got []string
	for _, b := range loadGoreleaser(t).Builds {
		require.NotEmpty(t, b.Dir, "build %s has no dir", b.ID)
		main := b.Main
		if main == "" {
			main = "."
		}
		got = append(got, filepath.ToSlash(filepath.Join(b.Dir, main)))
	}
	slices.Sort(want)
	slices.Sort(got)
	assert.Equal(t, want, got, "the .goreleaser.yaml builds (dir/main) differ from the main packages of the cmd/* modules")
}

// TestUniqueBuildNames checks that no two builds share an id or a binary name, since all go into one archive (E14).
func TestUniqueBuildNames(t *testing.T) {
	t.Parallel()
	ids, binaries := map[string]string{}, map[string]string{}
	for _, b := range loadGoreleaser(t).Builds {
		require.NotEmpty(t, b.ID, "build of %s has no id", b.Dir)
		require.NotEmpty(t, b.Binary, "build %s has no binary", b.ID)
		if prev, ok := ids[b.ID]; ok {
			assert.Fail(t, "duplicate build id", "%s in %s and %s", b.ID, prev, b.Dir)
		}
		ids[b.ID] = b.Dir
		if prev, ok := binaries[b.Binary]; ok {
			assert.Fail(t, "duplicate binary name", "%s in builds %s and %s", b.Binary, prev, b.ID)
		}
		binaries[b.Binary] = b.ID
	}
}
