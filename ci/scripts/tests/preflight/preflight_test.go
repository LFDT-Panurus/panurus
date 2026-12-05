/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package preflight tests ci/scripts/release-preflight.sh.
package preflight

import (
	"os"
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
	script = "release-preflight.sh"
	repo   = "repos/LFDT-Panurus/panurus"
	scopes = "github.com\n  ✓ Logged in to github.com account rel (keyring)\n  - Token scopes: 'project', 'repo', 'workflow'\n"
)

// tooling is the release tooling that release-preflight.sh looks for on origin/main.
var tooling = []string{
	"ci/scripts/release.sh", "ci/scripts/changelog.sh", "ci/scripts/api-report.sh", "ci/scripts/gomod-requires-check.sh",
	"ci/scripts/lib/release-common.sh", ".github/workflows/release.yml", ".github/workflows/apidiff.yml", ".goreleaser.yaml",
	"ci/scripts/license-check.sh", "ci/scripts/lib/license-check.jq", "ci/scripts/sbom-generate.sh",
	"ci/scripts/module-graph-check.sh", "docs/development/license-policy.json",
}

const (
	// maintainers lists alice and bob as active; carol is emeritus and is not checked.
	maintainers = "# Maintainers\n\n## Active Maintainers\n\n| Name | GitHub ID | Scope |\n|---|---|---|\n" +
		"| Alice | [alice][alice] | Maintainer |\n| Bob | [bob][bob] | Maintainer |\n\n" +
		"## Emeritus Maintainers\n\n| Name | GitHub ID | Scope |\n|---|---|---|\n| Carol | [carol][carol] | Maintainer |\n"
	// testsYML has the shape of tests.yml on main.
	testsYML = "name: Tests\n\non:\n  push:\n    branches: [ main, 'release-*' ]\n  pull_request:\n    branches: [ main, 'release-*' ]\n\n" +
		"env:\n  GOFLAGS: -mod=mod\n\njobs:\n\n  checks:\n    runs-on: ubuntu-latest\n    steps:\n      - name: Run checks\n        run: make checks-fast\n\n" +
		"  tests-ok:\n    needs: [ checks ]\n    if: always()\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo ok\n"
	mainRules = `[{"type":"pull_request","parameters":{"allowed_merge_methods":["squash"]}},` +
		`{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"tests-ok"},{"context":"apidiff"}]}}]`
)

func TestMain(m *testing.M) {
	os.Exit(scripttest.Main(m))
}

