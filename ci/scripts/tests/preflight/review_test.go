/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package preflight

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	headers  = []string{"Releaser's machine:", "Dependency licenses:", "First-release setup:"}
	itemLine = regexp.MustCompile(`^(OK      \S.*|NOT OK  [^:]+: \S.*|CHECK   \S.*)$`)
)

// envPath returns the PATH entry of env, or "".
func envPath(env []string) string {
	return envValue(env, "PATH")
}

// envValue returns the value of key in env; the last entry wins.
func envValue(env []string, key string) string {
	v := ""
	for _, e := range env {
		if x, ok := strings.CutPrefix(e, key+"="); ok {
			v = x
		}
	}

	return v
}

// pathWithout returns path with tool hidden: each directory that holds tool is replaced
// by a directory of symlinks to its other entries.
func pathWithout(t *testing.T, path, tool string) string {
	t.Helper()
	var out []string
	for _, dir := range filepath.SplitList(path) {
		if _, err := os.Stat(filepath.Join(dir, tool)); err != nil {
			out = append(out, dir)

			continue
		}
		shadow := t.TempDir()
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			if e.Name() == tool {
				continue
			}
			require.NoError(t, os.Symlink(filepath.Join(dir, e.Name()), filepath.Join(shadow, e.Name())))
		}
		out = append(out, shadow)
	}
	p := strings.Join(out, string(os.PathListSeparator))
	_, err := lookPath(p, tool)
	require.Error(t, err, "%s is still on PATH", tool)

	return p
}

// lookPath finds name in path.
func lookPath(path, name string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		f := filepath.Join(dir, name)
		if st, err := os.Stat(f); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return f, nil
		}
	}

	return "", errors.Errorf("%s not found", name)
}

// withPath returns env with PATH replaced by path (the last PATH entry wins).
func withPath(env []string, path string) []string {
	return append(slices.Clone(env), "PATH="+path)
}

// fullPath returns the PATH that a run with env sees.
func fullPath(r *scripttest.Repo, env []string) string {
	if p := envPath(env); p != "" {
		return p
	}

	return envPath(r.Env)
}

// assertFormat checks that every output line is a header, an item line or the summary (P1).
func assertFormat(t *testing.T, stdout string) {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimRight(stdout, "\n"), "\n") {
		if line == "" || slices.Contains(headers, line) || strings.HasPrefix(line, "All checked items are OK.") ||
			strings.HasPrefix(line, "Some items are NOT OK.") {
			continue
		}
		assert.Regexp(t, itemLine, line)
	}
}

// localState returns the local refs, HEAD and git status of r.
func localState(r *scripttest.Repo) string {
	return r.Git("for-each-ref", "--format=%(refname) %(objectname)") + "\n" + r.Git("rev-parse", "HEAD") + "\n" +
		r.Git("status", "--porcelain", "--untracked-files=all")
}

// P1, P2, P3: line format, read-only locally and on origin, exit code.
func TestFormatAndReadOnly(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(r *scripttest.Repo)
		code  int
	}{
		{name: "all ok", setup: func(*scripttest.Repo) {}, code: 0},
		{name: "not ok", setup: func(r *scripttest.Repo) {
			r.GH.Fail(1, "HTTP 404", "api", repo+"/labels/release")
		}, code: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, env := ready(t)
			c.setup(r)
			before, local := r.OriginRefs(), localState(r)
			res := r.Run(script, env)
			require.Equal(t, c.code, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assertFormat(t, res.Stdout)
			assert.Contains(t, res.Stdout, "CHECK   ")
			r.AssertNoWrites(before)
			assert.Equal(t, local, localState(r), "local repository changed")
		})
	}
}

// P3: a run outside a git repository is a usage error.
func TestNotInRepository(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	dir := t.TempDir()
	cmd := exec.Command("bash", filepath.Join(r.ScriptsDir, script))
	cmd.Dir = dir
	cmd.Env = append(append(append([]string{}, r.Env...), env...), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 2, exitErr.ExitCode())
	assert.Contains(t, stderr.String(), "not inside a git repository")
}

