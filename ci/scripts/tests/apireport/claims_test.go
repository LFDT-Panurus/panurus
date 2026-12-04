/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package apireport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withTools returns a synthetic repository with apidiff on PATH and no tags.
func withTools(t *testing.T) *scripttest.Repo {
	t.Helper()
	r := scripttest.New(t)
	r.Env = append(r.Env, "PATH="+toolsBin+string(os.PathListSeparator)+envValue(r.Env, "PATH"))

	return r
}

func removeFiles(t *testing.T, r *scripttest.Repo, names ...string) {
	t.Helper()
	for _, n := range names {
		require.NoError(t, os.Remove(filepath.Join(r.Dir, filepath.FromSlash(n))))
	}
}

func messages(changes []change) []string {
	out := make([]string, 0, len(changes))
	for _, c := range changes {
		out = append(out, c.Message)
	}

	return out
}

// TestUncommittedChangesIgnored checks that staged, unstaged and untracked changes take no part (A1).
func TestUncommittedChangesIgnored(t *testing.T) {
	t.Parallel()
	r := setup(t, nil)
	r.WriteFiles(map[string]string{"added.go": "package panurus\n\n// Added is new.\nfunc Added() {}\n"})
	r.Commit("feat: add Added")

	// Unstaged: panurus.go loses FSC. Staged: staged.go. Untracked: untracked.go.
	r.WriteFiles(map[string]string{
		"panurus.go":   "// Package panurus is the synthetic root package.\npackage panurus\n",
		"staged.go":    "package panurus\n\n// Staged is staged.\nfunc Staged() {}\n",
		"untracked.go": "package panurus\n\n// Untracked is untracked.\nfunc Untracked() {}\n",
	})
	r.Git("add", "staged.go")
	status := r.Git("status", "--porcelain")
	before := r.OriginRefs()

	changes := report(t, r, "BASE=v0.1.0", "MODULES=.")
	assert.Equal(t, []change{{Module: root, Package: root, Kind: "compatible", Message: "Added: added"}}, changes)
	assert.Equal(t, status, r.Git("status", "--porcelain"))
	r.AssertNoWrites(before)
}

// TestDefaultBasePrev checks that BASE defaults to PREV on release-M.N (A2).
func TestDefaultBasePrev(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		branch string
		tags   []string // tags created, in order, each on a new commit
		want   string
	}{
		"latest final line tag":   {"0.1", []string{"v0.1.0", "v0.1.1"}, "v0.1.1"},
		"RC of the line excluded": {"0.1", []string{"v0.1.0", "v0.1.1", "v0.1.2-rc.1"}, "v0.1.1"},
		"no line tag: highest final root tag below vM.N.0": {
			"0.2", []string{"v0.1.9", "v0.1.10", "v0.2.0-rc.1", "v0.3.0"}, "v0.1.10",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := withTools(t)
			r.ReleaseBranch(tc.branch)
			for i, tag := range tc.tags {
				fn := "F" + string(rune('A'+i))
				r.WriteFiles(map[string]string{"f.go": "package panurus\n\n// " + fn + " is new.\nfunc " + fn + "() {}\n"})
				r.Commit("feat: " + tag)
				r.Tag(tag, "HEAD")
			}
			r.WriteFiles(map[string]string{"head.go": "package panurus\n\n// Head is new.\nfunc Head() {}\n"})
			r.Commit("feat: head")

			res := r.Run("api-report.sh", []string{"MODULES=."})
			require.Equal(t, 0, res.Code, res.Stderr)
			assert.Contains(t, res.Stdout, "Base: `"+tc.want+"`.")
		})
	}

	t.Run("no PREV", func(t *testing.T) {
		t.Parallel()
		r := withTools(t)
		r.ReleaseBranch("0.1")
		res := r.Run("api-report.sh", []string{"MODULES=."})
		assert.Equal(t, 2, res.Code, res.Stderr)
		assert.Contains(t, res.Stderr, "BASE: no PREV for release-0.1")
	})
}

