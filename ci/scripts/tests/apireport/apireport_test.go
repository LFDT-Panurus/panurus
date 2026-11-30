/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package apireport tests ci/scripts/api-report.sh and ci/scripts/check-gomod.sh.
package apireport

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	root = scripttest.RootPath
	lib  = scripttest.RootPath + "/" + scripttest.LibDir
)

// toolsBin holds apidiff, built from the tools module.
var toolsBin string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	stop, err := scripttest.Setup()
	if err != nil {
		println("apireport: " + err.Error())

		return 1
	}
	defer stop()
	dir, err := os.MkdirTemp("", "apireport-tools")
	if err != nil {
		println("apireport: " + err.Error())

		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		println("apireport: cannot locate the test file")

		return 1
	}
	tools := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "tools")
	build := exec.Command("go", "build", "-o", dir+string(os.PathSeparator), "golang.org/x/exp/cmd/apidiff")
	build.Dir = tools
	build.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		println("apireport: build apidiff: " + err.Error() + "\n" + string(out))

		return 1
	}
	toolsBin = dir

	return m.Run()
}

type change struct {
	Module   string `json:"module"`
	Package  string `json:"package"`
	Kind     string `json:"kind"`
	Message  string `json:"message"`
	Filtered bool   `json:"filtered"`
}

// setup returns a synthetic repository whose tag set v0.1.0 holds the extra files.
func setup(t *testing.T, base map[string]string) *scripttest.Repo {
	t.Helper()
	r := scripttest.New(t)
	r.Env = append(r.Env, "PATH="+toolsBin+string(os.PathListSeparator)+envValue(r.Env, "PATH"))
	if len(base) > 0 {
		r.WriteFiles(base)
		r.Commit("feat: base API")
		r.Push("main")
	}
	r.TagAll("v0.1.0", "HEAD")

	return r
}

func envValue(env []string, key string) string {
	v := ""
	for _, e := range env {
		if k, val, ok := strings.Cut(e, "="); ok && k == key {
			v = val
		}
	}

	return v
}

func report(t *testing.T, r *scripttest.Repo, extra ...string) []change {
	t.Helper()
	res := r.Run("api-report.sh", append([]string{"FORMAT=json"}, extra...))
	require.Equal(t, 0, res.Code, "stderr: %s", res.Stderr)
	var changes []change
	require.NoError(t, json.Unmarshal([]byte(res.Stdout), &changes), res.Stdout)

	return changes
}

// assertReadOnly checks that a run left origin, the fake gh, the working tree and the worktree list unchanged.
func assertReadOnly(t *testing.T, r *scripttest.Repo, before map[string]string, worktrees string) {
	t.Helper()
	r.AssertNoWrites(before)
	assert.Empty(t, r.Git("status", "--porcelain"))
	assert.Equal(t, worktrees, r.Git("worktree", "list", "--porcelain"))
}

func TestCompatibleChange(t *testing.T) {
	t.Parallel()
	r := setup(t, nil)
	r.WriteFiles(map[string]string{"added.go": "package panurus\n\n// Added is new.\nfunc Added() {}\n"})
	r.Commit("feat: add Added")
	before, worktrees := r.OriginRefs(), r.Git("worktree", "list", "--porcelain")

	changes := report(t, r, "BASE=v0.1.0", "DRY=1")
	assert.Equal(t, []change{{Module: root, Package: root, Kind: "compatible", Message: "Added: added"}}, changes)

	res := r.Run("api-report.sh", []string{"BASE=v0.1.0"})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "### Compatible changes\n\n#### `"+root+"`\n\n- Added: added\n")
	assert.Contains(t, res.Stdout, "## "+lib+"\n\nNo API changes.\n")
	assert.NotContains(t, res.Stdout, "### Incompatible changes")
	assertReadOnly(t, r, before, worktrees)
}

func TestIncompatibleChange(t *testing.T) {
	t.Parallel()
	r := setup(t, map[string]string{scripttest.LibDir + "/extra.go": "package lib\n\n// Extra goes away.\nfunc Extra() {}\n"})
	require.NoError(t, os.Remove(filepath.Join(r.Dir, scripttest.LibDir, "extra.go")))
	r.Commit("refactor(lib): remove Extra")
	r.ReleaseBranch("0.1")
	before, worktrees := r.OriginRefs(), r.Git("worktree", "list", "--porcelain")

	// On release-0.1, BASE defaults to PREV, v0.1.0. An incompatible change exits 0.
	res := r.Run("api-report.sh", []string{"DRY=1"})
	assert.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "Base: `v0.1.0`.")
	assert.Contains(t, res.Stdout, "### Incompatible changes\n\n#### `"+lib+"`\n\n- Extra: removed\n")

	changes := report(t, r)
	assert.Equal(t, []change{{Module: lib, Package: lib, Kind: "incompatible", Message: "Extra: removed"}}, changes)
	assertReadOnly(t, r, before, worktrees)
}

