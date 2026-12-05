/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package release_test tests ci/scripts/release.sh against the synthetic repository of scripttest.
package release_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	script = "release.sh"
	branch = "release-0.29"
	rc1    = "v0.29.0-rc.1"
	scopes = "github.com\n  ✓ Logged in to github.com account rel (keyring)\n  - Token scopes: 'gist', 'project', 'read:org', 'repo', 'workflow'\n"
	// milestones is the milestones query of release.sh.
	milestones = "repos/LFDT-Panurus/panurus/milestones?state=open&per_page=100"
)

func TestMain(m *testing.M) { os.Exit(scripttest.Main(m)) }

// fixture returns a synthetic repository ready to release from release-0.29:
// v0.28.0 is released, release-0.29 is cut, and the fake gh answers that every Phase 0 check passes.
// Call writeNotes before the run: release.sh needs the uncommitted notes of its version.
func fixture(t *testing.T) *scripttest.Repo {
	t.Helper()
	r := scripttest.New(t)
	r.TagAll("v0.28.0", "HEAD")
	r.CommitPR("feat(lib): add X", 10)
	r.Push("main")
	r.ReleaseBranch("0.29")
	greenGH(r)

	return r
}

func notesPath(version string) string { return "docs/releases/" + version + ".md" }

func notesContent(version string) string {
	return "# " + version + "\n\nFSC: " + scripttest.FSCVersion + "\n"
}

// writeNotes writes the release notes of version to the working tree, uncommitted, as make changelog does.
func writeNotes(r *scripttest.Repo, version string) {
	r.WriteFiles(map[string]string{notesPath(version): notesContent(version)})
}

func currentBranch(r *scripttest.Repo) string { return r.Git("symbolic-ref", "--short", "HEAD") }

func greenGH(r *scripttest.Repo) {
	r.GH.On("[]", "pr", "list")
	r.GH.On("[]", "api")
	r.GH.Fail(1, "release not found\n", "release", "view")
	// Another host with an invalid token must not fail the github.com check.
	r.GH.Fail(1, "X Failed to log in to other.example\n", "auth", "status")
	r.GH.On(scopes, "auth", "status", "--hostname", "github.com")
	r.GH.On(`[{"title":"v0.28.1"},{"title":"v0.29.0"},{"title":"v0.29.1"}]`, "api", milestones)
}