// TestPassEnvironments checks GOOS=linux on both passes, CGO_ENABLED=0 on the default one,
// and CGO_ENABLED=1 with -tags=pkcs11 on the other (A4).
func TestPassEnvironments(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"linux.go":    "//go:build linux\n\npackage panurus\n\n// Linux goes away.\nfunc Linux() {}\n",
		"notlinux.go": "//go:build !linux\n\npackage panurus\n\n// NotLinux goes away.\nfunc NotLinux() {}\n",
		"cgodef.go":   "//go:build cgo && !pkcs11\n\npackage panurus\n\n// CgoDefault goes away.\nfunc CgoDefault() {}\n",
		"nocgodef.go": "//go:build !cgo && !pkcs11\n\npackage panurus\n\n// NoCgoDefault goes away.\nfunc NoCgoDefault() {}\n",
		"cgop11.go":   "//go:build cgo && pkcs11\n\npackage panurus\n\n// CgoP11 goes away.\nfunc CgoP11() {}\n",
		"nocgop11.go": "//go:build !cgo && pkcs11\n\npackage panurus\n\n// NoCgoP11 goes away.\nfunc NoCgoP11() {}\n",
	}
	r := setup(t, files)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	removeFiles(t, r, names...)
	r.Commit("refactor: remove the pass probes")

	assert.ElementsMatch(t, []string{"Linux: removed", "NoCgoDefault: removed", "CgoP11: removed"},
		messages(report(t, r, "BASE=v0.1.0", "MODULES=.")))
}

// TestTagsBothPasses checks that a comma list in TAGS reaches both passes (A5, A13).
func TestTagsBothPasses(t *testing.T) {
	t.Parallel()
	r := setup(t, map[string]string{
		"def.go": "//go:build extra && more && !pkcs11\n\npackage panurus\n\n// Def goes away.\nfunc Def() {}\n",
		"p11.go": "//go:build extra && more && pkcs11\n\npackage panurus\n\n// P11 goes away.\nfunc P11() {}\n",
	})
	removeFiles(t, r, "def.go", "p11.go")
	r.Commit("refactor: remove Def and P11")

	assert.Empty(t, report(t, r, "BASE=v0.1.0", "MODULES=."))
	assert.Empty(t, report(t, r, "BASE=v0.1.0", "MODULES=.", "TAGS=extra"))
	assert.ElementsMatch(t, []string{"Def: removed", "P11: removed"},
		messages(report(t, r, "BASE=v0.1.0", "MODULES=.", "TAGS=extra,more")))
}

// TestToolAndInputErrors checks exit 2 on a missing tool and on bad input (A7).
func TestToolAndInputErrors(t *testing.T) {
	t.Parallel()
	r := setup(t, nil)
	bin := t.TempDir()
	for _, tool := range []string{"git", "go", "jq"} {
		path := lookPath(t, r, tool)
		require.NoError(t, os.Symlink(path, filepath.Join(bin, tool)))
	}
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"missing apidiff": {[]string{"BASE=v0.1.0", "PATH=" + bin}, "required tool 'apidiff' not found on PATH"},
		"bad HEAD":        {[]string{"BASE=v0.1.0", "HEAD=nope"}, "HEAD 'nope' is not a commit"},
		"empty MODULES":   {[]string{"BASE=v0.1.0", "MODULES= "}, "MODULES is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			res := r.Run("api-report.sh", tc.env)
			assert.Equal(t, 2, res.Code, res.Stderr)
			assert.Contains(t, res.Stderr, tc.want)
			assert.Empty(t, res.Stdout)
		})
	}
}

func lookPath(t *testing.T, r *scripttest.Repo, tool string) string {
	t.Helper()
	out := strings.TrimSpace(r.Cmd("", nil, "bash", "-c", "command -v "+tool))
	require.NotEmpty(t, out, tool)

	return out
}

// TestFilterPackages checks which package names are filtered and the <details> block (A8).
func TestFilterPackages(t *testing.T) {
	t.Parallel()
	pkgs := map[string]bool{
		"mock": true, "mocks": true, "fake": true, "fakes": true, "testutils": true, "x/mock": true,
		"mockery": false, "testutil": false, "fakery": false,
		"ci/scripts": true, "ci/scripts/tests/probe": true, "ci/scriptsx": false, "cix/scripts": false,
	}
	base := map[string]string{}
	head := map[string]string{}
	for p := range pkgs {
		name := p[strings.LastIndex(p, "/")+1:]
		head[p+"/doc.go"] = "// Package " + name + " is a probe.\npackage " + name + "\n"
		base[p+"/doc.go"] = head[p+"/doc.go"] + "\n// Gone goes away.\nfunc Gone() {}\n"
	}
	r := setup(t, base)
	r.WriteFiles(head)
	r.Commit("refactor: remove Gone")

	changes := report(t, r, "BASE=v0.1.0", "MODULES=.")
	got := map[string]bool{}
	for _, c := range changes {
		assert.Equal(t, "incompatible", c.Kind)
		got[strings.TrimPrefix(c.Package, root+"/")] = c.Filtered
	}
	assert.Equal(t, pkgs, got)

	res := r.Run("api-report.sh", []string{"BASE=v0.1.0", "MODULES=."})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "<details><summary>Filtered changes (8)</summary>\n")
	details := res.Stdout[strings.Index(res.Stdout, "<details>"):]
	visible := res.Stdout[:strings.Index(res.Stdout, "<details>")]
	for p, filtered := range pkgs {
		if filtered {
			assert.Contains(t, details, "- `"+root+"/"+p+"` (incompatible)")
			assert.NotContains(t, visible, "`"+root+"/"+p+"`\n")
		} else {
			assert.Contains(t, visible, "#### `"+root+"/"+p+"`\n")
		}
	}
}

