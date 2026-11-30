/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package status tests ci/scripts/release-status.sh against the synthetic repository of scripttest.
package status

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	script = "release-status.sh"
	branch = "release-0.29"
	rc1    = "v0.29.0-rc.1"
	final  = "v0.29.0"
	runs   = "https://github.com/LFDT-Panurus/panurus/actions/runs/"
)

func TestMain(m *testing.M) { os.Exit(scripttest.Main(m)) }

// fixture returns a synthetic repository on release-0.29, cut after v0.28.0, with the
// notes of version uncommitted. The fake gh has no release PR, no Release and no run.
func fixture(t *testing.T, version string) *scripttest.Repo {
	t.Helper()
	r := scripttest.New(t)
	r.TagAll("v0.28.0", "HEAD")
	r.CommitPR("feat(lib): add X", 10)
	r.Push("main")
	r.ReleaseBranch("0.29")
	r.GH.On("[]", "pr", "list")
	r.GH.On(`[{"title":"v0.29.0","state":"open"},{"title":"v0.29.1","state":"open"}]`, "api")
	r.GH.Fail(1, "release not found\n", "release", "view")
	r.GH.On("[]", "run", "list")
	writeNotes(r, version)

	return r
}

func writeNotes(r *scripttest.Repo, version string) {
	r.WriteFiles(map[string]string{"docs/releases/" + version + ".md": "# " + version + "\n"})
}

// releasePR pushes release-subject commits on origin/release-0.29 as rel/<version> and
// refs/pull/<n>/head, and answers the PR lookup. It returns the D, C and R SHAs.
func releasePR(t *testing.T, r *scripttest.Repo, version string, n int, state string) (string, string, string) {
	t.Helper()
	r.Git("checkout", "-q", "-b", "rel/"+version, "origin/"+branch)
	r.Git("add", "-A")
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
	data, _ := json.Marshal([]any{map[string]any{"number": n - 1, "title": "other", "state": "CLOSED"}, pr})
	r.GH.On(string(data), "pr", "list", "--base", branch, "--head", "rel/"+version, "--state", "all")
}

// rebaseMerge replays origin/rel/<version> onto release-0.29 with new SHAs and pushes it.
func rebaseMerge(r *scripttest.Repo, version string) {
	r.Git("cherry-pick", "--allow-empty", "origin/"+branch+"..origin/rel/"+version)
	r.Push(branch)
}

func release(r *scripttest.Repo, version string, draft, pre bool, assets ...string) {
	a := make([]map[string]string, 0, len(assets))
	for _, n := range assets {
		a = append(a, map[string]string{"name": n})
	}
	data, _ := json.Marshal(map[string]any{"isDraft": draft, "isPrerelease": pre, "assets": a,
		"url": "https://github.com/LFDT-Panurus/panurus/releases/tag/" + version})
	r.GH.On(string(data), "release", "view", version)
}

func run(r *scripttest.Repo, version string, id int, status, conclusion string) {
	data, _ := json.Marshal([]map[string]any{{"databaseId": id, "status": status, "conclusion": conclusion,
		"displayTitle": "release " + version, "url": runs + strconv.Itoa(id)}})
	r.GH.On(string(data), "run", "list", "--workflow", "release.yml")
}

type stateCase struct {
	name    string
	version string
	setup   func(t *testing.T, r *scripttest.Repo) string
	// state is the row of release-scripts.md, section 1.6, with vX replaced; "" means unknown.
	state string
	next  string
	want  []string
	code  int
	// proxied reports whether the script may query the proxy: only once origin has the tag set.
	proxied bool
}

func noop(*testing.T, *scripttest.Repo) string { return "" }