// writeSBOM writes an SBOM with one dependency under the given license into dir.
func writeSBOM(t *testing.T, dir, license string) {
	t.Helper()
	sbom := `{"metadata":{"component":{"name":"m"}},"components":[{"name":"example.com/dep","version":"v1.0.0",` +
		`"licenses":[{"license":{"id":"` + license + `"}}]}]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "m.cdx.json"), []byte(sbom), 0o600))
}

// ready returns a synthetic repository in which every checked item is met.
func ready(t *testing.T) (*scripttest.Repo, []string) {
	t.Helper()
	r := scripttest.New(t)
	mk, err := os.ReadFile(filepath.Join(r.Dir, "Makefile"))
	require.NoError(t, err)
	// gomod-requires-check.sh rejects the synthetic requires: v0.1.0 is below the first LFDT release, and lib has no release.
	goLine := strings.TrimPrefix(runtime.Version(), "go")
	gomod := func(dir, rel string) string {
		return "module " + scripttest.RootPath + "/" + dir + "\n\ngo " + goLine + "\n\nrequire " + scripttest.RootPath + " v0.14.1\n\n" +
			"replace " + scripttest.RootPath + " => " + rel + "\n"
	}
	files := map[string]string{
		"Makefile":                     string(mk) + "\n.PHONY: checks\nchecks:\n\t@./ci/scripts/gomod-requires-check.sh\n",
		"MAINTAINERS.md":               maintainers,
		".github/workflows/tests.yml":  testsYML,
		scripttest.LibDir + "/go.mod":  gomod(scripttest.LibDir, "../"),
		scripttest.ToolDir + "/go.mod": gomod(scripttest.ToolDir, "../../"),
	}
	for _, f := range tooling {
		files[f] = "# stub\n"
	}
	r.WriteFiles(files)
	r.Commit("chore: add checks")
	r.Push("main")

	stubs := t.TempDir()
	for _, tool := range []string{"apidiff", "govulncheck"} {
		require.NoError(t, os.WriteFile(filepath.Join(stubs, tool), []byte("#!/bin/sh\nexit 0\n"), 0o700))
	}
	// SBOM_DIR makes the script check this SBOM instead of scanning (a scan needs the network).
	sboms := t.TempDir()
	writeSBOM(t, sboms, "MIT")
	path := ""
	for _, e := range r.Env {
		if p, ok := strings.CutPrefix(e, "PATH="); ok {
			path = p
		}
	}
	// gomod-requires-check.sh runs from the real ci/scripts, next to release-preflight.sh.
	env := []string{"PATH=" + stubs + string(os.PathListSeparator) + path, "SBOM_DIR=" + sboms}

	r.GH.On(scopes, "auth", "status", "--hostname", "github.com")
	r.GH.On(`{"permissions":{"admin":false,"maintain":true},"delete_branch_on_merge":true}`, "api", repo)
	r.GH.On(`[{"name":"Release branches","enforcement":"active"},{"name":"Release-branch creation","enforcement":"active"},`+
		`{"name":"Tag creation","enforcement":"active"},{"name":"Tag immutability","enforcement":"active"},{"name":"DCO","enforcement":"active"}]`,
		"api", repo+"/rulesets")
	r.GH.On(`{"name":"release"}`, "api", repo+"/labels/release")
	r.GH.On(`{"name":"breaking-change"}`, "api", repo+"/labels/breaking-change")
	r.GH.On(`{"name":"release","deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}`, "api", repo+"/environments/release")
	r.GH.On(`{"total_count":1,"branch_policies":[{"name":"main","type":"branch"}]}`, "api", repo+"/environments/release/deployment-branch-policies")
	r.GH.On(mainRules, "api", repo+"/rules/branches/main")
	for _, id := range []string{"alice", "bob"} {
		r.GH.On(`{"role_name":"maintain"}`, "api", repo+"/collaborators/"+id+"/permission")
	}
	r.GH.On(`{"two_factor_requirement_enabled":true}`, "api", "orgs/LFDT-Panurus")

	return r, env
}

func TestAllOK(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	before := r.OriginRefs()
	res := r.Run(script, env)
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.NotContains(t, res.Stdout, "NOT OK")
	for _, want := range []string{
		"OK      tools on PATH",
		"OK      gh scopes: repo, workflow, project",
		"OK      repository role: Maintain",
		"OK      origin is LFDT-Panurus/panurus",
		"OK      tag signing key: user.signingkey set, gpg.format ssh",
		"OK      tag signing probe: git tag -s signed a throwaway tag",
		"OK      tag signer: the signing key is in docs/development/allowed_signers",
		"CHECK   gpg.ssh.allowedSignersFile is unset",
		"OK      go env:",
		"OK      make gomod-requires-check passes",
		"OK      make checks runs gomod-requires-check",
		"OK      license policy: license-check: ",
		"OK      ruleset 'Tag immutability' is active",
		"OK      label 'breaking-change' exists",
		"OK      environment 'release' allows only the main branch",
		"OK      release tooling on origin/main",
		"OK      CI workflows: tests.yml on origin/main runs on release-*",
		"OK      main ruleset: squash merges only",
		"OK      MAINTAINERS.md members hold the Maintain or Admin role",
		"OK      the organization requires 2FA",
		"OK      head branches are deleted after a merge",
		"CHECK   a second maintainer is available",
		"All checked items are OK.",
	} {
		assert.Contains(t, res.Stdout, want)
	}
	r.AssertNoWrites(before)
}

// TestBackportLabels checks the backport/release-M.N label of each release-M.N branch on origin (E17).
func TestBackportLabels(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	for _, b := range []string{"release-0.28", "release-0.29", "release-notes"} {
		r.Git("push", "-q", "origin", "HEAD:refs/heads/"+b)
	}
	r.GH.On(`{"name":"backport/release-0.28"}`, "api", repo+"/labels/backport%2Frelease-0.28")
	res := r.Run(script, env)
	assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stdout, "OK      label 'backport/release-0.28' exists\n")
	assert.Contains(t, res.Stdout, "NOT OK  label 'backport/release-0.29': missing; run gh label create backport/release-0.29\n")
	assert.NotContains(t, res.Stdout, "release-notes")
}