// TestCIScriptsTestPackageFiltered checks that a new package under ci/scripts, which holds test code only,
// is filtered and is not counted as a compatible change (issue 2940).
func TestCIScriptsTestPackageFiltered(t *testing.T) {
	t.Parallel()
	r := setup(t, nil)
	r.WriteFiles(map[string]string{
		"ci/scripts/tests/probe/probe_test.go": "package probe\n\nimport \"testing\"\n\nfunc TestProbe(t *testing.T) {}\n",
		"ci/scripts/tests/probe/doc.go":        "// Package probe is a probe.\npackage probe\n",
		"added.go":                             "package panurus\n\n// Added is new.\nfunc Added() {}\n",
	})
	r.Commit("feat: add probe")

	got := map[string]bool{}
	for _, c := range report(t, r, "BASE=v0.1.0", "MODULES=.") {
		got[c.Message] = c.Filtered
	}
	assert.Equal(t, map[string]bool{
		"Added: added": false,
		"package " + root + "/ci/scripts/tests/probe: added": true,
	}, got)
}

// TestIntegrationTestHelpersFiltered checks that Test* helpers are filtered in integration only (A9).
func TestIntegrationTestHelpersFiltered(t *testing.T) {
	t.Parallel()
	makefile := "GO_MODULES := integration " + strings.Join(scripttest.Modules, " ") + "\nTIDY_GO_MODULES := $(GO_MODULES)\n"
	integ := root + "/integration"
	goMod := "module " + integ + "\n\ngo 1.20\n"
	keep := "// Package integration is a probe.\npackage integration\n\n// TestNet is a network.\ntype TestNet struct{}\n\n// Net is a network.\ntype Net struct{}\n"
	nwoHead := "// Package nwo is a probe.\npackage nwo\n"
	r := setup(t, map[string]string{
		"Makefile":                  makefile,
		"integration/go.mod":        goMod,
		"integration/helpers.go":    keep + "\n// TestHelper goes away.\nfunc TestHelper() {}\n\n// Helper goes away.\nfunc Helper() {}\n\n// Start goes away.\nfunc (*TestNet) Start() {}\n\n// TestStop goes away.\nfunc (Net) TestStop() {}\n",
		"integration/nwo/nwo.go":    nwoHead + "\n// TestNWO goes away.\nfunc TestNWO() {}\n",
		scripttest.LibDir + "/t.go": "package lib\n\n// TestLib goes away.\nfunc TestLib() {}\n",
	})
	// The tag set has no integration tag: use the commit as BASE.
	baseSHA := r.Git("rev-parse", "HEAD")
	r.WriteFiles(map[string]string{"integration/helpers.go": keep, "integration/nwo/nwo.go": nwoHead})
	removeFiles(t, r, scripttest.LibDir+"/t.go")
	r.Commit("refactor: remove helpers")

	got := map[string]bool{}
	for _, c := range report(t, r, "BASE="+baseSHA, "MODULES=integration "+scripttest.LibDir) {
		got[c.Message] = c.Filtered
	}
	assert.Equal(t, map[string]bool{
		"TestHelper: removed":       true,
		"(*TestNet).Start: removed": true,
		"./nwo.TestNWO: removed":    true,
		"Helper: removed":           false,
		"Net.TestStop: removed":     false,
		"TestLib: removed":          false,
	}, got)
}

// TestTightenedConstraintNotReported pins the documented blind spot (A11).
func TestTightenedConstraintNotReported(t *testing.T) {
	t.Parallel()
	r := setup(t, map[string]string{"g.go": "package panurus\n\n// G is generic.\nfunc G[T any](T) {}\n"})
	r.WriteFiles(map[string]string{"g.go": "package panurus\n\n// G is generic.\nfunc G[T comparable](T) {}\n"})
	r.Commit("refactor: tighten G")

	assert.Empty(t, report(t, r, "BASE=v0.1.0", "MODULES=."))
}

// TestRootTagBaseUsesSubmoduleTags checks that with a root-tag BASE a submodule uses <dir>/BASE (A12).
func TestRootTagBaseUsesSubmoduleTags(t *testing.T) {
	t.Parallel()
	r := setup(t, map[string]string{scripttest.LibDir + "/extra.go": "package lib\n\n// Extra goes away.\nfunc Extra() {}\n"})
	r.Tag(scripttest.LibDir+"/v0.2.0", "HEAD")
	removeFiles(t, r, scripttest.LibDir+"/extra.go")
	r.Commit("refactor(lib): remove Extra")
	// The root tag is on HEAD: a submodule using the root tag's commit would show no change.
	r.Tag("v0.2.0", "HEAD")

	assert.Equal(t, []change{{Module: lib, Package: lib, Kind: "incompatible", Message: "Extra: removed"}},
		report(t, r, "BASE=v0.2.0", "MODULES=. "+scripttest.LibDir))
}

