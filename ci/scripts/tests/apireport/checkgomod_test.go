/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package apireport

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheckGomodFindings checks one finding per problem kind (A19, A20, A21).
func TestCheckGomodFindings(t *testing.T) {
	t.Parallel()
	goLine := strings.TrimPrefix(runtime.Version(), "go")
	libMod := func(version, replace string) string {
		return "module " + lib + "\n\ngo " + goLine + "\n\nrequire " + root + " " + version + "\n\nreplace " + root + " => " + replace + "\n"
	}
	toolMod := func(replace string) string {
		return "module " + root + "/" + scripttest.ToolDir + "\n\ngo " + goLine + "\n\nrequire " + lib + " v0.1.0\n\n" +
			"replace " + root + " => ../..\n\nreplace " + lib + " => " + replace + "\n"
	}
	toolchain := "module example.com/x\n\ngo " + goLine + "\n\ntoolchain go" + goLine + "\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"v0.0.0 require": {
			map[string]string{scripttest.LibDir + "/go.mod": libMod("v0.0.0", "../")},
			scripttest.LibDir + "/go.mod:5: placeholder require " + root + " v0.0.0",
		},
		"transitive require without replace": {
			map[string]string{scripttest.ToolDir + "/go.mod": "module " + root + "/" + scripttest.ToolDir + "\n\ngo " + goLine +
				"\n\nrequire " + lib + " v0.1.0\n\nreplace " + lib + " => ../../" + scripttest.LibDir + "\n"},
			scripttest.ToolDir + "/go.mod:1: requires " + root + " without a local replace",
		},
		"replace not local": {
			map[string]string{scripttest.ToolDir + "/go.mod": toolMod("example.com/lib v1.0.0")},
			scripttest.ToolDir + "/go.mod:9: replace of " + lib + " is not a local path: example.com/lib v1.0.0",
		},
		"replace to another directory": {
			map[string]string{scripttest.ToolDir + "/go.mod": toolMod("../")},
			scripttest.ToolDir + "/go.mod:9: replace of " + lib + " points to ../, not to the directory " + scripttest.LibDir,
		},
		"toolchain in tools/go.mod": {
			map[string]string{"tools/go.mod": toolchain},
			"tools/go.mod:5: toolchain line is not allowed",
		},
		// release-process.md, "Go version policy": no go.mod has a toolchain line.
		"toolchain in a go.mod outside GO_MODULES": {
			map[string]string{"docs/example/go.mod": toolchain},
			"docs/example/go.mod:5: toolchain line is not allowed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := scripttest.New(t)
			r.WriteFiles(tc.files)
			res := r.Run("check-gomod.sh", nil)
			assert.Equal(t, 1, res.Code, res.Stderr)
			assert.Equal(t, tc.want+"\ncheck-gomod.sh: 1 problem(s) in the go.mod files\n", res.Stderr)
			assert.Empty(t, res.Stdout)
		})
	}
}

// TestCheckGomodUsageErrors checks exit 2 on a usage or tool error (A22).
func TestCheckGomodUsageErrors(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	bin := t.TempDir()
	for _, tool := range []string{"git", "go", "awk"} {
		require.NoError(t, os.Symlink(lookPath(t, r, tool), filepath.Join(bin, tool)))
	}
	for name, tc := range map[string]struct {
		env  []string
		args []string
		want string
	}{
		"argument":   {nil, []string{"x"}, "usage: [DRY=1]"},
		"bad DRY":    {[]string{"DRY=yes"}, nil, "DRY must be 1 or empty, got 'yes'"},
		"missing jq": {[]string{"PATH=" + bin}, nil, "required tool 'jq' not found on PATH"},
	} {
		t.Run(name, func(t *testing.T) {
			res := r.Run("check-gomod.sh", tc.env, tc.args...)
			assert.Equal(t, 2, res.Code, res.Stderr)
			assert.True(t, strings.HasPrefix(res.Stderr, "check-gomod.sh: "), res.Stderr)
			assert.Contains(t, res.Stderr, tc.want)
			assert.Empty(t, res.Stdout)
		})
	}

	// No Makefile: it runs after the table, which uses the Makefile.
	require.NoError(t, os.Remove(filepath.Join(r.Dir, "Makefile")))
	res := r.Run("check-gomod.sh", nil)
	assert.Equal(t, 2, res.Code, res.Stderr)
	assert.Contains(t, res.Stderr, "check-gomod.sh: no Makefile in ")
}