var cases = []stateCase{
	{name: "fresh start", setup: noop, state: "No release PR, or it was closed unmerged",
		next: "make release VERSION=" + rc1,
		want: []string{"OK      origin has release-0.29 at", "INFO    highest used version of line 0.29 on origin: none; next: v0.29.0-rc.1 v0.29.0",
			"OK      v0.29.0-rc.1 is a next version of line 0.29", "OK      milestone v0.29.0 is open",
			"OK      the checkout is release-0.29 at origin/release-0.29, clean but for the notes",
			"OK      docs/releases/v0.29.0-rc.1.md is present", "INFO    tag lib/v0.29.0-rc.1: not on origin",
			"OK      the go line of go.mod on release-0.29 is ", "INFO    no nightly-fuzz.yml run on main",
			"INFO    no codeql-analysis.yml run on main", "OK      no open release PR for another version into release-0.29"}},
	{name: "fresh start: other release PR - two-part go line - checks on main", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.GH.On(`[{"title":"fix: x"},{"title":"chore(release): v0.29.0-rc.2"}]`, "pr", "list", "--base", branch, "--state", "open")
		r.GH.On(`[{"status":"completed","conclusion":"failure","url":"`+runs+`1"}]`, "run", "list", "--workflow", "nightly-fuzz.yml")
		r.GH.On(`[{"status":"completed","conclusion":"success","url":"`+runs+`2"}]`, "run", "list", "--workflow", "codeql-analysis.yml")
		goMod := r.Git("show", "HEAD:go.mod")
		r.WriteFiles(map[string]string{"go.mod": regexp.MustCompile(`(?m)^go .*$`).ReplaceAllString(goMod, "go 1.27")})
		r.Git("add", "go.mod")
		r.Git("commit", "-q", "-s", "-m", "chore: two-part go line")
		r.Push(branch)

		return ""
	}, state: "No release PR, or it was closed unmerged",
		next: "merge or close the PR 'chore(release): v0.29.0-rc.2'; then make release VERSION=" + rc1,
		want: []string{"NOT OK  an open release PR for another version exists: chore(release): v0.29.0-rc.2",
			"NOT OK  the go line '1.27' of go.mod on release-0.29 needs three parts, such as 1.27.3, for GOTOOLCHAIN",
			"NOT OK  the latest nightly-fuzz.yml run on main concluded failure: " + runs + "1",
			"OK      the latest codeql-analysis.yml run on main succeeded: " + runs + "2"}},
	{name: "fresh start: no notes - wrong checkout - no milestone - skipped version", version: "v0.29.0-rc.2",
		setup: func(t *testing.T, r *scripttest.Repo) string {
			t.Helper()
			require.NoError(t, os.Remove(filepath.Join(r.Dir, "docs/releases/v0.29.0-rc.2.md")))
			r.Git("checkout", "-q", "main")
			r.GH.On(`[{"title":"v0.29.0","state":"closed"}]`, "api")

			return ""
		}, state: "No release PR, or it was closed unmerged",
		next: "use VERSION=one of v0.29.0-rc.1 v0.29.0; then create or reopen milestone v0.29.0; " +
			"then git fetch origin && git switch -C release-0.29 origin/release-0.29, with no other change; " +
			"then make changelog VERSION=v0.29.0-rc.2, then edit docs/releases/v0.29.0-rc.2.md; " +
			"then make release VERSION=v0.29.0-rc.2",
		want: []string{"NOT OK  v0.29.0-rc.2 is not a next version of line 0.29; use one of: v0.29.0-rc.1 v0.29.0",
			"NOT OK  milestone v0.29.0 is closed; it must be open", "NOT OK  the checkout is 'main'",
			"NOT OK  docs/releases/v0.29.0-rc.2.md is missing"}},
	{name: "no release branch", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.Git("checkout", "-q", "main")
		r.Git("push", "-q", "origin", "--delete", branch)

		return ""
	}, state: "No release PR, or it was closed unmerged", next: "cut release-0.29 (release-guide.md, section 3)",
		want: []string{"NOT OK  origin has no release-0.29; cut it (release-guide.md, section 3)"}},
	{name: "closed PR", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		releasePR(t, r, rc1, 7, "CLOSED")
		writeNotes(r, rc1)

		return ""
	}, state: "No release PR, or it was closed unmerged", next: "make release VERSION=" + rc1,
		want: []string{"INFO    release PR #7 is CLOSED: https://github.com/LFDT-Panurus/panurus/pull/7",
			"INFO    rel/v0.29.0-rc.1 is on origin at"}},
	{name: "open PR: current", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		releasePR(t, r, rc1, 7, "OPEN")

		return ""
	}, state: "Release PR open, base and head unchanged",
		next: "a second maintainer approves PR #7; rebase-merge it, then make release VERSION=" + rc1,
		want: []string{"OK      the head of PR #7 is the R line of its body",
			"OK      the base of PR #7 (the parent of D) is origin/release-0.29"}},
	{name: "open PR: base moved", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		releasePR(t, r, rc1, 7, "OPEN")
		r.CommitPR("[release-0.29] fix: late (#60)", 61)
		r.Push(branch)

		return ""
	}, state: "Release PR open, base or head changed",
		next: "gh pr close 7 --delete-branch, then regenerate the notes and make release VERSION=" + rc1 + " (release-guide.md, section 7)",
		want: []string{"NOT OK  the base of PR #7 (the parent of D) is not origin/release-0.29"}},
	{name: "open PR: head moved", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		nn, c, _ := releasePR(t, r, rc1, 7, "OPEN")
		answerPR(r, rc1, 7, "OPEN", c, "D: "+nn+"\nC: "+c+"\nR: "+strings.Repeat("0", 40)+"\n")

		return ""
	}, state: "Release PR open, base or head changed", next: "gh pr close 7 --delete-branch",
		want: []string{"NOT OK  the head of PR #7 is not the R line of its body"}},
	{name: "merged PR: no tags", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		releasePR(t, r, rc1, 7, "MERGED")
		rebaseMerge(r, rc1)
		// The releaser's checkout is still at the old base, with the notes uncommitted.
		r.Git("reset", "-q", "--hard", "HEAD~3")
		writeNotes(r, rc1)

		return ""
	}, state: "Release PR merged, no tags",
		next: "make release VERSION=" + rc1 + ": it pushes the tag set",
		want: []string{"OK      the merged C", "has the tree of the reviewed C", "OK      the merged R",
			"INFO    a local copy of docs/releases/v0.29.0-rc.1.md blocks git switch; delete it"}},
	{name: "merged PR: tree differs", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		releasePR(t, r, rc1, 7, "MERGED")
		r.WriteFiles(map[string]string{"RELEASE.txt": "changed\n"})
		r.Git("add", "RELEASE.txt")
		r.Git("commit", "-q", "-s", "-m", "chore(release): "+rc1)
		r.WriteFiles(map[string]string{"RELEASE.txt": "R\n"})
		r.Git("add", "RELEASE.txt")
		r.Git("commit", "-q", "-s", "-m", "chore(release): "+rc1+": restore replaces")
		r.Push(branch)

		return ""
	}, state: "Release PR merged, no tags", next: "make release-revert VERSION=" + rc1 + ", then push and open the printed PR (release-guide.md, section 7)",
		want: []string{"has another tree than the reviewed C; revert the release (release-guide.md, section 7)"}},
	{name: "merged PR: stale local tags", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		releasePR(t, r, rc1, 7, "MERGED")
		rebaseMerge(r, rc1)
		r.Tag(rc1, "HEAD")
		r.Tag("lib/"+rc1, "HEAD")

		return ""
	}, state: "Release PR merged, no tags", next: "git tag -d v0.29.0-rc.1 lib/v0.29.0-rc.1; then make release",
		want: []string{"NOT OK  tag lib/v0.29.0-rc.1: local at", "not on origin",
			"NOT OK  local tags not on origin block the tag push; run git tag -d v0.29.0-rc.1 lib/v0.29.0-rc.1"}},
	{name: "merged PR: reverted", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		releasePR(t, r, rc1, 7, "MERGED")
		rebaseMerge(r, rc1)
		r.Git("revert", "--no-edit", "HEAD", "HEAD^", "HEAD~2")
		r.Push(branch)
		writeNotes(r, rc1)

		return ""
	}, state: "Release PR merged, v0.29.0-rc.1 reverted", next: "make release VERSION=" + rc1,
		want: []string{"INFO    v0.29.0-rc.1 is reverted on release-0.29", "OK      docs/releases/v0.29.0-rc.1.md is present"}},
	{name: "partial tag set", setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.Tag("lib/"+rc1, "HEAD")
		r.Push("lib/" + rc1)

		return ""
	}, state: "Some v0.29.0-rc.1 tags on origin, but not the whole tag set on one commit",
		next: "v0.29.0-rc.1 is burned: release one of v0.29.0-rc.2 v0.29.0 instead, with new notes (release-guide.md, section 7)",
		want: []string{"OK      tag lib/v0.29.0-rc.1: on origin at", "INFO    tag cmd/tool/v0.29.0-rc.1: not on origin",
			"v0.29.0-rc.1 is burned (release-guide.md, section 7)"}},
	{name: "tag set - no Release", proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")

		return ""
	}, state: "The whole tag set on origin, no GitHub Release", next: "make release VERSION=" + rc1 + ": it checks the proxy",
		want: []string{"OK      the whole tag set is on origin on", "OK      the proxy serves github.com/LFDT-Panurus/panurus@v0.29.0-rc.1 with the hashes of",
			"OK      the proxy serves github.com/LFDT-Panurus/panurus/lib@", "OK      the proxy serves github.com/LFDT-Panurus/panurus/cmd/tool@",
			"INFO    no GitHub Release for v0.29.0-rc.1", "INFO    no release.yml run titled 'release v0.29.0-rc.1'"}},
	{name: "tag set - proxy serves other hashes", proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")
		other, mod := t.TempDir(), t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module "+scripttest.RootPath+"\n\ngo 1.20\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(mod, "x.go"), []byte("package panurus\n"), 0o600))
		// New puts the helper in <root>/bin, next to the working clone.
		r.Cmd("", nil, filepath.Join(filepath.Dir(r.Dir), "bin", "scripttest-helper"), "add", other, scripttest.RootPath, rc1, mod)

		return other
	}, state: "The whole tag set on origin, no GitHub Release", next: "v0.29.0-rc.1 is burned: release one of",
		want: []string{"NOT OK  the proxy serves github.com/LFDT-Panurus/panurus@v0.29.0-rc.1 with hashes",
			"INFO    the proxy does not serve github.com/LFDT-Panurus/panurus/lib@v0.29.0-rc.1 yet"}},
	{name: "tag set - release.yml failed", proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")
		run(r, rc1, 57, "completed", "failure")

		return ""
	}, state: "The whole tag set on origin, no GitHub Release",
		next: "fix release.yml on main if needed, then make release VERSION=" + rc1 + " (release-guide.md, section 7)",
		want: []string{"NOT OK  release.yml run 57 concluded failure: " + runs + "57"}},
	{name: "draft Release", proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")
		release(r, rc1, true, true, "checksums.txt", "tool_linux_amd64.tar.gz")
		run(r, rc1, 58, "completed", "success")

		return ""
	}, state: "Draft Release exists", next: "review and publish the draft Release (release-guide.md, section 4, step 6)",
		want: []string{"INFO    draft Release: https://github.com/LFDT-Panurus/panurus/releases/tag/v0.29.0-rc.1",
			"OK      the pre-release flag is true", "OK      2 assets, checksums.txt among them", "OK      release.yml run 58 succeeded"}},
	{name: "draft Release: no checksums - wrong flag", proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")
		release(r, rc1, true, false, "tool_linux_amd64.tar.gz")

		return ""
	}, state: "Draft Release exists",
		next: "gh release delete " + rc1 + " --yes, then make release VERSION=" + rc1 + " (release-guide.md, section 7)",
		want: []string{"NOT OK  the pre-release flag is false, want true; run gh release edit v0.29.0-rc.1 --prerelease=true",
			"NOT OK  the Release has no checksums.txt asset"}},
	{name: "draft Release: release.yml still failed", proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")
		release(r, rc1, true, true, "checksums.txt")
		run(r, rc1, 59, "completed", "cancelled")

		return ""
	}, state: "Draft Release exists", next: "gh release delete " + rc1 + " --yes"},
	{name: "published RC", proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")
		release(r, rc1, false, true, "checksums.txt")

		return ""
	}, state: "Release published", next: "none: v0.29.0-rc.1 is complete", want: []string{"INFO    published Release:"}},
	{name: "published final - milestone open", version: final, proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(final, "HEAD")
		release(r, final, false, false, "checksums.txt")

		return ""
	}, state: "Release published", next: "close milestone v0.29.0 and create v0.29.1 (release-guide.md, section 4, step 6)",
		want: []string{"NOT OK  milestone v0.29.0 is open; close it", "OK      the pre-release flag is false"}},
	{name: "published final - milestone closed", version: final, proxied: true, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(final, "HEAD")
		release(r, final, false, false, "checksums.txt")
		r.GH.On(`[{"title":"v0.29.0","state":"closed"}]`, "api")

		return ""
	}, state: "Release published", next: "none: v0.29.0 is complete", want: []string{"OK      milestone v0.29.0 is closed, not open"}},
	{name: "gh release view fails", proxied: true, code: 1, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.TagAll(rc1, "HEAD")
		r.GH.Fail(1, "HTTP 502: Bad Gateway\n", "release", "view", rc1)

		return ""
	}, next: "fix the ERROR above, then rerun make release-status VERSION=" + rc1,
		want: []string{"ERROR   gh release view v0.29.0-rc.1 failed: HTTP 502: Bad Gateway", "STATE   unknown: a query failed"}},
	{name: "gh pr list fails", code: 1, setup: func(t *testing.T, r *scripttest.Repo) string {
		t.Helper()
		r.GH.Fail(1, "HTTP 401\n", "pr", "list")

		return ""
	}, want: []string{"ERROR   gh pr list of release PRs failed: HTTP 401", "STATE   unknown: a query failed"}},
}