// P4, P5, P6, P7, P8, P11, P12: NOT OK cases that TestNotOK does not cover.
func TestNotOKMore(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, r *scripttest.Repo, env []string) []string
		want  string
	}{
		{name: "two scopes missing", setup: func(_ *testing.T, r *scripttest.Repo, env []string) []string {
			r.GH.On("  - Token scopes: 'repo'\n", "auth", "status")

			return env
		}, want: "NOT OK  gh scopes: missing workflow project; run gh auth refresh -s workflow,project"},
		{name: "gh not on path", setup: func(t *testing.T, r *scripttest.Repo, env []string) []string {
			t.Helper()

			return withPath(env, pathWithout(t, fullPath(r, env), "gh"))
		}, want: "NOT OK  gh login: gh is not on PATH"},
		{name: "role api fails", setup: func(_ *testing.T, r *scripttest.Repo, env []string) []string {
			r.GH.Fail(1, "HTTP 500", "api", repo)

			return env
		}, want: "NOT OK  repository role: gh api repos/LFDT-Panurus/panurus failed"},
		{name: "no origin", setup: func(_ *testing.T, r *scripttest.Repo, env []string) []string {
			r.Git("remote", "remove", "origin")

			return env
		}, want: "NOT OK  origin: the repository has no remote origin"},
		{name: "rulesets api fails", setup: func(_ *testing.T, r *scripttest.Repo, env []string) []string {
			r.GH.Fail(1, "HTTP 403", "api", repo+"/rulesets")

			return env
		}, want: "NOT OK  rulesets: gh api repos/LFDT-Panurus/panurus/rulesets failed"},
		{name: "label breaking-change missing", setup: func(_ *testing.T, r *scripttest.Repo, env []string) []string {
			r.GH.Fail(1, "HTTP 404", "api", repo+"/labels/breaking-change")

			return env
		}, want: "NOT OK  label 'breaking-change': missing; run gh label create breaking-change"},
		{name: "go env -w", setup: func(t *testing.T, _ *scripttest.Repo, env []string) []string {
			t.Helper()
			f := filepath.Join(t.TempDir(), "goenv")
			require.NoError(t, os.WriteFile(f, []byte("GOPRIVATE=example.com\n"), 0o600))

			return append(env, "GOENV="+f)
		}, want: "NOT OK  go env: set: GOPRIVATE=example.com"},
	}
	for _, name := range []string{"GOFLAGS", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOINSECURE"} {
		value := "example.com"
		if name == "GOFLAGS" {
			value = "-mod=mod"
		}
		cases = append(cases, struct {
			name  string
			setup func(t *testing.T, r *scripttest.Repo, env []string) []string
			want  string
		}{name: "shell " + name, setup: func(_ *testing.T, _ *scripttest.Repo, env []string) []string {
			return append(env, name+"="+value)
		}, want: "NOT OK  go env: set: " + name + "=" + value})
	}
	for _, tool := range []string{"jq", "apidiff", "govulncheck"} {
		cases = append(cases, struct {
			name  string
			setup func(t *testing.T, r *scripttest.Repo, env []string) []string
			want  string
		}{name: "missing " + tool, setup: func(t *testing.T, r *scripttest.Repo, env []string) []string {
			t.Helper()

			return withPath(env, pathWithout(t, fullPath(r, env), tool))
		}, want: "NOT OK  tools on PATH: missing " + tool + "; install git, go, jq and gh, then run make install-tools"})
	}
	for _, rs := range []string{"Release branches", "Release-branch creation", "Tag creation", "Tag immutability"} {
		cases = append(cases, struct {
			name  string
			setup func(t *testing.T, r *scripttest.Repo, env []string) []string
			want  string
		}{name: "ruleset absent " + rs, setup: func(_ *testing.T, r *scripttest.Repo, env []string) []string {
			var others []string
			for _, o := range []string{"Release branches", "Release-branch creation", "Tag creation", "Tag immutability"} {
				if o != rs {
					others = append(others, `{"name":"`+o+`","enforcement":"active"}`)
				}
			}
			r.GH.On("["+strings.Join(others, ",")+"]", "api", repo+"/rulesets")

			return env
		}, want: "NOT OK  ruleset '" + rs + "': missing or not active"})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, env := ready(t)
			env = c.setup(t, r, env)
			before := r.OriginRefs()
			res := r.Run(script, env)
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, c.want)
			assertFormat(t, res.Stdout)
			r.AssertNoWrites(before)
		})
	}
}