func edit(t *testing.T, r *scripttest.Repo, name, old, repl string) {
	t.Helper()
	root, err := os.OpenRoot(r.Dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	data, err := root.ReadFile(name)
	require.NoError(t, err)
	require.Contains(t, string(data), old)
	require.NoError(t, root.WriteFile(name, []byte(strings.Replace(string(data), old, repl, 1)), 0o600))
}

func commitPush(r *scripttest.Repo, subject string) string {
	sha := r.Commit(subject)
	r.Push(currentBranch(r))

	return sha
}

type refusal struct {
	name    string
	version string
	env     []string
	// envf returns more env entries; it runs after setup.
	envf  func(t *testing.T, r *scripttest.Repo) []string
	args  []string
	setup func(t *testing.T, r *scripttest.Repo)
	// noNotes skips writeNotes before the run.
	noNotes bool
	want    string
	notWant string
	code    int
}

func TestPhase0Refusals(t *testing.T) {
	t.Parallel()
	cases := []refusal{
		{name: "usage: bad VERSION", version: "0.29.0", want: "usage error: VERSION must match", code: 2},
		{name: "usage: leading zero", version: "v0.029.0", want: "usage error: VERSION must match", code: 2},
		{name: "usage: DRY value", env: []string{"DRY=yes"}, want: "usage error: DRY must be 1", code: 2},
		{name: "usage: RC zero", version: "v0.29.0-rc.0", want: "usage error: VERSION must match", code: 2},
		{name: "usage: RC of a patch", version: "v0.29.1-rc.1", want: "usage error: an RC is vM.N.0-rc.K", code: 2},
		{name: "usage: YES value", env: []string{"YES=y"}, want: "usage error: YES must be 1", code: 2},
		{name: "usage: POLL_INTERVAL value", env: []string{"POLL_INTERVAL=5s"}, want: "usage error: POLL_INTERVAL must be a positive number of seconds, got '5s'", code: 2},
		{name: "usage: POLL_TIMEOUT zero", env: []string{"POLL_TIMEOUT=0"}, want: "usage error: POLL_TIMEOUT must be a positive number of seconds", code: 2},
		{name: "usage: DISPATCH_TIMEOUT value", env: []string{"DISPATCH_TIMEOUT=-1"}, want: "usage error: DISPATCH_TIMEOUT must be a positive number of seconds", code: 2},
		{name: "usage: argument", args: []string{"v0.29.0-rc.1"}, want: "usage error: release.sh takes no arguments; set VERSION, DRY and YES", code: 2},
		{name: "gh not logged in", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.Fail(1, "You are not logged into any GitHub hosts.\n", "auth", "status", "--hostname", "github.com")
		}, want: "gh is not logged in to github.com: You are not logged into any GitHub hosts."},
		{name: "gh repo scope", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On("  - Token scopes: 'project', 'workflow'\n", "auth", "status")
		}, want: "lacks the repo scope"},
		{name: "gh workflow scope", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On("  - Token scopes: 'project', 'repo'\n", "auth", "status")
		}, want: "lacks the workflow scope"},
		{name: "gh project scope", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On("  - Token scopes: 'repo', 'workflow'\n", "auth", "status")
		}, want: "lacks the project scope"},
		{name: "origin is another repository", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("remote", "set-url", "origin", "git@github.com:LFDT-Panurus/panurus-fork.git")
		}, want: "origin is git@github.com:LFDT-Panurus/panurus-fork.git, not LFDT-Panurus/panurus; release.sh pushes and reads tags on origin"},
		{name: "no signing key", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Cmd("", nil, "git", "config", "--global", "--unset", "user.signingkey")
		}, want: "git config user.signingkey is unset; release.sh signs the tags"},
		{name: "GOPRIVATE set", env: []string{"GOPRIVATE=example.com"}, want: "GOPRIVATE is set"},
		{name: "GONOPROXY set", env: []string{"GONOPROXY=example.com"}, want: "GONOPROXY is set"},
		{name: "GOINSECURE set", env: []string{"GOINSECURE=example.com"}, want: "GOINSECURE is set"},
		{name: "GOFLAGS set", env: []string{"GOFLAGS=-mod=mod"}, want: "GOFLAGS is set"},
		{name: "GONOSUMDB set", env: []string{"GONOSUMDB=example.com"}, want: "GONOSUMDB is set"},
		{name: "no release branch on origin", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("push", "-q", "origin", "--delete", branch)
		}, want: "origin has no branch release-0.29"},
		{name: "GO_MODULES dir without go.mod", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			edit(t, r, "Makefile", "GO_MODULES := . lib cmd/tool", "GO_MODULES := . lib cmd/tool extra")
			commitPush(r, "chore: list extra")
		}, want: "GO_MODULES lists extra, but HEAD has no extra/go.mod"},
		{name: "no GO_MODULES line", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			edit(t, r, "Makefile", "GO_MODULES := . lib cmd/tool\n", "MODS := . lib cmd/tool\n")
			commitPush(r, "chore: rename GO_MODULES")
		}, want: "no GO_MODULES := line in the Makefile at HEAD"},
		{name: "invalid GO_MODULES entry", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			edit(t, r, "Makefile", "GO_MODULES := . lib cmd/tool", "GO_MODULES := . lib cmd/tool ../x")
			commitPush(r, "chore: bad entry")
		}, want: "invalid GO_MODULES entry '../x'"},
		{name: "duplicate GO_MODULES entry", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			edit(t, r, "Makefile", "GO_MODULES := . lib cmd/tool", "GO_MODULES := . lib cmd/tool lib")
			commitPush(r, "chore: duplicate entry")
		}, want: "duplicate GO_MODULES entry 'lib' in the Makefile at HEAD"},
		{name: "go line with two parts", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			goLine := r.Cmd("", nil, "go", "mod", "edit", "-json")
			var m struct{ Go string }
			require.NoError(t, json.Unmarshal([]byte(goLine), &m))
			edit(t, r, "go.mod", "go "+m.Go+"\n", "go 1.27\n")
			commitPush(r, "chore: two-part go line")
		}, want: "needs three parts"},
		{name: "wrong branch", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("checkout", "-q", "main")
		}, want: "is released from release-0.29"},
		{name: "extra untracked file next to the notes", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{"stray.txt": "x\n"})
		}, want: "the working tree is not clean; only an uncommitted docs/releases/v0.29.0-rc.1.md may be present"},
		{name: "tracked change next to the notes", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{"Makefile": r.Git("show", "HEAD:Makefile") + "\n# local edit\n"})
		}, want: "the working tree is not clean; only an uncommitted docs/releases/v0.29.0-rc.1.md may be present"},
		{name: "notes of another version", noNotes: true, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			writeNotes(r, "v0.29.0")
		}, want: "the working tree is not clean"},
		{name: "HEAD ahead of origin", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.CommitPR("fix: local only", 30)
		}, want: "is not origin/release-0.29"},
		{name: "go.mod outside GO_MODULES", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{"extra/go.mod": "module " + scripttest.RootPath + "/extra\n\ngo 1.20\n"})
			commitPush(r, "chore: stray module")
		}, want: "extra/go.mod is outside GO_MODULES"},
		{name: "wrong module line", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			edit(t, r, "lib/go.mod", "module "+scripttest.RootPath+"/lib", "module example.com/lib")
			commitPush(r, "chore: rename lib")
		}, want: "lib/go.mod declares module 'example.com/lib'"},
		{name: "version skips", version: "v0.29.0-rc.2", want: "is not the next version of line 0.29 (highest used: none)"},
		{name: "version used", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Tag("cmd/tool/v0.29.0-rc.2", "HEAD")
			r.Push("cmd/tool/v0.29.0-rc.2")
		}, want: "highest used: v0.29.0-rc.2"},
		{name: "skipped patch version", version: "v0.29.2", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll("v0.29.0", "HEAD")
		}, want: "v0.29.2 is not the next version of line 0.29 (highest used: v0.29.0); expected one of: v0.29.1"},
		{name: "final after RC with Go change", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.WriteFiles(map[string]string{"fix.go": "package panurus\n\n// Fix is a fix.\nfunc Fix() {}\n"})
			commitPush(r, "[release-0.29] fix: fix Z (#40)")
		}, want: "release v0.29.0-rc.2 instead"},
		{name: "open release PR for another version", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On(`[{"title":"chore(release): v0.29.0-rc.2"}]`, "pr", "list", "--base", branch, "--state", "open")
		}, want: "open release PR for another version exists: chore(release): v0.29.0-rc.2"},
		{name: "goreleaser config version", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{".goreleaser.yaml": "version: 3\n"})
			commitPush(r, "chore: goreleaser v3 config")
		}, want: ".goreleaser.yaml of release-0.29 has version '3', but release.yml on main needs version 2"},
		{name: "gitattributes export-ignore", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{"lib/.gitattributes": "testdata export-ignore\n"})
			commitPush(r, "chore: attributes")
		}, want: "lib/.gitattributes uses export-ignore or export-subst"},
		{name: "gitattributes export-subst", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{".gitattributes": "version.go export-subst\n"})
			commitPush(r, "chore: attributes")
		}, want: ".gitattributes uses export-ignore or export-subst"},
		{name: "milestone missing", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On(`[{"title":"v0.29.0-rc.1"},{"title":"v0.29.1"}]`, "api", milestones)
		}, want: "milestone v0.29.0 is missing or closed; create it with gh api repos/LFDT-Panurus/panurus/milestones -f title=v0.29.0"},
		{name: "notes missing", noNotes: true, want: "docs/releases/v0.29.0-rc.1.md is missing; run make changelog VERSION=v0.29.0-rc.1 and leave it uncommitted"},
		{name: "another refusal wins over missing notes", noNotes: true, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On(`[]`, "api", milestones)
		}, want: "milestone v0.29.0 is missing or closed", notWant: "is missing; run make changelog"},
		{name: "notes already committed", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			writeNotes(r, rc1)
			commitPush(r, "docs(release): "+rc1+" notes")
		}, want: "docs/releases/v0.29.0-rc.1.md is already on release-0.29"},
		{name: "notes over the Release body cap", noNotes: true, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{notesPath(rc1): notesContent(rc1) + strings.Repeat("x", 125000) + "\n"})
		}, want: "docs/releases/v0.29.0-rc.1.md has " + strconv.Itoa(len(notesContent(rc1))+125001) + " bytes; a GitHub Release body takes at most 125000; shorten it"},
		{name: "tool git missing", envf: toolsWithout("git"), want: "required tool git is not on PATH"},
		{name: "tool go missing", envf: toolsWithout("go"), want: "required tool go is not on PATH"},
		{name: "tool jq missing", envf: toolsWithout("jq"), want: "required tool jq is not on PATH"},
		{name: "tool gh missing", envf: toolsWithout("gh"), want: "required tool gh is not on PATH"},
		{name: "GOPRIVATE in go env -w", envf: goEnvFile("GOPRIVATE=example.com"), want: "GOPRIVATE is set to 'example.com'; unset it in the environment and in go env -w"},
		{name: "GOFLAGS in go env -w", envf: goEnvFile("GOFLAGS=-mod=mod"), want: "GOFLAGS is set to '-mod=mod'"},
		{name: "no origin remote", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("remote", "remove", "origin")
		}, want: "the repository has no remote origin"},
		{name: "milestone query fails", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.Fail(1, "HTTP 500\n", "api", milestones)
		}, want: "gh api repos/LFDT-Panurus/panurus/milestones failed"},
		{name: "open PR query fails", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.Fail(1, "HTTP 500\n", "pr", "list", "--base", branch, "--state", "open")
		}, want: "gh pr list of open release-0.29 PRs failed"},
		{name: "release PR query fails", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.Fail(1, "HTTP 500\n", "pr", "list", "--head", "rel/"+rc1, "--state", "all")
		}, want: "gh pr list of release PRs failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			if c.setup != nil {
				c.setup(t, r)
			}
			runRefusal(t, r, c)
		})
	}
}

