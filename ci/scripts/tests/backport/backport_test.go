/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package backport tests ci/scripts/backport-status.sh against the synthetic repository of scripttest.
package backport

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	script = "backport-status.sh"
	branch = "release-0.29"
	label  = "backport/release-0.29"
)

func TestMain(m *testing.M) { os.Exit(scripttest.Main(m)) }

// fixture returns a synthetic repository where PR 11 is on main before the cut of release-0.29,
// PR 12 is cherry-picked with -x onto release-0.29, and PR 13 is only on main.
// It returns the squash commits of PRs 11, 12 and 13.
func fixture(t *testing.T) (*scripttest.Repo, [3]string) {
	t.Helper()
	r := scripttest.New(t)
	var sha [3]string
	sha[0] = r.CommitPR("fix(lib): a", 11)
	r.Push("main")
	r.ReleaseBranch("0.29")
	r.Git("checkout", "-q", "main")
	sha[1] = r.CommitPR("fix(lib): b", 12)
	sha[2] = r.CommitPR("fix(lib): c", 13)
	r.Push("main")
	r.Git("checkout", "-q", branch)
	r.Git("cherry-pick", "-x", sha[1])
	r.Push(branch)
	r.Git("checkout", "-q", "main")
	open(r, "[]")

	return r, sha
}

func merged(r *scripttest.Repo, prs ...any) {
	list := make([]map[string]any, 0, len(prs)/2)
	for i := 0; i+1 < len(prs); i += 2 {
		pr := map[string]any{"number": prs[i], "title": "fix(lib): pr", "mergeCommit": nil}
		if sha := prs[i+1].(string); sha != "" {
			pr["mergeCommit"] = map[string]string{"oid": sha}
		}
		list = append(list, pr)
	}
	data, _ := json.Marshal(list)
	r.GH.On(string(data), "pr", "list", "--base", "main", "--state", "merged", "--label", label)
}

func open(r *scripttest.Repo, out string) {
	r.GH.On(out, "pr", "list", "--base", branch, "--state", "open")
}

func lines(want ...string) func([3]string) []string {
	return func([3]string) []string { return want }
}

func TestBackportStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(r *scripttest.Repo, sha [3]string)
		code  int
		want  func(sha [3]string) []string
		not   []string
	}{
		{name: "all backported", code: 0, setup: func(r *scripttest.Repo, sha [3]string) {
			merged(r, 11, sha[0], 12, sha[1])
		}, want: func(sha [3]string) []string {
			return []string{
				"OK      origin is LFDT-Panurus/panurus",
				"OK      #11 fix(lib): pr: " + sha[0][:12] + " is on " + branch,
				"OK      #12 fix(lib): pr: cherry-picked from " + sha[1][:12],
				"OK      no open PR into " + branch,
			}
		}, not: []string{"NOT OK", "ERROR"}},
		{name: "no labelled PR", code: 0, setup: func(r *scripttest.Repo, _ [3]string) { merged(r) },
			want: lines("OK      no merged PR is labelled " + label)},
		{name: "one not backported", code: 1, setup: func(r *scripttest.Repo, sha [3]string) {
			merged(r, 11, sha[0], 12, sha[1], 13, sha[2])
		}, want: func(sha [3]string) []string {
			return []string{
				"NOT OK  #13 fix(lib): pr: " + sha[2][:12] + " is not on " + branch + "; open a PR into " + branch +
					" with git cherry-pick -x " + sha[2] + ", or remove the label",
				"OK      #12 fix(lib): pr: cherry-picked from " + sha[1][:12],
			}
		}},
		{name: "no squash commit", code: 1, setup: func(r *scripttest.Repo, _ [3]string) { merged(r, 14, "") },
			want: lines("NOT OK  #14 fix(lib): pr: no squash commit; check the PR")},
		{name: "open PR into the branch", code: 1, setup: func(r *scripttest.Repo, sha [3]string) {
			merged(r, 12, sha[1])
			open(r, `[{"number":20,"title":"[release-0.29] fix(lib): c","url":"https://github.com/LFDT-Panurus/panurus/pull/20"}]`)
		}, want: lines("NOT OK  #20 [release-0.29] fix(lib): c is open: https://github.com/LFDT-Panurus/panurus/pull/20; merge or close it")},
		{name: "gh failure", code: 1, setup: func(r *scripttest.Repo, _ [3]string) {
			r.GH.Fail(1, "HTTP 502\n", "pr", "list", "--base", "main")
		}, want: lines("ERROR   gh pr list of the PRs labelled "+label+" failed: HTTP 502", "OK      no open PR into "+branch)},
		{name: "no release branch", code: 1, setup: func(r *scripttest.Repo, _ [3]string) {
			r.Git("push", "-q", "origin", "--delete", branch)
		}, want: lines("NOT OK  origin has no " + branch)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, sha := fixture(t)
			c.setup(r, sha)
			before := r.OriginRefs()
			head, status := r.Git("rev-parse", "HEAD"), r.Git("status", "--porcelain", "--untracked-files=all")

			res := r.Run(script, []string{"LINE=0.29"})

			require.Equal(t, c.code, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			for _, w := range c.want(sha) {
				assert.Contains(t, res.Stdout, w)
			}
			for _, w := range c.not {
				assert.NotContains(t, res.Stdout, w)
			}
			r.AssertNoWrites(before)
			assert.Equal(t, head, r.Git("rev-parse", "HEAD"), "HEAD moved")
			assert.Equal(t, status, r.Git("status", "--porcelain", "--untracked-files=all"), "the working tree changed")
			if c.name != "no release branch" {
				assert.True(t, slices.ContainsFunc(r.GH.Calls(), func(a []string) bool {
					return slices.Contains(a, "--label") && slices.Contains(a, label) && slices.Contains(a, "merged")
				}), "no gh query of the merged PRs labelled %s", label)
			}
		})
	}
}

func TestUsage(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	for _, c := range []struct {
		env  []string
		args []string
		want string
	}{
		{want: "LINE must match M.N without leading zeros, got ''"},
		{env: []string{"LINE=0.29.1"}, want: "got '0.29.1'"},
		{env: []string{"LINE=00.29"}, want: "got '00.29'"},
		{env: []string{"LINE=0.29"}, args: []string{"x"}, want: "takes no arguments"},
	} {
		res := r.Run(script, c.env, c.args...)
		assert.Equal(t, 2, res.Code, "env %v: %s", c.env, res.Stderr)
		assert.Contains(t, res.Stderr, c.want)
	}
	assert.Empty(t, r.GH.Calls())
}
