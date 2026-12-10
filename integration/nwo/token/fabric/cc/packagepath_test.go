/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cc

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc/ccpackage"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fabric/packager"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackagerPathFor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		moduleRoot string
		pkgDir     string
		want       string
	}{
		{
			name:       "worktree under GOPATH",
			moduleRoot: "/home/u/go/src/github.com/LFDT-Panurus/panurus-wt/integration",
			pkgDir:     "/home/u/go/src/github.com/LFDT-Panurus/panurus-wt/token/tcc/main",
			want:       "github.com/LFDT-Panurus/panurus-wt/token/tcc/main",
		},
		{
			name:       "canonical checkout",
			moduleRoot: "/home/u/go/src/github.com/LFDT-Panurus/panurus/integration",
			pkgDir:     "/home/u/go/src/github.com/LFDT-Panurus/panurus/token/tcc/main",
			want:       "github.com/LFDT-Panurus/panurus/token/tcc/main",
		},
		{
			name:       "no github segment",
			moduleRoot: "/work/panurus-wt/integration",
			pkgDir:     "/work/panurus-wt/token/tcc/main",
			want:       "fabric-smart-client/../token/tcc/main",
		},
		{
			name:       "source outside the prefix falls back to the import path",
			moduleRoot: "/home/u/go/src/github.com/LFDT-Panurus/panurus/integration",
			pkgDir:     "/elsewhere/token/tcc/main",
			want:       ccpackage.ChaincodePath,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := packagerPathFor(ccpackage.ChaincodePath, tc.moduleRoot, tc.pkgDir)
			assert.Equal(t, tc.want, got)
		})
	}
}

// writeCheckout writes a minimal module with the token chaincode package and a marker.
func writeCheckout(t *testing.T, dir, marker string) {
	t.Helper()
	pkg := filepath.Join(dir, "token", "services", "network", "fabric", "tcc", "main")
	require.NoError(t, os.MkdirAll(pkg, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/LFDT-Panurus/panurus\n\ngo 1.21\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(pkg, "main.go"), []byte("package main\n\n// "+marker+"\nfunc main() {}\n"), 0o600))
}

// packagedSources returns the content of the .go files in the code archive of a chaincode package.
func packagedSources(t *testing.T, pkgFile string) string {
	t.Helper()
	f, err := os.Open(pkgFile) // #nosec G304 test file
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	outer := openTar(t, f)
	var out strings.Builder
	for {
		h, err := outer.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		if h.Name != "code.tar.gz" {
			continue
		}
		inner := openTar(t, outer)
		for {
			ih, err := inner.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			if strings.HasSuffix(ih.Name, ".go") || strings.HasSuffix(ih.Name, "go.mod") {
				raw, err := io.ReadAll(inner)
				require.NoError(t, err)
				out.Write(raw)
			}
		}
	}

	return out.String()
}

func openTar(t *testing.T, r io.Reader) *tar.Reader {
	t.Helper()
	gz, err := gzip.NewReader(r)
	require.NoError(t, err)

	return tar.NewReader(gz)
}

// TestPackageFromWorktree checks, with the real FSC packager, that the chaincode is read from
// the checkout under test, as a Go module.
func TestPackageFromWorktree(t *testing.T) {
	t.Run("github segment in the path", func(t *testing.T) {
		org := filepath.Join(t.TempDir(), "src", "github.com", "LFDT-Panurus")
		writeCheckout(t, filepath.Join(org, "panurus"), "SIBLING")
		worktree := filepath.Join(org, "panurus-wt")
		writeCheckout(t, worktree, "WORKTREE")

		packageFromWorktree(t, worktree, func(t *testing.T, got string) {
			t.Helper()
			// The import path selects the sibling checkout.
			assert.Contains(t, got, "SIBLING")
			assert.NotContains(t, got, "WORKTREE")
		})
	})

	t.Run("no github segment in the path", func(t *testing.T) {
		worktree := filepath.Join(t.TempDir(), "panurus-wt")
		writeCheckout(t, worktree, "WORKTREE")

		packageFromWorktree(t, worktree, func(t *testing.T, got string) {
			t.Helper()
			// FSC finds no module and packages GOPATH style, without go.mod.
			assert.NotContains(t, got, "module github.com/LFDT-Panurus/panurus")
		})
	})
}

// packageFromWorktree packages ccpackage.ChaincodePath from worktree. It passes the unresolved
// import path to the packager first and hands the result to assertBug, then the resolved path.
func packageFromWorktree(t *testing.T, worktree string, assertBug func(t *testing.T, got string)) {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GO111MODULE", "on")
	t.Chdir(worktree)

	pkgFile := filepath.Join(t.TempDir(), "tcc.tar.gz")
	pack := func(path string) error {
		return packager.New().PackageChaincode(path, "golang", "tcc", pkgFile, nil)
	}

	require.NoError(t, pack(ccpackage.ChaincodePath))
	assertBug(t, packagedSources(t, pkgFile))

	path, err := packagerPath(ccpackage.ChaincodePath)
	require.NoError(t, err)
	require.NoError(t, pack(path))
	got := packagedSources(t, pkgFile)
	assert.Contains(t, got, "WORKTREE")
	assert.NotContains(t, got, "SIBLING")
	assert.Contains(t, got, "module github.com/LFDT-Panurus/panurus")
}

func TestPackagerPathOutsideModule(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GO111MODULE", "on")
	t.Chdir(t.TempDir())

	_, err := packagerPath(ccpackage.ChaincodePath)
	require.Error(t, err)
}

func TestGoOutputReportsStderr(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GO111MODULE", "on")
	t.Chdir(t.TempDir())

	_, err := goOutput("list", "-f", "{{.Dir}}", "example.com/no/such")
	require.Error(t, err)
	// The stderr wording varies across Go versions. Every version names the
	// package again, so it appears once in the command and once in stderr.
	assert.GreaterOrEqual(t, strings.Count(err.Error(), "example.com/no/such"), 2)
	assert.Contains(t, err.Error(), "go list")
}