func TestFilteredChange(t *testing.T) {
	t.Parallel()
	r := setup(t, map[string]string{"mock/mock.go": "// Package mock is a mock.\npackage mock\n\n// Stub goes away.\nfunc Stub() {}\n"})
	baseSHA := r.Git("rev-parse", "HEAD")
	r.WriteFiles(map[string]string{"mock/mock.go": "// Package mock is a mock.\npackage mock\n"})
	r.Commit("refactor: drop Stub")

	// A commit BASE: every module uses that commit.
	changes := report(t, r, "BASE="+baseSHA)
	assert.Equal(t, []change{{Module: root, Package: root + "/mock", Kind: "incompatible", Message: "./mock.Stub: removed", Filtered: true}}, changes)

	res := r.Run("api-report.sh", []string{"BASE=" + baseSHA})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "<details><summary>Filtered changes (1)</summary>\n\n- `"+root+"/mock` (incompatible): ./mock.Stub: removed\n\n</details>\n")
	assert.NotContains(t, res.Stdout, "### Incompatible changes")
}

func TestJSONShape(t *testing.T) {
	t.Parallel()
	r := setup(t, nil)
	r.WriteFiles(map[string]string{"added.go": "package panurus\n\n// Added is new.\nfunc Added() {}\n"})
	r.Commit("feat: add Added")
	// A root-only tag: the submodules have no base and are new.
	r.Tag("v0.2.0", "HEAD~1")

	res := r.Run("api-report.sh", []string{"BASE=v0.2.0", "FORMAT=json", "TAGS=extra"})
	require.Equal(t, 0, res.Code, res.Stderr)
	var raw []map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Stdout), &raw))
	require.Len(t, raw, 3)
	for _, c := range raw {
		assert.Len(t, c, 5, "%v", c)
		for _, key := range []string{"module", "package", "kind", "message"} {
			assert.IsType(t, "", c[key], key)
		}
		assert.IsType(t, false, c["filtered"])
	}
	var changes []change
	require.NoError(t, json.Unmarshal([]byte(res.Stdout), &changes))
	assert.Equal(t, "compatible", changes[0].Kind)
	tool := root + "/" + scripttest.ToolDir
	assert.Equal(t, change{Module: tool, Package: tool, Kind: "new-module", Message: "new module: no base at v0.2.0"}, changes[1])
	assert.Equal(t, change{Module: lib, Package: lib, Kind: "new-module", Message: "new module: no base at v0.2.0"}, changes[2])

	// MODULES selects modules.
	changes = report(t, r, "BASE=v0.2.0", "MODULES="+scripttest.LibDir)
	assert.Equal(t, []change{{Module: lib, Package: lib, Kind: "new-module", Message: "new module: no base at v0.2.0"}}, changes)
}

func TestModulePathChanged(t *testing.T) {
	t.Parallel()
	r := setup(t, nil)
	edit := filepath.Join(r.Dir, scripttest.LibDir, "go.mod")
	data, err := os.ReadFile(edit)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(edit, []byte(strings.Replace(string(data), "module "+lib+"\n", "module "+lib+"2\n", 1)), 0o600)) //nolint:gosec // edit is a file under the test temp dir
	r.Commit("refactor: rename lib")

	changes := report(t, r, "BASE=v0.1.0", "MODULES="+scripttest.LibDir)
	assert.Contains(t, changes, change{Module: lib + "2", Package: lib + "2", Kind: "path-changed", Message: "MODULE PATH CHANGED: " + lib + " -> " + lib + "2"})
	res := r.Run("api-report.sh", []string{"BASE=v0.1.0", "MODULES=" + scripttest.LibDir})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "**MODULE PATH CHANGED: "+lib+" -> "+lib+"2**\n")
}

