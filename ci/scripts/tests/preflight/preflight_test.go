/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package preflight tests ci/scripts/release-preflight.sh.
package preflight

import (
	"os"
	"path/filepath"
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

func TestMain(m *testing.M) {
	os.Exit(scripttest.Main(m))
}

// ready returns a synthetic repository in which every checked item is met.
func ready(t *testing.T) (*scripttest.Repo, []string) {
	t.Helper()
	r := scripttest.New(t)
	mk, err := os.ReadFile(filepath.Join(r.Dir, "Makefile"))
	require.NoError(t, err)
	r.WriteFiles(map[string]string{
		"Makefile": string(mk) + "\n.PHONY: checks\nchecks:\n\t@./ci/scripts/check-gomod.sh\n",
	})
	r.Commit("chore: add checks")

	stubs := t.TempDir()
	for _, tool := range []string{"apidiff", "govulncheck"} {
		require.NoError(t, os.WriteFile(filepath.Join(stubs, tool), []byte("#!/bin/sh\nexit 0\n"), 0o700))
	}
	path := ""
	for _, e := range r.Env {
		if p, ok := strings.CutPrefix(e, "PATH="); ok {
			path = p
		}
	}
	// check-gomod.sh runs from the real ci/scripts, next to release-preflight.sh.
	env := []string{"PATH=" + stubs + string(os.PathListSeparator) + path}

	r.GH.On(scopes, "auth", "status", "--hostname", "github.com")
	r.GH.On(`{"permissions":{"admin":false,"maintain":true},"delete_branch_on_merge":true}`, "api", repo)
	r.GH.On(`[{"name":"Release branches","enforcement":"active"},{"name":"Release-branch creation","enforcement":"active"},`+
		`{"name":"Tag creation","enforcement":"active"},{"name":"Tag immutability","enforcement":"active"},{"name":"DCO","enforcement":"active"}]`,
		"api", repo+"/rulesets")
	r.GH.On(`{"name":"release"}`, "api", repo+"/labels/release")
	r.GH.On(`{"name":"breaking-change"}`, "api", repo+"/labels/breaking-change")
	r.GH.On(`{"name":"release"}`, "api", repo+"/environments/release")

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
		"OK      go env:",
		"OK      make check-gomod passes",
		"OK      make checks runs check-gomod",
		"OK      ruleset 'Tag immutability' is active",
		"OK      label 'breaking-change' exists",
		"OK      environment 'release' exists",
		"OK      head branches are deleted after a merge",
		"CHECK   a second maintainer is available",
		"All checked items are OK.",
	} {
		assert.Contains(t, res.Stdout, want)
	}
	r.AssertNoWrites(before)
}

func TestNotOK(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(r *scripttest.Repo, env []string) []string
		want  string
	}{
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
		{name: "checks without check-gomod", setup: func(r *scripttest.Repo, env []string) []string {
			mk, err := os.ReadFile(filepath.Join(r.Dir, "Makefile"))
			require.NoError(t, err)
			r.WriteFiles(map[string]string{"Makefile": strings.Replace(string(mk), "@./ci/scripts/check-gomod.sh", "@true", 1)})

			return env
		}, want: "NOT OK  make checks: it does not run check-gomod"},
		{name: "check-gomod fails", setup: func(r *scripttest.Repo, env []string) []string {
			r.WriteFiles(map[string]string{filepath.Join(scripttest.ToolDir, "go.mod"): "module example.com/tool\n\ngo 1.22\n\ntoolchain go1.22.0\n"})

			return env
		}, want: "NOT OK  make check-gomod: it reports problems"},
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

func TestUsage(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	res := r.Run(script, env, "extra")
	assert.Equal(t, 2, res.Code)
	assert.Contains(t, res.Stderr, "usage:")
}