// countingProxy serves dir as a GOPROXY over HTTP and counts the requests.
func countingProxy(t *testing.T, dir string) (string, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	fs := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n.Add(1)
		fs.ServeHTTP(w, req)
	}))
	t.Cleanup(srv.Close)

	return srv.URL, &n
}

// TestStates runs the script in each state of release-scripts.md, section 1.6, and checks the
// report, the state line, the next action, that it writes nothing, and that it queries the
// proxy only once origin has the tag set.
func TestStates(t *testing.T) {
	t.Parallel()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			version := c.version
			if version == "" {
				version = rc1
			}
			r := fixture(t, version)
			proxyDir := c.setup(t, r)
			if proxyDir == "" {
				proxyDir = r.Proxy
			}
			url, hits := countingProxy(t, proxyDir)
			before := r.OriginRefs()
			tags, status := r.Git("tag", "-l"), r.Git("status", "--porcelain", "--untracked-files=all")
			head := r.Git("rev-parse", "HEAD")

			res := r.Run(script, []string{"VERSION=" + version, "RELEASE_PROXY=" + url})

			out := res.Stdout
			require.Equal(t, c.code, res.Code, "stdout:\n%s\nstderr:\n%s", out, res.Stderr)
			if c.state != "" {
				assert.Contains(t, out, "\nSTATE   "+c.state+"\n")
			}
			if c.next != "" {
				assert.Contains(t, out, "\nNEXT    "+c.next)
			}
			for _, w := range c.want {
				assert.Contains(t, out, w)
			}
			if c.proxied {
				assert.Positive(t, hits.Load(), "the proxy was not queried")
			} else {
				assert.Zero(t, hits.Load(), "the proxy was queried before origin had the tag set")
			}
			r.AssertNoWrites(before)
			assert.Equal(t, tags, r.Git("tag", "-l"), "local tags changed")
			assert.Equal(t, status, r.Git("status", "--porcelain", "--untracked-files=all"), "the working tree changed")
			assert.Equal(t, head, r.Git("rev-parse", "HEAD"), "HEAD moved")
		})
	}
}