// TestApidiffFailedReported checks that a module whose base does not build gets an
// apidiff-failed record, that the report exits 0, and that the other modules are reported.
func TestApidiffFailedReported(t *testing.T) {
	t.Parallel()
	r := setup(t, map[string]string{scripttest.LibDir + "/bad.go": "package lib\n\n// Bad does not build.\nfunc Bad() { undefinedFunc() }\n"})
	removeFiles(t, r, scripttest.LibDir+"/bad.go")
	r.WriteFiles(map[string]string{"added.go": "package panurus\n\n// Added is new.\nfunc Added() {}\n"})
	r.Commit("feat: add Added, fix lib")

	changes := report(t, r, "BASE=v0.1.0", "MODULES=. "+scripttest.LibDir)
	require.Len(t, changes, 2)
	assert.Equal(t, change{Module: root, Package: root, Kind: "compatible", Message: "Added: added"}, changes[0])
	failed := changes[1]
	assert.Equal(t, change{Module: lib, Package: lib, Kind: "apidiff-failed"}, change{Module: failed.Module, Package: failed.Package, Kind: failed.Kind})
	assert.True(t, strings.HasPrefix(failed.Message, "apidiff failed on the base of the default pass:\n"), failed.Message)
	assert.Contains(t, failed.Message, "undefinedFunc")

	res := r.Run("api-report.sh", []string{"BASE=v0.1.0", "MODULES=. " + scripttest.LibDir, "GITHUB_ACTIONS="})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "## "+lib+"\n\n**apidiff failed**: apidiff failed on the base of the default pass:\n\n```text\n")
	assert.NotContains(t, res.Stdout, "## "+lib+"\n\nNo API changes.")
	assert.Contains(t, res.Stdout, "- Added: added\n")
	assert.NotContains(t, res.Stderr, "::warning::")

	res = r.Run("api-report.sh", []string{"BASE=v0.1.0", "MODULES=. " + scripttest.LibDir, "GITHUB_ACTIONS=true"})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stderr, "::warning::api-report.sh: apidiff failed for "+scripttest.LibDir+"; see the report\n")
}

// TestModuleRemovedReported checks the incompatible "module removed" record of a module that
// leaves GO_MODULES, or that keeps its entry but loses its go.mod.
func TestModuleRemovedReported(t *testing.T) {
	t.Parallel()
	removedRec := change{Module: lib, Package: lib, Kind: "incompatible", Message: "module removed"}

	t.Run("left GO_MODULES", func(t *testing.T) {
		t.Parallel()
		r := setup(t, nil)
		r.WriteFiles(map[string]string{"Makefile": "GO_MODULES := . " + scripttest.ToolDir + "\n"})
		r.Commit("chore: drop lib from GO_MODULES")

		// Reported whatever MODULES selects.
		assert.Equal(t, []change{removedRec}, report(t, r, "BASE=v0.1.0", "MODULES=."))
		res := r.Run("api-report.sh", []string{"BASE=v0.1.0", "MODULES=."})
		require.Equal(t, 0, res.Code, res.Stderr)
		assert.Contains(t, res.Stdout, "## "+lib+"\n\n### Incompatible changes\n\n#### `"+lib+"`\n\n- module removed\n")
	})

	t.Run("no go.mod at HEAD", func(t *testing.T) {
		t.Parallel()
		r := setup(t, nil)
		removeFiles(t, r, scripttest.LibDir+"/go.mod")
		r.Commit("chore: lib joins the root module")

		assert.Equal(t, []change{removedRec}, report(t, r, "BASE=v0.1.0", "MODULES="+scripttest.LibDir))
	})

	t.Run("no go.mod at HEAD or BASE", func(t *testing.T) {
		t.Parallel()
		r := setup(t, nil)
		r.WriteFiles(map[string]string{"Makefile": "GO_MODULES := . " + scripttest.LibDir + " " + scripttest.ToolDir + " nomod\n", "nomod/x.txt": "x\n"})
		r.Commit("chore: add nomod")

		res := r.Run("api-report.sh", []string{"BASE=v0.1.0", "MODULES=nomod"})
		assert.Equal(t, 2, res.Code, res.Stderr)
		assert.Contains(t, res.Stderr, "nomod: no go.mod with a module line at HEAD or at v0.1.0")
	})
}