// TestBuildTagPasses checks the pkcs11 pass (CGO_ENABLED=1) and that TAGS adds tags to both passes.
func TestBuildTagPasses(t *testing.T) {
	t.Parallel()
	r := setup(t, map[string]string{
		"p11.go":   "//go:build pkcs11\n\npackage panurus\n\n// P11 goes away.\nfunc P11() {}\n",
		"extra.go": "//go:build extra\n\npackage panurus\n\n// Extra goes away.\nfunc Extra() {}\n",
	})
	require.NoError(t, os.Remove(filepath.Join(r.Dir, "p11.go")))
	require.NoError(t, os.Remove(filepath.Join(r.Dir, "extra.go")))
	r.Commit("refactor: remove P11 and Extra")

	p11 := change{Module: root, Package: root, Kind: "incompatible", Message: "P11: removed"}
	extra := change{Module: root, Package: root, Kind: "incompatible", Message: "Extra: removed"}
	assert.Equal(t, []change{p11}, report(t, r, "BASE=v0.1.0", "MODULES=."))
	assert.ElementsMatch(t, []change{p11, extra}, report(t, r, "BASE=v0.1.0", "MODULES=.", "TAGS=extra"))
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	r := setup(t, nil)
	for name, tc := range map[string]struct {
		env  []string
		args []string
		want string
	}{
		"no BASE on main": {nil, nil, "BASE is required outside a release-M.N branch"},
		"bad FORMAT":      {[]string{"BASE=v0.1.0", "FORMAT=xml"}, nil, "FORMAT must be md or json"},
		"bad DRY":         {[]string{"BASE=v0.1.0", "DRY=yes"}, nil, "DRY must be 1 or empty"},
		"bad TAGS":        {[]string{"BASE=v0.1.0", "TAGS=a b"}, nil, "TAGS must be a comma-separated list"},
		"unknown BASE":    {[]string{"BASE=v9.9.9"}, nil, "BASE 'v9.9.9' is not a commit"},
		"unknown module":  {[]string{"BASE=v0.1.0", "MODULES=nope"}, nil, "MODULES entry 'nope' is not in GO_MODULES"},
		"argument":        {[]string{"BASE=v0.1.0"}, []string{"gate"}, "usage:"},
	} {
		t.Run(name, func(t *testing.T) {
			res := r.Run("api-report.sh", tc.env, tc.args...)
			assert.Equal(t, 2, res.Code, res.Stderr)
			assert.Contains(t, res.Stderr, "api-report.sh: ")
			assert.Contains(t, res.Stderr, tc.want)
		})
	}
}

func TestCheckGomod(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	before, worktrees := r.OriginRefs(), r.Git("worktree", "list", "--porcelain")
	res := r.Run("check-gomod.sh", []string{"DRY=1"})
	assert.Equal(t, 0, res.Code, res.Stderr)
	assert.Equal(t, "check-gomod.sh: ok\n", res.Stdout)
	assertReadOnly(t, r, before, worktrees)

	goLine := strings.TrimPrefix(runtime.Version(), "go")
	r.WriteFiles(map[string]string{
		scripttest.ToolDir + "/go.mod": "module " + root + "/" + scripttest.ToolDir + "\n\n" + // 1-2
			"go " + goLine + "\n\n" + // 3-4
			"toolchain go" + goLine + "\n\n" + // 5-6
			"require " + lib + " v0.0.0-00010101000000-000000000000\n\n" + // 7-8
			"replace " + lib + " => ../../" + scripttest.LibDir + "\n", // 9
		scripttest.LibDir + "/go.mod": "module " + lib + "\n\n" + // 1-2
			"go " + goLine + "\n\n" + // 3-4
			"require " + root + " v0.1.0\n\n" + // 5-6
			"replace " + root + " => ../" + scripttest.LibDir + "\n", // 7
	})
	res = r.Run("check-gomod.sh", nil)
	assert.Equal(t, 1, res.Code, res.Stderr)
	tool := scripttest.ToolDir + "/go.mod"
	assert.Equal(t, strings.Join([]string{
		scripttest.LibDir + "/go.mod:7: replace of " + root + " points to ../lib, not to the directory .",
		tool + ":7: placeholder require " + lib + " v0.0.0-00010101000000-000000000000",
		tool + ":1: requires " + root + " without a local replace",
		tool + ":5: toolchain line is not allowed",
		"check-gomod.sh: 4 problem(s) in the go.mod files",
	}, "\n")+"\n", res.Stderr)
}