func runRefusal(t *testing.T, r *scripttest.Repo, c refusal) {
	t.Helper()
	if c.version == "" {
		c.version = rc1
	}
	if c.code == 0 {
		c.code = 1
	}
	if !c.noNotes {
		writeNotes(r, c.version)
	}
	env := append([]string{"VERSION=" + c.version, "YES=1"}, c.env...)
	if c.envf != nil {
		env = append(env, c.envf(t, r)...)
	}
	before := r.OriginRefs()
	res := r.Run(script, env, c.args...)
	assert.Equal(t, c.code, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stderr, "release.sh: phase 0: ")
	assertOwnLines(t, res.Stderr, "0")
	assert.Contains(t, res.Stderr, c.want)
	if c.notWant != "" {
		assert.NotContains(t, res.Stderr, c.notWant)
	}
	r.AssertNoWrites(before)
	assertNothingLeft(t, r)
}

// helperPath returns the scripttest helper binary, which sits in the first PATH directory of r.Env.
func helperPath(r *scripttest.Repo) string {
	for _, e := range r.Env {
		if p, ok := strings.CutPrefix(e, "PATH="); ok {
			return filepath.Join(filepath.SplitList(p)[0], "scripttest-helper")
		}
	}

	return "scripttest-helper"
}

// assertNothingLeft checks that the run left no temporary directory, worktree or rel/ branch.
func assertNothingLeft(t *testing.T, r *scripttest.Repo) {
	t.Helper()
	assertNoTemp(t, r)
	assert.Empty(t, r.Git("branch", "--list", "rel/*"), "rel/ branch left behind")
}

// assertNoTemp checks that the run left no temporary directory and no worktree.
func assertNoTemp(t *testing.T, r *scripttest.Repo) {
	t.Helper()
	for _, e := range r.Env {
		if dir, ok := strings.CutPrefix(e, "TMPDIR="); ok {
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Empty(t, entries, "temporary files left in TMPDIR")
		}
	}
	assert.Equal(t, r.Dir, strings.Fields(r.Git("worktree", "list"))[0])
	assert.Len(t, strings.Split(r.Git("worktree", "list"), "\n"), 1, "worktree left behind")
}

// TestPhase0Accepts runs DRY=1 through Phases 0 and 1 in states that Phase 0 must accept.
func TestPhase0Accepts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		version string
		setup   func(t *testing.T, r *scripttest.Repo)
	}{
		{name: "final after RC with only release commits and reverts", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.WriteFiles(map[string]string{"x.go": "package panurus\n\n// X is part of an abandoned release.\nfunc X() {}\n"})
			commitPush(r, "chore(release): v0.29.0-rc.2: bump library requires")
			r.Git("revert", "--no-edit", "HEAD")
			r.Push(branch)
		}},
		{name: "final after RC with only a tools/ change", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.WriteFiles(map[string]string{
				"tools/go.mod":   "module " + scripttest.RootPath + "/tools\n\ngo 1.20\n",
				"tools/tools.go": "//go:build tools\n\npackage tools\n",
			})
			commitPush(r, "[release-0.29] build: bump a tool (#41)")
		}},
		{name: "final after RC with only a cmd/profiler change", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.WriteFiles(map[string]string{
				"cmd/profiler/go.mod":  "module " + scripttest.RootPath + "/cmd/profiler\n\ngo 1.20\n",
				"cmd/profiler/main.go": "// Command profiler is a dev tool.\npackage main\n\nfunc main() {}\n",
			})
			commitPush(r, "[release-0.29] build: change the profiler (#43)")
		}},
		{name: "final without RC", version: "v0.29.0"},
		{name: "dry run without a signing key", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Cmd("", nil, "git", "config", "--global", "--unset", "user.signingkey")
		}},
		{name: "cmd/profiler outside GO_MODULES", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{"cmd/profiler/go.mod": "module " + scripttest.RootPath + "/cmd/profiler\n\ngo 1.20\n"})
			commitPush(r, "[release-0.29] build: add the profiler (#42)")
		}},
		{name: "patch", version: "v0.29.1", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll("v0.29.0", "HEAD")
			r.CommitPR("[release-0.29] fix(lib): fix Y (#20)", 21)
			r.Push(branch)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			if c.setup != nil {
				c.setup(t, r)
			}
			writeNotes(r, c.version)
			before := r.OriginRefs()
			res := r.Run(script, []string{"VERSION=" + c.version, "DRY=1"})
			require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, "DRY=1: Phases 0 and 1 passed")
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
		})
	}
}

// TestFSCSupportWarning checks that Phase 0 warns, without refusing, when FSC no longer supports the FSC
// minor that the release branch requires (issue 2940).
func TestFSCSupportWarning(t *testing.T) {
	t.Parallel()
	tagsArg := "repos/hyperledger-labs/fabric-smart-client/tags?per_page=100"
	for name, tc := range map[string]struct {
		tags string // empty: no rule, gh fails
		want string // a line of stderr; empty: no FSC warning
	}{
		"not supported": {
			tags: `[{"name":"v0.31.0"},{"name":"v0.30.2"},{"name":"v0.9.0"}]`,
			want: "release.sh: WARNING: " + branch + " requires FSC " + scripttest.FSCVersion + ", which FSC no longer supports (FSC supports v0.30 and v0.31); line 0.29 gets no FSC fixes.",
		},
		"supported": {tags: `[{"name":"v0.10.0"},{"name":"v0.9.1"}]`},
		"cannot tell": {
			want: "release.sh: WARNING: cannot check whether FSC supports " + scripttest.FSCVersion,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			writeNotes(r, rc1)
			if tc.tags != "" {
				r.GH.On(tc.tags, "api", tagsArg)
			}

			res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1"})
			require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, "DRY=1: Phases 0 and 1 passed")
			if tc.want == "" {
				assert.NotContains(t, res.Stderr, "release.sh: WARNING: "+branch+" requires FSC")
				assert.NotContains(t, res.Stderr, "cannot check whether FSC")
			} else {
				assert.Contains(t, res.Stderr, tc.want)
			}
		})
	}
}

