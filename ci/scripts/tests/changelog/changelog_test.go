/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package changelog_test tests ci/scripts/changelog.sh.
// See docs/development/release-scripts.md, section "changelog.sh".
package changelog_test

import (
	"encoding/json"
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

const script = "changelog.sh"

func TestMain(m *testing.M) { os.Exit(scripttest.Main(m)) }

// setup returns a synthetic repository released as v0.28.0 on main.
// Every commit maps to no PR unless a test says otherwise.
func setup(t *testing.T) *scripttest.Repo {
	t.Helper()
	r := scripttest.New(t)
	r.TagAll("v0.28.0", "HEAD")
	r.GH.On("[]", "api")

	return r
}

type pull struct {
	Number   int     `json:"number"`
	MergedAt *string `json:"merged_at"`
	Base     struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func newPull(number int, merged bool, base string) pull {
	p := pull{Number: number}
	if merged {
		at := "2026-01-01T00:00:00Z"
		p.MergedAt = &at
	}
	p.Base.Ref = base

	return p
}

// mapPR makes the fake gh map sha to pulls and answer gh pr view for each merged one.
func mapPR(t *testing.T, r *scripttest.Repo, sha string, pulls ...pull) {
	t.Helper()
	data, err := json.Marshal(pulls)
	require.NoError(t, err)
	r.GH.On(string(data), "api", "repos/LFDT-Panurus/panurus/commits/"+sha+"/pulls")
}

// viewPR makes the fake gh answer gh pr view number.
func viewPR(t *testing.T, r *scripttest.Repo, number int, title, author string) {
	t.Helper()
	v := struct {
		Title  string `json:"title"`
		Author struct {
			Login string `json:"login"`
		} `json:"author"`
		URL string `json:"url"`
	}{Title: title, URL: prURL(number)}
	v.Author.Login = author
	data, err := json.Marshal(v)
	require.NoError(t, err)
	r.GH.On(string(data), "pr", "view", strconv.Itoa(number))
}

// squash commits a squash-merged PR into main and maps it.
func squash(t *testing.T, r *scripttest.Repo, number int, title, author string) string {
	t.Helper()
	sha := r.CommitPR(title, number)
	mapPR(t, r, sha, newPull(number, true, "main"))
	viewPR(t, r, number, title, author)

	return sha
}

func prURL(number int) string {
	return "https://github.com/LFDT-Panurus/panurus/pull/" + strconv.Itoa(number)
}

func entry(title string, number int, author string) string {
	return "- " + title + " ([#" + strconv.Itoa(number) + "](" + prURL(number) + ")) @" + author
}

// section returns the body of the "## name" section of note, or "" when it is absent.
func section(note, name string) string {
	_, rest, ok := strings.Cut(note, "\n## "+name+"\n")
	if !ok {
		return ""
	}
	body, _, _ := strings.Cut(rest, "\n## ")

	return strings.TrimSpace(body)
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	require.NoError(t, err)

	return string(data)
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func goLine() string { return strings.TrimPrefix(runtime.Version(), "go") }

func TestSections(t *testing.T) {
	t.Parallel()
	r := setup(t)

	squash(t, r, 10, "feat(token): add X", "alice")
	squash(t, r, 11, "fix: reject empty owner", "bob")
	squash(t, r, 12, "perf(ttx): faster Y", "carol")
	squash(t, r, 13, "docs: explain Z", "dave")
	squash(t, r, 14, "ci: cache modules", "erin")
	squash(t, r, 15, "build(make): add target", "erin")
	squash(t, r, 16, "chore(deps): bump x", "dependabot")
	squash(t, r, 17, "Bump(deps): `y` to `v1.2.3`", "frank")
	squash(t, r, 18, "refactor: tidy W", "grace")
	squash(t, r, 19, "feat(token)!: drop V", "heidi")
	squash(t, r, 20, "fix(ttx): change U", "ivan")
	r.WriteFiles(map[string]string{"added.go": "package panurus\n\n// Added is new.\nfunc Added() {}\n"})
	squash(t, r, 21, "feat: add Added", "judy")

	// A rebase-merged PR: two commits without (#N), one PR.
	for _, s := range []string{"fix(lib): part one", "fix(lib): part two"} {
		sha := r.Commit(s)
		mapPR(t, r, sha, newPull(22, true, "release-0.29"))
	}
	viewPR(t, r, 22, "[release-0.29] fix(lib): backport T", "kim")

	// Several PRs: the lowest merged one into main or release-0.29 wins.
	sha := r.CommitPR("fix: several PRs", 30)
	mapPR(t, r, sha, newPull(31, true, "main"), newPull(25, false, "main"), newPull(24, true, "other"), newPull(30, true, "main"))
	viewPR(t, r, 30, "fix: several PRs", "leo")

	// No PR, and only unmerged or foreign PRs: Other, with the subject.
	r.Commit("chore: direct push")
	sha = r.Commit("chore: foreign PR only")
	mapPR(t, r, sha, newPull(40, false, "main"), newPull(41, true, "other"))

	// Release commits (D, L, C and R) and reverts are skipped: they have no gh rule of their own,
	// so a lookup would land them in Other.
	for _, s := range []string{
		"docs(release): v0.29.0-rc.1 notes",
		"chore(release): v0.29.0-rc.1: bump library requires",
		"chore(release): v0.29.0-rc.1",
		"chore(release): v0.29.0-rc.1: restore replaces",
		`Revert "chore(release): v0.29.0-rc.1"`,
	} {
		r.Commit(s)
	}
	r.ReleaseBranch("0.29")

	res := r.Run(script, []string{"VERSION=v0.29.0-rc.1"})
	require.Equal(t, 0, res.Code, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)
	assert.Contains(t, res.Stderr, "changelog.sh: PREV=v0.28.0")
	note := readFile(t, filepath.Join(r.Dir, "docs", "releases", "v0.29.0-rc.1.md"))

	assert.True(t, strings.HasPrefix(note, "# v0.29.0-rc.1\n\nFSC: v0.9.0\nGo: "+goLine()+"\n\n## Breaking changes\n"), note)
	assert.NotContains(t, note, "FSC commit:")
	assert.NotContains(t, note, "Upgrade guide:")
	assert.NotContains(t, note, "## FSC breaking changes")
	assert.NotContains(t, note, "## Retractions")

	// The sections come in the fixed order of the template.
	assert.Equal(t, []string{
		"## Breaking changes", "## Features", "## Fixes", "## Performance", "## Docs",
		"## CI/Build", "## Dependencies", "## Other", "## API changes per module",
	}, topHeaders(note), note)

	// Only the ! title marks a breaking change.
	assert.Equal(t, entry("feat(token)!: drop V", 19, "heidi"), section(note, "Breaking changes"))
	assert.Equal(t, entry("feat: add Added", 21, "judy")+"\n"+entry("feat(token): add X", 10, "alice"), section(note, "Features"))
	assert.Equal(t, entry("fix: several PRs", 30, "leo")+"\n"+entry("fix(lib): backport T", 22, "kim")+"\n"+
		entry("fix(ttx): change U", 20, "ivan")+"\n"+entry("fix: reject empty owner", 11, "bob"), section(note, "Fixes"))
	assert.Equal(t, entry("perf(ttx): faster Y", 12, "carol"), section(note, "Performance"))
	assert.Equal(t, entry("docs: explain Z", 13, "dave"), section(note, "Docs"))
	assert.Equal(t, entry("build(make): add target", 15, "erin")+"\n"+entry("ci: cache modules", 14, "erin"), section(note, "CI/Build"))
	assert.Equal(t, entry("Bump(deps): `y` to `v1.2.3`", 17, "frank")+"\n"+entry("chore(deps): bump x", 16, "dependabot"), section(note, "Dependencies"))
	assert.Equal(t, "- chore: foreign PR only\n- chore: direct push\n"+entry("refactor: tidy W", 18, "grace"), section(note, "Other"))
	assert.NotContains(t, note, "release): v0.29.0-rc.1")

	_, api, _ := strings.Cut(note, "\n## API changes per module\n")
	assert.Contains(t, api, "### "+scripttest.RootPath)
	assert.Contains(t, api, "Added")
	assert.NotContains(t, api, "gorelease")

	// The script writes only the notes file.
	assert.Equal(t, "?? docs/releases/v0.29.0-rc.1.md", r.Git("status", "--porcelain", "--untracked-files=all"))
}

func TestPrevDefault(t *testing.T) {
	t.Parallel()
	r := setup(t)
	for _, v := range []string{"v0.27.0", "v0.28.9", "v0.28.10"} {
		r.Commit("chore: before " + v)
		r.TagAll(v, "HEAD")
	}
	r.Commit("chore: before rc")
	r.TagAll("v0.29.0-rc.1", "HEAD")
	r.Commit("chore: before lib tag")
	r.Tag("lib/v0.28.11", "HEAD")
	r.Push("main", "lib/v0.28.11")
	r.ReleaseBranch("0.29")

	for _, version := range []string{"v0.29.0-rc.2", "v0.29.0"} {
		res := r.Run(script, []string{"VERSION=" + version, "DRY=1"})
		require.Equal(t, 0, res.Code, "%s: %s", version, res.Stderr)
		assert.Contains(t, res.Stderr, "changelog.sh: PREV=v0.28.10\n", version)
	}

	// Major boundary: the previous line of v1.0 is the last line of major 0.
	r.ReleaseBranch("1.0")
	res := r.Run(script, []string{"VERSION=v1.0.0-rc.1", "DRY=1"})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stderr, "changelog.sh: PREV=v0.28.10\n")

	// Patch: the previous tag on the line, not a higher tag elsewhere.
	r.Git("checkout", "-q", "release-0.29")
	r.Commit("chore: v0.29.0")
	r.Push("release-0.29")
	r.TagAll("v0.29.0", "HEAD")
	r.Commit("chore: v0.29.1")
	r.Push("release-0.29")
	r.TagAll("v0.29.1", "HEAD")
	r.Commit("fix: on the line")
	r.Push("release-0.29")
	r.Git("checkout", "-q", "main")
	r.Commit("chore: later main")
	r.Push("main")
	r.TagAll("v0.29.5", "HEAD")
	r.Git("checkout", "-q", "release-0.29")
	res = r.Run(script, []string{"VERSION=v0.29.2", "DRY=1"})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stderr, "changelog.sh: PREV=v0.29.1\n")
	assert.Contains(t, res.Stdout, "\n- fix: on the line\n")
	assert.NotContains(t, res.Stdout, "chore: v0.29.1")

	// An explicit PREV wins.
	res = r.Run(script, []string{"VERSION=v0.29.2", "PREV=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stderr, "changelog.sh: PREV=v0.29.0\n")
	assert.Contains(t, res.Stdout, "\n- chore: v0.29.1\n")
}

// TestPrevUnpublished checks that an auto-picked PREV without a published GitHub Release,
// such as a burned version, gives a warning (S9).
func TestPrevUnpublished(t *testing.T) {
	t.Parallel()
	r := setup(t)
	r.ReleaseBranch("0.29")
	const warning = "changelog.sh: WARNING: PREV v0.28.0 has no published GitHub Release; " +
		"if v0.28.0 is burned, set PREV to the last published version\n"
	for _, tc := range []struct {
		name    string
		answer  string // the gh release view answer; "" fails with not found
		env     []string
		warning bool
	}{
		{name: "no Release", warning: true},
		{name: "draft Release", answer: `{"isDraft":true}`, warning: true},
		{name: "published Release", answer: `{"isDraft":false}`},
		{name: "explicit PREV", env: []string{"PREV=v0.28.0"}},
	} {
		if tc.answer == "" {
			r.GH.Fail(1, "release not found\n", "release", "view", "v0.28.0")
		} else {
			r.GH.On(tc.answer, "release", "view", "v0.28.0")
		}
		res := r.Run(script, append([]string{"VERSION=v0.29.0", "DRY=1"}, tc.env...))
		require.Equal(t, 0, res.Code, "%s: %s", tc.name, res.Stderr)
		assert.Contains(t, res.Stderr, "changelog.sh: PREV=v0.28.0\n", tc.name)
		assert.Equal(t, tc.warning, strings.Contains(res.Stderr, warning), "%s: %s", tc.name, res.Stderr)
	}
}

func TestDryWritesNothing(t *testing.T) {
	t.Parallel()
	r := setup(t)
	squash(t, r, 10, "feat(token): add X", "alice")
	r.ReleaseBranch("0.29")
	before := r.OriginRefs()
	localBefore := r.Git("for-each-ref")

	res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "=== docs/releases/v0.29.0.md ===\n# v0.29.0\n")
	assert.Contains(t, res.Stdout, "\n## Features\n\n"+entry("feat(token): add X", 10, "alice")+"\n")
	assert.Empty(t, r.Git("status", "--porcelain", "--untracked-files=all"))
	assert.Equal(t, localBefore, r.Git("for-each-ref"))
	r.AssertNoWrites(before)
}

// TestCompatibility checks that the breaking-change label moves a PR to Breaking changes, and that the first
// paragraph of the Compatibility section of a PR body follows its entry (issue 2940).
func TestCompatibility(t *testing.T) {
	t.Parallel()
	r := setup(t)
	type view struct {
		Title  string `json:"title"`
		Author struct {
			Login string `json:"login"`
		} `json:"author"`
		URL    string `json:"url"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		Body string `json:"body"`
	}
	add := func(number int, title, body string, labels ...string) {
		sha := r.CommitPR(title, number)
		mapPR(t, r, sha, newPull(number, true, "main"))
		v := view{Title: title, URL: prURL(number), Body: body}
		v.Author.Login = "alice"
		for _, l := range labels {
			v.Labels = append(v.Labels, struct {
				Name string `json:"name"`
			}{l})
		}
		data, err := json.Marshal(v)
		require.NoError(t, err)
		r.GH.On(string(data), "pr", "view", strconv.Itoa(number))
	}
	add(10, "feat(zk): new framework", "## Summary\nx\n\n### Compatibility\nThis breaks the wire format.\nProvers must upgrade.\n\n### Testing\nt\n", "breaking-change")
	add(11, "fix(ttx): deliver metadata", "## Compatibility\r\nA node without the fix rejects it.\r\n\r\nMore.\n")
	add(12, "feat: label only", "no section", "breaking-change", "other")
	add(13, "fix: plain", "## Compatibility\n\n## Testing\nt\n", "bug")
	add(14, "fix: heading text only", "see Compatibility below\n")
	r.ReleaseBranch("0.29")

	res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, res.Stderr)
	note := res.Stdout
	// git log lists the newest commit first.
	assert.Equal(t, entry("feat: label only", 12, "alice")+"\n"+entry("feat(zk): new framework", 10, "alice")+
		"\n  - Compatibility: This breaks the wire format. Provers must upgrade.", section(note, "Breaking changes"))
	assert.Equal(t, entry("fix: heading text only", 14, "alice")+"\n"+entry("fix: plain", 13, "alice")+"\n"+
		entry("fix(ttx): deliver metadata", 11, "alice")+"\n  - Compatibility: A node without the fix rejects it.", section(note, "Fixes"))
	assert.Empty(t, section(note, "Features"))
}

func TestFSCPseudoVersion(t *testing.T) {
	t.Parallel()
	r := setup(t)
	const pseudo = "v0.9.1-0.20260101000000-abcdefabcdef"
	stub := t.TempDir()
	writeFile(t, filepath.Join(stub, "go.mod"), "module "+scripttest.FSCPath+"\n\ngo 1.20\n")
	writeFile(t, filepath.Join(stub, "fsc.go"), "// Package fsc is a stub.\npackage fsc\n\n// Version returns the stub version.\nfunc Version() string { return \"pseudo\" }\n")
	// The harness puts its helper on the PATH of Env; it adds the pseudo-version to the proxy.
	r.Cmd("", nil, "bash", "-c", `exec scripttest-helper add "$@"`, "bash", r.Proxy, scripttest.FSCPath, pseudo, stub)
	r.Cmd("", []string{"GOWORK=off"}, "go", "mod", "edit", "-require="+scripttest.FSCPath+"@"+pseudo)
	for _, m := range scripttest.Modules {
		r.Cmd(filepath.Join(r.Dir, m), []string{"GOWORK=off"}, "go", "mod", "tidy")
	}
	r.Commit("chore: pseudo FSC")
	r.ReleaseBranch("0.29")

	res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, res.Stderr)
	assert.Contains(t, res.Stdout, "\nFSC: "+pseudo+"\nFSC commit: abcdefabcdef (TODO: reason)\nGo: ")
}

// TestFSCSupport checks that the note warns when FSC no longer supports the FSC minor of the line (issue 2940).
func TestFSCSupport(t *testing.T) {
	t.Parallel()
	const (
		tagsArg = "repos/hyperledger-labs/fabric-smart-client/tags?per_page=100"
		warning = "FSC: v0.9.0\nWARNING: FSC supports only v0.30 and v0.31; line 0.29 gets no FSC fixes\nGo: "
	)
	for name, tc := range map[string]struct {
		tags       string // the FSC tags answered by the fake gh; empty: no rule, gh fails
		wantNote   string
		wantStderr string
	}{
		"minor not supported": {
			tags:     `[{"name":"v0.31.1"},{"name":"v0.30.2"},{"name":"v0.9.0"},{"name":"v0.29.2"},{"name":"v0.32.0-rc.1"}]`,
			wantNote: warning,
		},
		"minor supported": {
			tags:     `[{"name":"v0.10.1"},{"name":"v0.9.0"},{"name":"v0.8.3"}]`,
			wantNote: "FSC: v0.9.0\nGo: ",
		},
		"cannot tell": {
			wantNote: "FSC: v0.9.0\nGo: ", wantStderr: "WARNING: cannot check whether FSC supports v0.9.0",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := setup(t)
			r.ReleaseBranch("0.29")
			if tc.tags != "" {
				r.GH.On(tc.tags, "api", tagsArg)
			}

			res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
			require.Equal(t, 0, res.Code, res.Stderr)
			assert.Contains(t, res.Stdout, "\n"+tc.wantNote)
			assert.Equal(t, strings.Contains(tc.wantNote, "WARNING"), strings.Contains(res.Stdout, "WARNING"), res.Stdout)
			if tc.wantStderr != "" {
				assert.Contains(t, res.Stderr, tc.wantStderr)
			} else {
				assert.NotContains(t, res.Stderr, "cannot check whether FSC")
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	r := setup(t)
	r.ReleaseBranch("0.29")
	before := r.OriginRefs()

	cases := []struct {
		name   string
		env    []string
		code   int
		reason string
		prep   func()
	}{
		{name: "no VERSION", code: 2, reason: "VERSION is required"},
		{name: "bad VERSION", env: []string{"VERSION=0.29.0"}, code: 2, reason: "does not match"},
		{name: "leading zero", env: []string{"VERSION=v0.029.0"}, code: 2, reason: "does not match"},
		{name: "RC zero", env: []string{"VERSION=v0.29.0-rc.0"}, code: 2, reason: "does not match"},
		{name: "patch RC", env: []string{"VERSION=v0.29.1-rc.1"}, code: 2, reason: "an RC must be vM.N.0-rc.K"},
		{name: "bad DRY", env: []string{"VERSION=v0.29.0", "DRY=yes"}, code: 2, reason: "DRY must be 1"},
		{name: "RC PREV", env: []string{"VERSION=v0.29.0", "PREV=v0.28.0-rc.1"}, code: 2, reason: "must be a final version"},
		{name: "unknown PREV", env: []string{"VERSION=v0.29.0", "PREV=v0.27.0"}, code: 1, reason: "tag v0.27.0 does not exist"},
		{name: "no release branch", env: []string{"VERSION=v0.30.0"}, code: 1, reason: "origin/release-0.30 does not exist"},
		{
			name: "HEAD ahead of origin", env: []string{"VERSION=v0.29.0"}, code: 1, reason: "is not origin/release-0.29",
			prep: func() { r.Commit("chore: local only") },
		},
		{
			name: "HEAD on another branch", env: []string{"VERSION=v0.29.0"}, code: 1, reason: "is not origin/release-0.29",
			prep: func() { r.Git("checkout", "-q", "-B", "other", "origin/main"); r.Commit("chore: elsewhere") },
		},
		{
			name: "uncommitted notes exist", env: []string{"VERSION=v0.29.0"}, code: 1, reason: "docs/releases/v0.29.0.md already exists; delete it to regenerate",
			prep: func() {
				r.Git("checkout", "-q", "-B", "release-0.29", "origin/release-0.29")
				r.WriteFiles(map[string]string{"docs/releases/v0.29.0.md": "# v0.29.0\n"})
			},
		},
		{
			name: "notes exist", env: []string{"VERSION=v0.29.0"}, code: 1, reason: "docs/releases/v0.29.0.md already exists; delete it to regenerate",
			prep: func() {
				r.Git("checkout", "-q", "-B", "release-0.29", "origin/release-0.29")
				r.WriteFiles(map[string]string{"docs/releases/v0.29.0.md": "# v0.29.0\n"})
				r.Commit("docs(release): v0.29.0 notes")
				r.Push("release-0.29")
				before = r.OriginRefs()
			},
		},
	}
	for _, c := range cases {
		if c.prep != nil {
			c.prep()
		}
		status := r.Git("status", "--porcelain", "--untracked-files=all")
		res := r.Run(script, c.env)
		assert.Equal(t, c.code, res.Code, "%s: %s", c.name, res.Stderr)
		assert.Contains(t, res.Stderr, "changelog.sh: ", c.name)
		assert.Contains(t, res.Stderr, c.reason, c.name)
		assert.Empty(t, res.Stdout, c.name)
		assert.Equal(t, status, r.Git("status", "--porcelain", "--untracked-files=all"), c.name)
		r.AssertNoWrites(before)
	}
}
