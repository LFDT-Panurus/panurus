/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package revert tests ci/scripts/release-revert.sh against the synthetic repository of scripttest.
package revert

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	script  = "release-revert.sh"
	branch  = "release-0.29"
	version = "v0.29.0"
	revert  = "revert-" + version
	title   = "[release-0.29] revert: chore(release): v0.29.0"
)

func TestMain(m *testing.M) { os.Exit(scripttest.Main(m)) }

// commits are the merged release commits of version on release-0.29, oldest first.
type commits struct{ cut, d, l, c, r string }

// fixture returns a synthetic repository on a clean release-0.29 where the release commits
// of version are merged, with L when withL is set.
func fixture(t *testing.T, withL bool) (*scripttest.Repo, commits) {
	t.Helper()
	r := scripttest.New(t)
	r.TagAll("v0.28.0", "HEAD")
	r.CommitPR("feat(lib): add X", 10)
	r.Push("main")
	r.ReleaseBranch("0.29")
	var k commits
	k.cut = r.Git("rev-parse", "HEAD")
	r.WriteFiles(map[string]string{"docs/releases/" + version + ".md": "# " + version + "\n"})
	k.d = r.Commit("docs(release): " + version + " notes")
	if withL {
		r.WriteFiles(map[string]string{"lib/L.txt": "L\n"})
		k.l = r.Commit("chore(release): " + version + ": bump library requires")
	}
	r.WriteFiles(map[string]string{"RELEASE.txt": "C\n"})
	k.c = r.Commit("chore(release): " + version)
	r.WriteFiles(map[string]string{"RELEASE.txt": "R\n"})
	k.r = r.Commit("chore(release): " + version + ": restore replaces")
	r.Push(branch)

	return r, k
}

// revertedOrder returns the commits that the revert commits of origin/release-0.29..rev revert, oldest first.
func revertedOrder(t *testing.T, r *scripttest.Repo, rev string) []string {
	t.Helper()
	var got []string
	for _, b := range strings.Split(r.Git("log", "--reverse", "--format=%B%x00", "origin/"+branch+".."+rev), "\x00") {
		if m := regexp.MustCompile(`This reverts commit ([0-9a-f]{40})`).FindStringSubmatch(b); m != nil {
			got = append(got, m[1])
			assert.Contains(t, b, "Signed-off-by: Script Test <scripttest@example.com>")
		}
	}

	return got
}

func TestRevert(t *testing.T) {
	t.Parallel()
	for _, withL := range []bool{true, false} {
		name := "without L"
		if withL {
			name = "with L"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, k := fixture(t, withL)
			before := r.OriginRefs()

			res := r.Run(script, []string{"VERSION=" + version})

			require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			want := []string{k.r, k.c}
			if withL {
				want = append(want, k.l)
			}
			want = append(want, k.d)
			assert.Equal(t, want, revertedOrder(t, r, revert), "the reverts, oldest first")
			assert.Equal(t, revert, r.Git("symbolic-ref", "--short", "HEAD"))
			assert.Equal(t, r.Git("rev-parse", k.cut+"^{tree}"), r.Git("rev-parse", revert+"^{tree}"), "the revert does not restore the tree of the cut")
			assert.Contains(t, res.Stdout, "release-revert.sh:   git push -u origin "+revert+"\n")
			assert.Contains(t, res.Stdout, "gh pr create --repo LFDT-Panurus/panurus --base "+branch+" --head "+revert+" --title '"+title+"'")
			assert.Contains(t, res.Stdout, "--milestone v0.29.0")
			r.AssertNoWrites(before)
			assert.Empty(t, r.GH.Calls())

			// Once the revert is merged, the commits count as reverted.
			r.Push(revert + ":" + branch)
			r.Git("switch", "-q", branch)
			r.Git("reset", "-q", "--hard", "origin/"+branch)
			r.Git("branch", "-q", "-D", revert)
			res = r.Run(script, []string{"VERSION=" + version, "DRY=1"})
			assert.Equal(t, 1, res.Code, res.Stdout)
			assert.Contains(t, res.Stderr, "is already reverted")
		})
	}
}