func TestDryFreshStart(t *testing.T) {
	t.Parallel()
	r := fixture(t)
	writeNotes(r, rc1)
	before := r.OriginRefs()
	head := r.Git("rev-parse", "HEAD")
	tags := r.Git("tag", "--list")

	res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1"})
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	out := res.Stdout
	assert.Contains(t, out, "state: start at Phase 0")
	// D, L, C and R, in this order.
	n := strings.Index(out, "DRY=1: commit docs(release): v0.29.0-rc.1 notes\n")
	l := strings.Index(out, "DRY=1: commit chore(release): v0.29.0-rc.1: bump library requires\n")
	c := strings.Index(out, "DRY=1: commit chore(release): v0.29.0-rc.1\n")
	rr := strings.Index(out, "DRY=1: commit chore(release): v0.29.0-rc.1: restore replaces\n")
	assert.True(t, n >= 0 && n < l && l < c && c < rr, "commit order D %d, L %d, C %d, R %d", n, l, c, rr)
	assert.Contains(t, out, "+++ b/docs/releases/v0.29.0-rc.1.md")
	assert.Contains(t, out, "Signed-off-by: Script Test <scripttest@example.com>")
	// L bumps lib; C drops the tool replaces and requires vX; R restores them.
	assert.Contains(t, out, "+require "+scripttest.RootPath+" "+rc1)
	assert.Contains(t, out, "-replace "+scripttest.RootPath+" => ../../")
	assert.Contains(t, out, "+replace "+scripttest.RootPath+" => ../../")
	assert.Contains(t, out, "+require "+scripttest.RootPath+"/lib "+rc1)
	assert.Contains(t, out, "+"+scripttest.RootPath+"/lib "+rc1+"/go.mod h1:")
	assert.Contains(t, out, "DRY=1: Phases 0 and 1 passed")

	r.AssertNoWrites(before)
	assertNothingLeft(t, r)
	assert.Equal(t, head, r.Git("rev-parse", "HEAD"))
	assert.Equal(t, tags, r.Git("tag", "--list"))
	assert.Equal(t, "?? "+notesPath(rc1), r.Git("status", "--porcelain", "--untracked-files=all"))
	for _, c := range r.GH.Calls() {
		assert.NotContains(t, c, "create")
	}
}

// TestDryModuleGraph checks that Phase 1 refuses an R whose module graph does not resolve with
// the proxy, as CI resolves it: lib requires lib2, and the tool replaces lib but not lib2. L
// bumps that require to vX, which the proxy serves only after the tag push.
func TestDryModuleGraph(t *testing.T) {
	t.Parallel()
	for _, replaced := range []bool{false, true} {
		t.Run("tool replaces lib2: "+strconv.FormatBool(replaced), func(t *testing.T) {
			t.Parallel()
			r := scripttest.New(t)
			lib2 := scripttest.RootPath + "/lib2"
			toolReplace := ""
			if replaced {
				toolReplace = "replace " + lib2 + " => ../../lib2\n"
			}
			edit(t, r, "Makefile", "GO_MODULES := . lib ", "GO_MODULES := . lib lib2 ")
			edit(t, r, scripttest.LibDir+"/go.mod", "\n\nreplace ", "\nrequire "+lib2+" "+scripttest.BaseVersion+"\n\nreplace "+lib2+" => ../lib2\nreplace ")
			edit(t, r, scripttest.ToolDir+"/go.mod", "replace "+scripttest.RootPath+"/lib ", toolReplace+"replace "+scripttest.RootPath+"/lib ")
			goLine := strings.TrimPrefix(runtime.Version(), "go")
			r.WriteFiles(map[string]string{
				"lib2/go.mod":    "module " + lib2 + "\n\ngo " + goLine + "\n",
				"lib2/lib2.go":   "// Package lib2 is a second synthetic library.\npackage lib2\n\n// Name returns the name.\nfunc Name() string { return \"lib2\" }\n",
				"lib/sub/sub.go": "// Package sub uses lib2.\npackage sub\n\nimport \"" + lib2 + "\"\n\n// Name returns the name of lib2.\nfunc Name() string { return lib2.Name() }\n",
			})
			r.Commit("chore: add lib2")
			r.TagAll("v0.28.0", "HEAD")
			r.Push("main")
			r.ReleaseBranch("0.29")
			greenGH(r)
			writeNotes(r, rc1)
			before := r.OriginRefs()

			res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1"})
			if replaced {
				require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
				assert.Contains(t, res.Stdout, "DRY=1: Phases 0 and 1 passed")
			} else {
				assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
				assert.Contains(t, res.Stderr, "module graph of "+scripttest.ToolDir+" does not resolve")
				assert.Contains(t, res.Stderr, "release.sh: phase 1: R: the module graph does not resolve with "+envValue(r, "RELEASE_PROXY"))
			}
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
		})
	}
}

// TestDryModuleGraphOfC checks that Phase 1 refuses a C whose module graph does not resolve
// (issue 2939). mid requires dep at a version that no proxy serves, as FSC integration required
// comm/host/libp2p at v0.0.0-00010101000000-000000000000. The tool replaces dep to a served
// version, which keeps go mod tidy, go build and the module graph of R passing. C drops that
// replace, so only the module graph check of C finds the problem.
func TestDryModuleGraphOfC(t *testing.T) {
	t.Parallel()
	const (
		dep = "example.com/dep"
		mid = "example.com/mid"
		bad = "v0.0.0-00010101000000-000000000000"
	)
	r := scripttest.New(t)
	goLine := strings.TrimPrefix(runtime.Version(), "go")
	src := t.TempDir()
	for name, files := range map[string]map[string]string{
		"dep": {"go.mod": "module " + dep + "\n\ngo " + goLine + "\n", "dep.go": "// Package dep is a third-party stub.\npackage dep\n"},
		"mid": {"go.mod": "module " + mid + "\n\ngo " + goLine + "\n\nrequire " + dep + " " + bad + "\n", "mid.go": "// Package mid is a third-party stub.\npackage mid\n"},
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(src, name), 0o700))
		for f, c := range files {
			require.NoError(t, os.WriteFile(filepath.Join(src, name, f), []byte(c), 0o600))
		}
	}
	r.Cmd("", nil, helperPath(r), "add", r.Proxy, dep, "v1.0.0", filepath.Join(src, "dep"))
	r.Cmd("", nil, helperPath(r), "add", r.Proxy, mid, "v1.0.0", filepath.Join(src, "mid"))
	r.WriteFiles(map[string]string{
		scripttest.ToolDir + "/main.go": "// Command tool is the synthetic tool.\npackage main\n\nimport (\n\t_ \"" + mid + "\"\n\n\t\"" +
			scripttest.RootPath + "/" + scripttest.LibDir + "\"\n)\n\nfunc main() { println(lib.FSC()) }\n",
	})
	edit(t, r, scripttest.ToolDir+"/go.mod", "replace "+scripttest.RootPath+" ",
		"require "+mid+" v1.0.0\n\nreplace "+dep+" => "+dep+" v1.0.0\n\nreplace "+scripttest.RootPath+" ")
	toolDir := filepath.Join(r.Dir, scripttest.ToolDir)
	r.Cmd(toolDir, []string{"GOWORK=off"}, "go", "mod", "tidy")
	r.Commit("chore: add third-party modules to the tool")
	r.TagAll("v0.28.0", "HEAD")
	r.Push("main")
	r.ReleaseBranch("0.29")
	greenGH(r)
	writeNotes(r, rc1)
	before := r.OriginRefs()

	res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1"})
	assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stderr, "release.sh: phase 1: C: the module graph of ")
	assert.Contains(t, res.Stderr, scripttest.ToolDir+" does not resolve without replaces")
	assert.Contains(t, res.Stderr, dep+"@"+bad)
	assert.NotContains(t, res.Stdout, "Phases 0 and 1 passed")
	r.AssertNoWrites(before)
	assertNothingLeft(t, r)
}