var docRow = regexp.MustCompile(`(?m)^\| ([^|]+?) \| [^|]+ \|$`)

// TestDocStates checks that the cases cover every state of release-scripts.md, section 1.6,
// and that each state the script prints is a row of that table.
func TestDocStates(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "development", "release-scripts.md"))
	require.NoError(t, err)
	_, sec, ok := strings.Cut(string(data), "### 1.6 Resuming\n")
	require.True(t, ok, "no section 1.6")
	sec, _, _ = strings.Cut(sec, "\n## ")
	var rows []string
	for _, m := range docRow.FindAllStringSubmatch(sec, -1) {
		if m[1] != "State" {
			rows = append(rows, strings.ReplaceAll(m[1], "`", ""))
		}
	}
	require.Len(t, rows, 9, "section 1.6 rows")

	covered := map[string]bool{}
	for _, c := range cases {
		if c.state == "" {
			continue
		}
		v := c.version
		if v == "" {
			v = rc1
		}
		row := strings.ReplaceAll(c.state, v, "vX")
		assert.Contains(t, rows, row, "case %q prints a state that is not a row of section 1.6", c.name)
		covered[row] = true
	}
	for _, row := range rows {
		assert.True(t, covered[row], "no case for the section 1.6 row %q", row)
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
		{want: "usage error: VERSION must match"},
		{env: []string{"VERSION=0.29.0"}, want: "usage error: VERSION must match"},
		{env: []string{"VERSION=v0.29.1-rc.1"}, want: "usage error: an RC is vM.N.0-rc.K"},
		{env: []string{"VERSION=" + rc1}, args: []string{"x"}, want: "usage error: release-status.sh takes no arguments"},
	} {
		res := r.Run(script, c.env, c.args...)
		assert.Equal(t, 2, res.Code, "stderr:\n%s", res.Stderr)
		assert.Contains(t, res.Stderr, c.want)
		assert.Empty(t, res.Stdout)
	}
	assert.Empty(t, r.GH.Calls())
}