func TestDry(t *testing.T) {
	t.Parallel()
	r, k := fixture(t, true)
	before := r.OriginRefs()
	head, branches := r.Git("rev-parse", "HEAD"), r.Git("branch", "--list")

	res := r.Run(script, []string{"VERSION=" + version, "DRY=1"})

	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stdout, "release-revert.sh:   R "+k.r+" chore(release): v0.29.0: restore replaces\n"+
		"release-revert.sh:   C "+k.c+" chore(release): v0.29.0\n"+
		"release-revert.sh:   L "+k.l+" chore(release): v0.29.0: bump library requires\n"+
		"release-revert.sh:   D "+k.d+" docs(release): v0.29.0 notes\n")
	assert.Contains(t, res.Stdout, "DRY=1: next: create "+revert+" from origin/"+branch+" and run git revert -s --no-edit "+
		k.r+" "+k.c+" "+k.l+" "+k.d+"\n")
	assert.Equal(t, head, r.Git("rev-parse", "HEAD"), "HEAD moved")
	assert.Equal(t, branches, r.Git("branch", "--list"), "the branches changed")
	r.AssertNoWrites(before)
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(r *scripttest.Repo, k commits)
		want  string
	}{
		{name: "tags on origin", setup: func(r *scripttest.Repo, k commits) { r.TagAll(version, k.r) },
			want: "origin has the tags cmd/tool/v0.29.0 lib/v0.29.0 v0.29.0 of v0.29.0"},
		{name: "one tag on origin", setup: func(r *scripttest.Repo, k commits) {
			r.Tag("lib/"+version, k.r)
			r.Push("lib/" + version)
		}, want: "origin has the tags lib/v0.29.0 of v0.29.0"},
		{name: "not merged", setup: func(r *scripttest.Repo, k commits) {
			r.Git("reset", "-q", "--hard", k.cut)
			r.Git("push", "-q", "-f", "origin", branch)
		}, want: "no commit D 'docs(release): v0.29.0 notes' on origin/" + branch},
		{name: "no R", setup: func(r *scripttest.Repo, k commits) {
			r.Git("reset", "-q", "--hard", k.c)
			r.Git("push", "-q", "-f", "origin", branch)
		}, want: "no commit R 'chore(release): v0.29.0: restore replaces' on origin/" + branch},
		{name: "dirty tree", setup: func(r *scripttest.Repo, _ commits) {
			r.WriteFiles(map[string]string{"stray.txt": "x\n"})
		}, want: "the working tree is not clean"},
		{name: "branch exists", setup: func(r *scripttest.Repo, _ commits) { r.Git("branch", revert) },
			want: "the branch " + revert + " exists"},
		{name: "no release branch", setup: func(r *scripttest.Repo, _ commits) {
			r.Git("switch", "-q", "main")
			r.Git("push", "-q", "origin", "--delete", branch)
		}, want: "origin has no " + branch},
		{name: "origin is another repository", setup: func(r *scripttest.Repo, _ commits) {
			r.Git("remote", "set-url", "origin", filepath.Join(r.Dir, "..", "other.git"))
		}, want: "not LFDT-Panurus/panurus"},
	}
	for _, c := range cases {
		for _, dry := range []string{"", "1"} {
			t.Run(c.name+" DRY="+dry, func(t *testing.T) {
				t.Parallel()
				r, k := fixture(t, true)
				c.setup(r, k)
				before := r.OriginRefs()
				head, branches := r.Git("rev-parse", "HEAD"), r.Git("branch", "--list")

				res := r.Run(script, []string{"VERSION=" + version, "DRY=" + dry})

				require.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
				assert.Contains(t, res.Stderr, c.want)
				assert.Equal(t, head, r.Git("rev-parse", "HEAD"), "HEAD moved")
				assert.Equal(t, branches, r.Git("branch", "--list"), "the branches changed")
				r.AssertNoWrites(before)
			})
		}
	}
}

func TestConflict(t *testing.T) {
	t.Parallel()
	r, _ := fixture(t, false)
	r.WriteFiles(map[string]string{"RELEASE.txt": "later\n"})
	r.Commit("fix: change RELEASE.txt after the release")
	r.Push(branch)
	before := r.OriginRefs()

	res := r.Run(script, []string{"VERSION=" + version})

	assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stderr, "git revert failed on "+revert+"; resolve the conflict and run git revert --continue")
	assert.Equal(t, revert, r.Git("symbolic-ref", "--short", "HEAD"))
	assert.NotContains(t, res.Stdout, "gh pr create")
	r.AssertNoWrites(before)
}

func TestUsage(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	for _, c := range []struct {
		env  []string
		args []string
		want string
	}{
		{want: "VERSION must match vM.N.P or vM.N.0-rc.K without leading zeros, got ''"},
		{env: []string{"VERSION=0.29.0"}, want: "got '0.29.0'"},
		{env: []string{"VERSION=v0.29.1-rc.1"}, want: "an RC is vM.N.0-rc.K"},
		{env: []string{"VERSION=" + version, "DRY=2"}, want: "DRY must be 1 or unset, got '2'"},
		{env: []string{"VERSION=" + version}, args: []string{"x"}, want: "takes no arguments"},
	} {
		res := r.Run(script, c.env, c.args...)
		assert.Equal(t, 2, res.Code, "env %v: %s", c.env, res.Stderr)
		assert.Contains(t, res.Stderr, c.want)
	}
}

// TestSubjects checks that release-revert.sh looks for every commit subject that release.sh commits.
func TestSubjects(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("..", "..")
	rel, err := os.ReadFile(filepath.Join(dir, "release.sh"))
	require.NoError(t, err)
	rev, err := os.ReadFile(filepath.Join(dir, script))
	require.NoError(t, err)
	subjects := regexp.MustCompile(`commit_all "\$wt" ("[^"]*")`).FindAllStringSubmatch(string(rel), -1)
	require.Len(t, subjects, 4, "release.sh commits D, L, C and R")
	for _, s := range subjects {
		assert.Regexp(t, `(?m)^find_commit [DLCR] `+regexp.QuoteMeta(s[1])+` (required|optional)$`, string(rev))
	}
}