// releasePR builds commits with the release subjects on top of origin/release-0.29, pushes them
// as rel/<version> and refs/pull/<n>/head, and answers the release PR lookup.
// It returns the D, C and R SHAs.
func releasePR(t *testing.T, r *scripttest.Repo, version string, n int, state string) (string, string, string) {
	t.Helper()
	r.Git("checkout", "-q", "-b", "rel/"+version, "origin/"+branch)
	writeNotes(r, version)
	nn := r.Commit("docs(release): " + version + " notes")
	r.WriteFiles(map[string]string{"RELEASE.txt": "C\n"})
	c := r.Commit("chore(release): " + version)
	r.WriteFiles(map[string]string{"RELEASE.txt": "R\n"})
	rr := r.Commit("chore(release): " + version + ": restore replaces")
	r.Push("rel/"+version, "rel/"+version+":refs/pull/"+strconv.Itoa(n)+"/head")
	r.Git("checkout", "-q", branch)
	r.Git("branch", "-q", "-D", "rel/"+version)
	answerPR(r, version, n, state, rr, "D: "+nn+"\nC: "+c+"\nR: "+rr+"\n")

	return nn, c, rr
}

func answerPR(r *scripttest.Repo, version string, n int, state, head, body string) {
	pr := map[string]any{"number": n, "title": "chore(release): " + version, "state": state, "headRefOid": head, "body": body}
	if state == "MERGED" {
		pr["mergedAt"] = "2026-11-29T00:00:00Z"
	}
	data, _ := json.Marshal([]any{map[string]any{"number": n - 1, "title": "other", "state": "CLOSED"}, pr})
	r.GH.On(string(data), "pr", "list", "--base", branch, "--head", "rel/"+version, "--state", "all")
}

// rebaseMerge replays the commits of origin/rel/<version> onto release-0.29 with new SHAs and pushes it.
// GitHub records itself as the committer, so the merged commits never have the SHAs of the PR
// commits, also when the cherry-pick runs in the same second.
func rebaseMerge(r *scripttest.Repo, version string) {
	r.Git("-c", "user.name=GitHub", "-c", "user.email=noreply@github.com",
		"cherry-pick", "--allow-empty", "origin/"+branch+"..origin/rel/"+version)
	r.Push(branch)
}

const staleMsg = "release PR #7 is stale: its base or head changed; close it with gh pr close 7 --delete-branch, then follow release-guide.md, section 7"

func TestResumeStates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		version string
		setup   func(t *testing.T, r *scripttest.Repo)
		code    int
		want    []string
	}{
		{name: "partial tag set is burned", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Tag("lib/"+rc1, "HEAD")
			r.Push("lib/" + rc1)
		}, want: []string{"not the whole tag set on one commit; v0.29.0-rc.1 is burned (release-guide.md, section 7)"}},
		{name: "tag set on two commits is burned", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Tag(rc1, "HEAD")
			r.Tag("lib/"+rc1, "HEAD")
			r.Tag("cmd/tool/"+rc1, "HEAD^")
			r.Push(scripttest.TagSet(rc1)...)
		}, want: []string{"is burned"}},
		{name: "tag outside the tag set is burned", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.Tag("old/"+rc1, "HEAD")
			r.Push("old/" + rc1)
		}, want: []string{"not the whole tag set on one commit"}},
		{name: "gh release view error", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.GH.Fail(1, "HTTP 502: Bad Gateway\n", "release", "view", rc1)
		}, want: []string{"release.sh: phase 0: gh release view v0.29.0-rc.1 failed: HTTP 502: Bad Gateway"}},
		{name: "tags: no Release", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
		}, want: []string{"state: the tag set is on origin, no Release", "next: the Phase 3 proxy poll"}},
		{name: "draft Release", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.GH.On(`{"isDraft":true}`, "release", "view", rc1)
		}, want: []string{"state: draft Release exists",
			"review and publish the draft Release of v0.29.0-rc.1, and post in #panurus (release-guide.md, section 4)"}},
		{name: "draft Release of a final", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll("v0.29.0", "HEAD")
			r.GH.On(`{"isDraft":true}`, "release", "view", "v0.29.0")
		}, want: []string{"review and publish the draft Release of v0.29.0, close milestone v0.29.0, create v0.29.1, " +
			"and post in #panurus (release-guide.md, section 4)"}},
		{name: "published final", version: "v0.29.0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll("v0.29.0", "HEAD")
			r.GH.On(`{"isDraft":false}`, "release", "view", "v0.29.0")
		}, want: []string{"v0.29.0 complete"}},
		{name: "published RC", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.GH.On(`{"isDraft":false}`, "release", "view", rc1)
		}, want: []string{"v0.29.0-rc.1 complete"}},
		{name: "reverted release starts at Phase 0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			releasePR(t, r, rc1, 7, "MERGED")
			rebaseMerge(r, rc1)
			r.Git("revert", "--no-edit", "HEAD", "HEAD^", "HEAD~2")
			r.Push(branch)
		}, want: []string{"state: v0.29.0-rc.1 is reverted", "DRY=1: Phases 0 and 1 passed"}},
		{name: "reverted release with an open redo PR", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			releasePR(t, r, rc1, 7, "MERGED")
			rebaseMerge(r, rc1)
			r.Git("revert", "--no-edit", "HEAD", "HEAD^", "HEAD~2")
			r.Push(branch)
			r.Git("push", "-q", "origin", "--delete", "rel/"+rc1)
			releasePR(t, r, rc1, 8, "OPEN")
		}, want: []string{"state: release PR open and current", "release PR: https://github.com/LFDT-Panurus/panurus/pull/8"}},
		{name: "merged PR: no tags", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			releasePR(t, r, rc1, 7, "MERGED")
			rebaseMerge(r, rc1)
		}, want: []string{"state: release PR #7 merged, no tags", "DRY=1: the trees match and no tag exists; next: tag v0.29.0-rc.1 lib/v0.29.0-rc.1 cmd/tool/v0.29.0-rc.1 on"}},
		{name: "merged PR: tree differs", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			releasePR(t, r, rc1, 7, "MERGED")
			r.WriteFiles(map[string]string{"RELEASE.txt": "changed\n"})
			r.Commit("chore(release): " + rc1)
			r.WriteFiles(map[string]string{"RELEASE.txt": "R\n"})
			r.Commit("chore(release): " + rc1 + ": restore replaces")
			r.Push(branch)
		}, want: []string{"release.sh: phase 3: the merged C", "has another tree than the reviewed C", "(release-guide.md, section 7)"}},
		{name: "merged PR: head moved", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			_, _, rr := releasePR(t, r, rc1, 7, "MERGED")
			rebaseMerge(r, rc1)
			r.Push("+" + r.Git("rev-parse", "HEAD") + ":refs/pull/7/head")
			require.NotEqual(t, rr, r.Git("rev-parse", "HEAD"))
		}, want: []string{"release.sh: phase 3: refs/pull/7/head is", "; revert the release (release-guide.md, section 7)"}},
		{name: "open PR: current", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			releasePR(t, r, rc1, 7, "OPEN")
		}, want: []string{"state: release PR open and current", "release PR: https://github.com/LFDT-Panurus/panurus/pull/7"}},
		{name: "open PR: base moved", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			releasePR(t, r, rc1, 7, "OPEN")
			r.CommitPR("[release-0.29] fix: late (#60)", 61)
			r.Push(branch)
		}, want: []string{"release.sh: phase 0: " + staleMsg}},
		{name: "open PR: head moved", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			nn, c, _ := releasePR(t, r, rc1, 7, "OPEN")
			answerPR(r, rc1, 7, "OPEN", c, "D: "+nn+"\nC: "+c+"\nR: "+strings.Repeat("0", 40)+"\n")
		}, want: []string{staleMsg}},
		{name: "open PR: no D line", code: 1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			_, c, rr := releasePR(t, r, rc1, 7, "OPEN")
			answerPR(r, rc1, 7, "OPEN", rr, "C: "+c+"\nR: "+rr+"\n")
		}, want: []string{staleMsg}},
		{name: "closed PR starts at Phase 0", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			releasePR(t, r, rc1, 7, "CLOSED")
		}, want: []string{"state: start at Phase 0", "DRY=1: Phases 0 and 1 passed"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			version := c.version
			if version == "" {
				version = rc1
			}
			c.setup(t, r)
			writeNotes(r, version)
			before := r.OriginRefs()
			res := r.Run(script, []string{"VERSION=" + version, "DRY=1"})
			assert.Equal(t, c.code, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			for _, w := range c.want {
				assert.Contains(t, res.Stdout+res.Stderr, w)
			}
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
		})
	}
}