// P4, P11, P13: the Admin role, every ruleset by name, and every CHECK item.
func TestAllOKItems(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	r.GH.On(`{"permissions":{"admin":true,"maintain":true},"delete_branch_on_merge":true}`, "api", repo)
	res := r.Run(script, env)
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	want := []string{
		"OK      repository role: Admin",
		"OK      gh logged in to github.com",
		"OK      tools on PATH: git, go, jq, gh, apidiff, govulncheck",
		"OK      label 'release' exists",
		"CHECK   immutable releases are enabled",
		"CHECK   the retract blocks of release-process.md, section 8.5, are on main",
		"CHECK   codeql-analysis.yml runs on release-*, and the ruleset 'Release branches' requires its Analyze check (release-process.md, section 12.3)",
		"CHECK   make release VERSION=<first version> DRY=1 reaches \"Phases 0 and 1 passed\"",
	}
	for _, rs := range []string{"Release branches", "Release-branch creation", "Tag creation", "Tag immutability"} {
		want = append(want, "OK      ruleset '"+rs+"' is active (its rules are not checked)")
	}
	for _, w := range want {
		assert.Contains(t, res.Stdout, w)
	}
}

// itemsMentioning returns the item lines of stdout that contain every word, case-insensitively.
func itemsMentioning(stdout string, words ...string) []string {
	var hits []string
	for line := range strings.SplitSeq(stdout, "\n") {
		if !itemLine.MatchString(line) {
			continue
		}
		l := strings.ToLower(line)
		all := true
		for _, w := range words {
			all = all && strings.Contains(l, strings.ToLower(w))
		}
		if all {
			hits = append(hits, line)
		}
	}

	return hits
}

// P14, P15: release-guide.md, section 1, says the script checks every setup item, each one
// as OK, NOT OK or CHECK. These subtests assert that documented behaviour.
func TestSetupItemsReported(t *testing.T) {
	t.Parallel()
	r, env := ready(t)
	res := r.Run(script, env)
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	cases := []struct {
		name  string
		words []string
	}{
		// P14: release-guide.md:38.
		{name: "release tooling on main: release.yml", words: []string{"release.yml"}},
		{name: "release tooling on main: apidiff.yml", words: []string{"apidiff.yml"}},
		{name: "release tooling on main: .goreleaser.yaml", words: []string{".goreleaser.yaml"}},
		// P15: release-process.md, section 12.
		{name: "12.1 main ruleset", words: []string{"main", "ruleset"}},
		{name: "12.1 MAINTAINERS.md members hold Maintain", words: []string{"MAINTAINERS.md"}},
		{name: "12.2 release environment allows only main", words: []string{"environment", "only", "main"}},
		{name: "12.2 2FA", words: []string{"2FA"}},
		{name: "12.2 immutable releases", words: []string{"immutable releases"}},
		{name: "12.2 head branch deletion", words: []string{"head branches"}},
		{name: "12.3 CI workflows", words: []string{"CI workflows"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			assert.NotEmpty(t, itemsMentioning(res.Stdout, c.words...), "no item line mentions %q:\n%s", c.words, res.Stdout)
		})
	}
	// The environment check says it skips the branch policy that section 12.2 requires.
	assert.NotContains(t, res.Stdout, "its branch policy is not checked", "P15: the release environment branch policy is not checked")
}