// TestMissingTool checks that a missing tool exits 1 and ends with STATE unknown.
func TestMissingTool(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	bin := t.TempDir()
	for _, tool := range []string{"bash", "git", "go"} {
		p, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(p, filepath.Join(bin, tool)))
	}
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0o700))
	res := r.Run(script, []string{"VERSION=" + rc1, "PATH=" + bin})
	assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stderr, "required tool jq is not on PATH")
	assert.Contains(t, res.Stdout, "STATE   unknown: a query failed")
	assert.Contains(t, res.Stdout, "NEXT    install jq")
}

// TestDuplicateModule checks that a GO_MODULES parse error names its cause and ends with STATE unknown.
func TestDuplicateModule(t *testing.T) {
	t.Parallel()
	r := fixture(t, rc1)
	mk, err := os.ReadFile(filepath.Join(r.Dir, "Makefile"))
	require.NoError(t, err)
	dup := strings.Replace(string(mk), "GO_MODULES := . lib cmd/tool", "GO_MODULES := . lib cmd/tool lib", 1)
	require.NotEqual(t, string(mk), dup)
	r.WriteFiles(map[string]string{"Makefile": dup})
	r.Commit("chore: duplicate entry")
	r.Push(branch)
	res := r.Run(script, []string{"VERSION=" + rc1})
	assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stdout, "duplicate GO_MODULES entry 'lib'")
	assert.Contains(t, res.Stdout, "STATE   unknown")
}