// TestStalePRStops runs the state "release PR open, base or head changed" without DRY: release.sh
// stops with the close command and closes nothing itself.
func TestStalePRStops(t *testing.T) {
	t.Parallel()
	r := fixture(t)
	releasePR(t, r, rc1, 7, "OPEN")
	r.CommitPR("[release-0.29] fix: late (#60)", 61)
	r.Push(branch)
	writeNotes(r, rc1)
	before := r.OriginRefs()

	res := r.Run(script, []string{"VERSION=" + rc1, "YES=1"})
	assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stderr, staleMsg)
	for _, c := range r.GH.Calls() {
		assert.False(t, len(c) >= 2 && c[0] == "pr" && c[1] == "close", "gh %v", c)
	}
	r.AssertNoWrites(before)
	assertNothingLeft(t, r)
}

// writeCall returns the joined args of the only write call of the fake gh that starts with words.
func writeCall(t *testing.T, r *scripttest.Repo, words ...string) string {
	t.Helper()
	var found []string
	for _, c := range r.GH.WriteCalls() {
		if len(c) >= len(words) && strings.Join(c[:len(words)], " ") == strings.Join(words, " ") {
			found = append(found, strings.Join(c, "\x00"))
		}
	}
	require.Len(t, found, 1, "gh %s calls: %v", strings.Join(words, " "), r.GH.WriteCalls())

	return found[0]
}

func TestDeclinedPrompt(t *testing.T) {
	t.Parallel()
	r := fixture(t)
	writeNotes(r, rc1)
	before := r.OriginRefs()
	res := r.Run(script, []string{"VERSION=" + rc1})
	assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stderr, "release.sh: phase 2: declined: push rel/v0.29.0-rc.1 to origin")
	r.AssertNoWrites(before)
}

const prURL = "https://github.com/LFDT-Panurus/panurus/pull/7"

// projectGH makes the fake gh answer pr create and the project commands of Phase 2.
func projectGH(r *scripttest.Repo) {
	r.GH.On(prURL+"\n", "pr", "create")
	r.GH.On(`{"projects":[{"id":"PVT_other","number":2,"title":"Other"},{"id":"PVT_1","number":3,"title":"Panurus"}]}`, "project", "list")
	r.GH.On(`{"fields":[{"id":"F_name","name":"Title"},{"id":"F_status","name":"Status","options":`+
		`[{"id":"O_prog","name":"In Progress"},{"id":"O_rev","name":"In Review"}]}]}`, "project", "field-list")
	r.GH.On(`{"id":"PVTI_1"}`, "project", "item-add")
	r.GH.On("", "project", "item-edit")
}

// skipUnlessE2E skips the tests that run Phases 1 and 2, which take seconds.
func skipUnlessE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("RELEASE_E2E") != "1" {
		t.Skip("set RELEASE_E2E=1 to run Phase 2 of release.sh")
	}
}

// TestPhase2SetsStatus checks that Phase 2 sets the Status of the release PR to In Review (issue 2940).
func TestPhase2SetsStatus(t *testing.T) {
	skipUnlessE2E(t)
	t.Parallel()
	r := fixture(t)
	writeNotes(r, rc1)
	projectGH(r)

	res := r.Run(script, []string{"VERSION=" + rc1, "YES=1"})
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stdout, "release PR Status: In Review")

	var order []string
	for _, c := range r.GH.WriteCalls() {
		order = append(order, strings.Join(c[:2], " "))
	}
	assert.Equal(t, []string{"pr create", "project item-add", "project item-edit"}, order)
	assert.Equal(t, strings.Join([]string{"project", "item-add", "3", "--owner", "LFDT-Panurus", "--url", prURL, "--format", "json", "--jq", ".id"}, "\x00"),
		writeCall(t, r, "project", "item-add"))
	assert.Equal(t, strings.Join([]string{"project", "item-edit", "--id", "PVTI_1", "--project-id", "PVT_1", "--field-id", "F_status",
		"--single-select-option-id", "O_rev"}, "\x00"), writeCall(t, r, "project", "item-edit"))
}