func TestNotOK(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(r *scripttest.Repo, env []string) []string
		want  string
	}{
		{name: "license policy fails", setup: func(r *scripttest.Repo, env []string) []string {
			dir := envValue(env, "SBOM_DIR")
			require.NotEmpty(t, dir)
			writeSBOM(t, dir, "GPL-3.0-only")

			return env
		}, want: "NOT OK  license policy: make license-policy-check fails"},
		{name: "missing scope", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On("  - Token scopes: 'project', 'repo'\n", "auth", "status")

			return env
		}, want: "NOT OK  gh scopes: missing workflow; run gh auth refresh -s workflow"},
		{name: "not logged in", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.Fail(1, "You are not logged into any GitHub hosts.", "auth", "status")

			return env
		}, want: "NOT OK  gh login: gh is not logged in to github.com"},
		{name: "no role", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(`{"permissions":{"admin":false,"maintain":false},"delete_branch_on_merge":true}`, "api", repo)

			return env
		}, want: "NOT OK  repository role: you lack the Maintain or Admin role"},
		{name: "wrong origin", setup: func(r *scripttest.Repo, env []string) []string {
			r.Git("remote", "set-url", "origin", "https://github.com/someone/fork.git")

			return env
		}, want: "NOT OK  origin: origin is https://github.com/someone/fork.git"},
		{name: "no signing key", setup: func(r *scripttest.Repo, env []string) []string {
			r.Cmd("", nil, "git", "config", "--global", "--unset", "user.signingkey")

			return env
		}, want: "NOT OK  tag signing key: git config user.signingkey is unset"},
		{name: "unusable signing key", setup: func(r *scripttest.Repo, env []string) []string {
			r.Cmd("", nil, "git", "config", "--global", "user.signingkey", filepath.Join(os.TempDir(), "no-such-dir", "no-such-key.pub"))

			return env
		}, want: "NOT OK  tag signing probe: git tag -s failed with the configured key"},
		{name: "signer not allowed", setup: func(r *scripttest.Repo, env []string) []string {
			r.WriteFiles(map[string]string{"docs/development/allowed_signers": "# no keys\n"})

			return env
		}, want: "NOT OK  tag signer: your signing key is not in docs/development/allowed_signers"},
		{name: "go env set", setup: func(_ *scripttest.Repo, env []string) []string {
			return append(env, "GONOSUMDB=example.com")
		}, want: "NOT OK  go env: set: GONOSUMDB=example.com"},
		{name: "ruleset inactive", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(`[{"name":"Tag creation","enforcement":"evaluate"}]`, "api", repo+"/rulesets")

			return env
		}, want: "NOT OK  ruleset 'Tag creation': missing or not active"},
		{name: "label missing", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.Fail(1, "HTTP 404", "api", repo+"/labels/release")

			return env
		}, want: "NOT OK  label 'release': missing; run gh label create release"},
		{name: "no environment", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.Fail(1, "HTTP 404", "api", repo+"/environments/release")

			return env
		}, want: "NOT OK  environment 'release': missing"},
		{name: "branch deletion off", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(`{"permissions":{"admin":true,"maintain":true},"delete_branch_on_merge":false}`, "api", repo)

			return env
		}, want: "NOT OK  head branch deletion"},
		{name: "checks without gomod-requires-check", setup: func(r *scripttest.Repo, env []string) []string {
			mk, err := os.ReadFile(filepath.Join(r.Dir, "Makefile"))
			require.NoError(t, err)
			r.WriteFiles(map[string]string{"Makefile": strings.Replace(string(mk), "@./ci/scripts/gomod-requires-check.sh", "@true", 1)})

			return env
		}, want: "NOT OK  make checks: it does not run gomod-requires-check"},
		{name: "tooling not on main", setup: func(r *scripttest.Repo, env []string) []string {
			r.Git("rm", "-q", ".goreleaser.yaml")
			r.Commit("chore: drop goreleaser")
			r.Push("main")

			return env
		}, want: "NOT OK  release tooling on origin/main: missing .goreleaser.yaml"},
		{name: "no origin/main", setup: func(r *scripttest.Repo, env []string) []string {
			r.Git("update-ref", "-d", "refs/remotes/origin/main")

			return env
		}, want: "NOT OK  release tooling on origin/main: no origin/main; run git fetch origin"},
		{name: "tests.yml incomplete", setup: func(r *scripttest.Repo, env []string) []string {
			r.WriteFiles(map[string]string{".github/workflows/tests.yml": "on:\n  push:\n    branches: [main]\n"})
			r.Commit("ci: main only")
			r.Push("main")

			return env
		}, want: "NOT OK  CI workflows: tests.yml on origin/main lacks: a release-* trigger,a tests-ok job,make checks-fast"},
		{name: "environment allows any branch", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(`{"name":"release","deployment_branch_policy":null}`, "api", repo+"/environments/release")

			return env
		}, want: "NOT OK  environment 'release': it must allow only the main branch"},
		{name: "environment allows another branch", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(`{"branch_policies":[{"name":"main","type":"branch"},{"name":"release-*","type":"branch"}]}`,
				"api", repo+"/environments/release/deployment-branch-policies")

			return env
		}, want: "NOT OK  environment 'release': it must allow only the main branch"},
		{name: "main allows merge commits", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(strings.Replace(mainRules, `["squash"]`, `["squash","merge"]`, 1), "api", repo+"/rules/branches/main")

			return env
		}, want: "NOT OK  main ruleset: main must allow only squash merges"},
		{name: "main lacks apidiff", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(strings.Replace(mainRules, `,{"context":"apidiff"}`, "", 1), "api", repo+"/rules/branches/main")

			return env
		}, want: "NOT OK  main ruleset: main must allow only squash merges and require tests-ok and apidiff"},
		{name: "maintainer with write", setup: func(r *scripttest.Repo, env []string) []string {
			r.GH.On(`{"role_name":"write"}`, "api", repo+"/collaborators/bob/permission")

			return env
		}, want: "NOT OK  MAINTAINERS.md members: without the Maintain role: bob(write)"},
		{name: "no maintainers file", setup: func(r *scripttest.Repo, env []string) []string {
			r.Git("rm", "-q", "MAINTAINERS.md")

			return env
		}, want: "NOT OK  MAINTAINERS.md members: no MAINTAINERS.md"},
		{name: "gomod-requires-check fails", setup: func(r *scripttest.Repo, env []string) []string {
			r.WriteFiles(map[string]string{filepath.Join(scripttest.ToolDir, "go.mod"): "module example.com/tool\n\ngo 1.22\n\ntoolchain go1.22.0\n"})

			return env
		}, want: "NOT OK  make gomod-requires-check: it reports problems"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, env := ready(t)
			env = c.setup(r, env)
			before := r.OriginRefs()
			res := r.Run(script, env)
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, c.want)
			assert.Contains(t, res.Stdout, "Some items are NOT OK.")
			r.AssertNoWrites(before)
		})
	}
}