// TestPhase2StatusFailures checks that a failure to set the Status stops release.sh with the PR open
// and the manual step in the message.
func TestPhase2StatusFailures(t *testing.T) {
	skipUnlessE2E(t)
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(r *scripttest.Repo)
		want  string
	}{
		"no project": {func(r *scripttest.Repo) {
			r.GH.On(`{"projects":[{"id":"PVT_other","number":2,"title":"Other"}]}`, "project", "list")
		}, "project Panurus of LFDT-Panurus not found"},
		"project list fails": {func(r *scripttest.Repo) {
			r.GH.Fail(1, "HTTP 502", "project", "list")
		}, "gh project list failed"},
		"no In Review option": {func(r *scripttest.Repo) {
			r.GH.On(`{"fields":[{"id":"F_status","name":"Status","options":[{"id":"O_prog","name":"In Progress"}]}]}`, "project", "field-list")
		}, "project Panurus has no Status 'In Review'"},
		"item-add fails": {func(r *scripttest.Repo) {
			r.GH.Fail(1, "missing scope", "project", "item-add")
		}, "gh project item-add failed"},
		"item-edit fails": {func(r *scripttest.Repo) {
			r.GH.Fail(1, "boom", "project", "item-edit")
		}, "gh project item-edit failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			writeNotes(r, rc1)
			projectGH(r)
			tc.setup(r)

			res := r.Run(script, []string{"VERSION=" + rc1, "YES=1"})
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, "release PR: "+prURL)
			assert.Contains(t, res.Stderr, "release.sh: phase 2: "+tc.want)
			assert.Contains(t, res.Stderr, "the release PR is open, but its Status is not In Review; set it by hand")
		})
	}
}

type download struct{ Sum, GoModSum string }

// TestE2E runs Phases 1 to 3 through the tag push, then Phase 4 on a queued run.
func TestE2E(t *testing.T) {
	if os.Getenv("RELEASE_E2E") != "1" {
		t.Skip("set RELEASE_E2E=1 to run the release.sh end-to-end case")
	}
	t.Parallel()
	r := fixture(t)
	writeNotes(r, rc1)
	projectGH(r)

	// Phases 0 to 2.
	res := r.Run(script, []string{"VERSION=" + rc1, "YES=1"})
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stdout, "release PR: https://github.com/LFDT-Panurus/panurus/pull/7")
	writes := r.GH.WriteCalls()
	require.Len(t, writes, 3)
	create := strings.Join(writes[0], "\x00")
	for _, want := range []string{"--base\x00" + branch, "--head\x00rel/" + rc1, "--title\x00chore(release): " + rc1,
		"--assignee\x00@me", "--label\x00release", "--milestone\x00v0.29.0", "--project\x00Panurus"} {
		assert.Contains(t, create, want)
	}
	body := writes[0][indexOf(writes[0], "--body")+1]
	r.Git("fetch", "-q", "origin")
	relHead := r.Git("rev-parse", "origin/rel/"+rc1)
	notes := r.Git("rev-parse", relHead+"~3")
	assert.Contains(t, body, "\n\nD: "+notes+"\nL: "+r.Git("rev-parse", relHead+"~2")+"\nC: "+r.Git("rev-parse", relHead+"^")+"\nR: "+relHead+"\n")
	assert.Equal(t, "docs(release): "+rc1+" notes", r.Git("log", "-1", "--format=%s", notes))
	assert.Equal(t, notesContent(rc1), r.Git("show", notes+":"+notesPath(rc1))+"\n")
	assert.Equal(t, r.Git("rev-parse", "origin/"+branch), r.Git("rev-parse", notes+"^"))

	// The reviewer rebase-merges the PR; GitHub keeps refs/pull/7/head.
	require.NoError(t, os.Remove(filepath.Join(r.Dir, notesPath(rc1))))
	r.Push("origin/rel/" + rc1 + ":refs/pull/7/head")
	answerPR(r, rc1, 7, "MERGED", relHead, body)
	rebaseMerge(r, rc1)
	mergedC := r.Git("rev-parse", "HEAD^")
	r.GH.On(`[{"databaseId":54,"status":"in_progress","displayTitle":"release `+rc1+` (dry run)"},`+
		`{"databaseId":55,"status":"queued","displayTitle":"release `+rc1+`"}]`, "run", "list", "--workflow", "release.yml", "--branch", "main")
	r.GH.On("", "run", "watch", "55")
	r.GH.On(`{"url":"https://github.com/LFDT-Panurus/panurus/releases/tag/untagged-1"}`, "release", "view", rc1, "--json", "url")

	// Phase 3 and 4.
	res = r.Run(script, []string{"VERSION=" + rc1, "YES=1"})
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stdout, "the proxy serves every module at "+rc1+" with the hashes of C")
	assert.Contains(t, res.Stdout, "smoke test: go install "+scripttest.RootPath+"/cmd/tool@"+rc1+" ok")
	assert.Contains(t, res.Stdout, "draft Release: https://github.com/LFDT-Panurus/panurus/releases/tag/untagged-1")
	refs := r.OriginRefs()
	for _, tag := range scripttest.TagSet(rc1) {
		require.Contains(t, refs, "refs/tags/"+tag)
		assert.Equal(t, "tag", r.Cmd("", nil, "git", "--git-dir", r.Origin, "cat-file", "-t", "refs/tags/"+tag)[:3])
		assert.Contains(t, r.Cmd("", nil, "git", "--git-dir", r.Origin, "cat-file", "-p", "refs/tags/"+tag), "BEGIN SSH SIGNATURE", "tag %s is unsigned", tag)
		assert.Equal(t, mergedC, strings.TrimSpace(r.Cmd("", nil, "git", "--git-dir", r.Origin, "rev-parse", tag+"^{commit}")))
	}
	allowSigner(t, r)
	for _, tag := range scripttest.TagSet(rc1) {
		r.Cmd("", nil, "git", "--git-dir", r.Origin, "tag", "-v", tag) // fails the test when the signature is not allowed
	}
	assert.Len(t, r.GH.WriteCalls(), 3, "Phase 4 watched the queued run without a dispatch")
	assert.Contains(t, res.Stdout, "watching release.yml run 55")
	assertNoTemp(t, r)
	e2eResume(t, r, refs)

	// The cmd/tool/go.sum hashes at C equal what the go command reads from origin in the local-clone environment.
	gosum := r.Git("show", mergedC+":cmd/tool/go.sum")
	direct := []string{
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url.file://" + r.Origin + ".insteadOf", "GIT_CONFIG_VALUE_0=https://" + scripttest.RootPath,
		"GIT_ALLOW_PROTOCOL=file:https", "GONOPROXY=" + scripttest.RootPath, "GONOSUMDB=" + scripttest.RootPath,
		"GOWORK=off", "GOFLAGS=-modcacherw", "GOMODCACHE=" + filepath.Join(t.TempDir(), "mod"),
	}
	for _, mod := range []string{scripttest.RootPath, scripttest.RootPath + "/lib"} {
		var d download
		require.NoError(t, json.Unmarshal([]byte(r.Cmd(t.TempDir(), direct, "go", "mod", "download", "-json", mod+"@"+rc1)), &d))
		assert.Contains(t, gosum, mod+" "+rc1+" "+d.Sum+"\n")
		assert.Contains(t, gosum, mod+" "+rc1+"/go.mod "+d.GoModSum+"\n")
	}
}

// e2eResume reruns release.sh on the pushed tag set of TestE2E, in the state "the whole tag set
// on origin, no Release", which repeats the Phase 3 checks before Phase 4.
func e2eResume(t *testing.T, r *scripttest.Repo, refs map[string]string) {
	t.Helper()
	r.GH.Fail(1, "release not found\n", "release", "view", rc1, "--json", "isDraft")
	var extra []string
	rerun := func(want ...string) {
		t.Helper()
		res := r.Run(script, append([]string{"VERSION=" + rc1, "YES=1"}, extra...))
		assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
		for _, w := range want {
			assert.Contains(t, res.Stdout+res.Stderr, w)
		}
		assert.Equal(t, refs, r.OriginRefs(), "origin refs changed")
		assertNoTemp(t, r)
	}

	// Only a dry run is active, so Phase 4 dispatches on main; the dispatch fails.
	r.GH.On(`[{"databaseId":56,"status":"in_progress","displayTitle":"release `+rc1+` (dry run)"}]`,
		"run", "list", "--workflow", "release.yml", "--branch", "main")
	r.GH.Fail(1, "HTTP 403\n", "workflow", "run")
	rerun("state: the tag set is on origin, no Release", "the proxy serves every module at "+rc1+" with the hashes of C",
		"smoke test: go install", "release.sh: phase 4: gh workflow run release.yml failed")
	assert.Contains(t, writeCall(t, r, "workflow", "run"), "release.yml\x00--ref\x00main\x00-f\x00version="+rc1)
	// writeCall found one dispatch: a failed release.yml dispatch does not dispatch bom.yml.

	// A pending run is active: Phase 4 watches it and reports its failure.
	dispatches := len(r.GH.WriteCalls())
	r.GH.On(`[{"databaseId":57,"status":"pending","displayTitle":"release `+rc1+`"}]`,
		"run", "list", "--workflow", "release.yml", "--branch", "main")
	r.GH.Fail(1, "", "run", "watch", "57")
	r.GH.On(`{"url":"https://github.com/LFDT-Panurus/panurus/actions/runs/57"}`, "run", "view", "57")
	rerun("watching release.yml run 57", "release.sh: phase 4: release.yml failed: https://github.com/LFDT-Panurus/panurus/actions/runs/57")
	assert.Len(t, r.GH.WriteCalls(), dispatches, "Phase 4 dispatched despite the pending run")

	// No run is active and the dispatched run never appears: Phase 4 stops after DISPATCH_TIMEOUT (R38).
	r.GH.On(`[]`, "run", "list", "--workflow", "release.yml", "--branch", "main")
	r.GH.On("", "workflow", "run")
	// The message gives DISPATCH_TIMEOUT, which the environment can override (E15).
	extra = []string{shimPath(r, clockShim(t, r)), "DISPATCH_TIMEOUT=7"}
	rerun("release.sh: phase 4: the dispatched release.yml run did not appear within 7 seconds")
	extra = nil
	assert.Len(t, r.GH.WriteCalls(), dispatches+2, "one release.yml and one bom.yml dispatch")
	assert.Equal(t, "workflow\x00run\x00bom.yml\x00--ref\x00"+rc1, writeCall(t, r, "workflow", "run", "bom.yml"))

	// The proxy serves other content for lib: vX is burned.
	src := t.TempDir()
	lib := scripttest.RootPath + "/" + scripttest.LibDir
	require.NoError(t, os.WriteFile(filepath.Join(src, "go.mod"), []byte("module "+lib+"\n\ngo 1.20\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(src, "lib.go"), []byte("// Package lib is tampered.\npackage lib\n"), 0o600))
	r.Cmd("", nil, helperPath(r), "add", r.Proxy, lib, rc1, src)
	rerun("release.sh: phase 3: the proxy serves "+lib+"@"+rc1+" with hashes", "is burned (release-guide.md, section 7)")
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}

	return -1
}

// allowSigner writes an allowed_signers file with the test signing key, in the format of
// docs/development/allowed_signers, and points gpg.ssh.allowedSignersFile at it.
func allowSigner(t *testing.T, r *scripttest.Repo) {
	t.Helper()
	home := ""
	for _, e := range r.Env {
		if v, ok := strings.CutPrefix(e, "HOME="); ok {
			home = v
		}
	}
	require.NotEmpty(t, home)
	pub, err := os.ReadFile(filepath.Join(home, "signing_key.pub"))
	require.NoError(t, err)
	fields := strings.Fields(string(pub))
	require.GreaterOrEqual(t, len(fields), 2)
	file := filepath.Join(t.TempDir(), "allowed_signers")
	line := "scripttest@example.com namespaces=\"git\" " + fields[0] + " " + fields[1] + "\n"
	require.NoError(t, os.WriteFile(file, []byte(line), 0o600)) //nolint:gosec // file is under t.TempDir()
	r.Cmd("", nil, "git", "config", "--global", "gpg.ssh.allowedSignersFile", file)
}

// TestSignedTagVerifies checks that a tag signed as release.sh signs it passes git tag -v once
// its key is in allowed_signers, and fails while the file has no key.
func TestSignedTagVerifies(t *testing.T) {
	t.Parallel()
	r := fixture(t)
	r.Git("tag", "-s", "-m", "v0.29.0-rc.1", "v0.29.0-rc.1", "HEAD")
	empty := filepath.Join(t.TempDir(), "allowed_signers")
	require.NoError(t, os.WriteFile(empty, []byte("# no keys\n"), 0o600))
	r.Cmd("", nil, "git", "config", "--global", "gpg.ssh.allowedSignersFile", empty)
	cmd := exec.Command("git", "tag", "-v", "v0.29.0-rc.1")
	cmd.Dir, cmd.Env = r.Dir, r.Env
	require.Error(t, cmd.Run(), "no key in allowed_signers")

	allowSigner(t, r)
	r.Git("tag", "-v", "v0.29.0-rc.1")
}