// TestTwoFactorNotReadable checks that 2FA becomes a CHECK item when the organization field is
// not readable, as for a non-owner.
func TestTwoFactorNotReadable(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	r.GH.On(`{"two_factor_requirement_enabled":null}`, "api", "orgs/LFDT-Panurus")
	res := r.Run(script, env)
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stdout, "CHECK   every account with the Maintain or Admin role uses 2FA")
	assert.NotContains(t, res.Stdout, "carol", "emeritus maintainers are not checked")
	assert.NotContains(t, strings.Join(flatten(r.GH.Calls()), "\n"), "collaborators/carol")
}

func flatten(calls [][]string) []string {
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		out = append(out, strings.Join(c, " "))
	}

	return out
}

// TestChecksRecipesLarge checks that a long make -n checks output after the
// gomod-requires-check line does not turn the item into NOT OK (SIGPIPE under pipefail).
func TestChecksRecipesLarge(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	mk, err := os.ReadFile(filepath.Join(r.Dir, "Makefile"))
	require.NoError(t, err)
	// make -n prints the recipes in prerequisite order, so about 260 KB follow the match.
	var b strings.Builder
	b.WriteString("checks: gomod big\ngomod:\n\t@./ci/scripts/gomod-requires-check.sh\nbig:\n")
	for i := range 4000 {
		b.WriteString("\t@echo " + strings.Repeat("x", 60) + strconv.Itoa(i) + "\n")
	}
	recipe := "checks:\n\t@./ci/scripts/gomod-requires-check.sh\n"
	require.Contains(t, string(mk), recipe)
	r.WriteFiles(map[string]string{"Makefile": strings.Replace(string(mk), recipe, b.String(), 1)})
	res := r.Run(script, env)
	assert.Contains(t, res.Stdout, "OK      make checks runs gomod-requires-check", "stdout:\n%s", res.Stdout)
}

func TestUsage(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	res := r.Run(script, env, "extra")
	assert.Equal(t, 2, res.Code)
	assert.Contains(t, res.Stderr, "usage:")
}
