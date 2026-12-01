/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package release_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests of this file check the claims of docs/development/release-scripts.md section 1
// that release_test.go does not cover.

// envValue returns the value of key in r.Env.
func envValue(r *scripttest.Repo, key string) string {
	v := ""
	for _, e := range r.Env {
		if x, ok := strings.CutPrefix(e, key+"="); ok {
			v = x
		}
	}

	return v
}

// writeExec writes an executable script name into dir.
func writeExec(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700))
}

// shimPath returns the extra PATH entry that puts dir in front of the PATH of r.Env.
func shimPath(r *scripttest.Repo, dir string) string {
	return "PATH=" + dir + string(os.PathListSeparator) + envValue(r, "PATH")
}

// goShim writes a go wrapper into a new directory. It logs every call as a JSON line to the
// returned log, runs snippet (bash, with "$@" and $REALGO), then runs the real go.
func goShim(t *testing.T, r *scripttest.Repo, snippet string) (string, string) {
	t.Helper()
	realGo, err := exec.LookPath("go")
	require.NoError(t, err)
	dir := filepath.Join(t.TempDir(), "goshim")
	log := filepath.Join(dir, "go.log")
	writeExec(t, dir, "go", "#!/usr/bin/env bash\n"+
		"REALGO="+shellQuote(realGo)+"\n"+
		`jq -cn --arg pwd "$PWD" --arg tc "${GOTOOLCHAIN-}" --arg flags "${GOFLAGS-}" --arg cache "${GOMODCACHE-}" `+
		`--arg gcc "${GIT_CONFIG_COUNT-}" --arg noproxy "${GONOPROXY-}" --arg args "$*" `+
		`'{pwd: $pwd, toolchain: $tc, goflags: $flags, modcache: $cache, gitConfigCount: $gcc, noproxy: $noproxy, args: $args}' >>`+
		shellQuote(log)+"\n"+snippet+"\nexec \"$REALGO\" \"$@\"\n")

	return shimPath(r, dir), log
}

type goCall struct {
	Pwd, Toolchain, Goflags, Modcache, GitConfigCount, Noproxy, Args string
}

func goCalls(t *testing.T, log string) []goCall {
	t.Helper()
	data, err := os.ReadFile(log)
	require.NoError(t, err)
	var calls []goCall
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var c goCall
		require.NoError(t, json.Unmarshal([]byte(line), &c), line)
		calls = append(calls, c)
	}

	return calls
}

// clockShim writes date and sleep shims: each date +%s call is 1,000,000 seconds after the
// previous one, and sleep returns at once. Every deadline of release.sh expires at its first check.
func clockShim(t *testing.T, r *scripttest.Repo) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clock")
	counter := shellQuote(filepath.Join(dir, "n"))
	writeExec(t, dir, "date", "#!/usr/bin/env bash\nn=$(cat "+counter+" 2>/dev/null || echo 0)\n"+
		"echo $((n + 1)) >"+counter+"\necho $((1000 + n * 1000000))\n")
	writeExec(t, dir, "sleep", "#!/usr/bin/env bash\nexit 0\n")

	return dir
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// syncBuffer is a bytes.Buffer safe for a writer goroutine and a polling reader.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// proc is a running release.sh with an open stdin.
type proc struct {
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	stdout, stderr *syncBuffer
}

// start runs release.sh like r.Run, but with a stdin pipe that stays open until closed.
func start(t *testing.T, r *scripttest.Repo, extra []string) *proc {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join(r.ScriptsDir, script))
	cmd.Dir = r.Dir
	cmd.Env = append(append([]string{}, r.Env...), extra...)
	p := &proc{cmd: cmd, stdout: &syncBuffer{}, stderr: &syncBuffer{}}
	cmd.Stdout, cmd.Stderr = p.stdout, p.stderr
	var err error
	p.stdin, err = cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	return p
}

// waitFor waits until stdout contains s, or fails the test after 5 minutes.
func (p *proc) waitFor(t *testing.T, s string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Minute)
	for !strings.Contains(p.stdout.String(), s) {
		require.True(t, time.Now().Before(deadline), "timed out waiting for %q\nstdout:\n%s\nstderr:\n%s", s, p.stdout, p.stderr)
		time.Sleep(100 * time.Millisecond)
	}
}

// wait waits for the exit and returns the exit code.
func (p *proc) wait(t *testing.T) int {
	t.Helper()
	err := p.cmd.Wait()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)

	return exitErr.ExitCode()
}

// runAnswer runs release.sh with answer on stdin.
func runAnswer(t *testing.T, r *scripttest.Repo, extra []string, answer string) scripttest.Result {
	t.Helper()
	p := start(t, r, extra)
	_, err := io.WriteString(p.stdin, answer)
	require.NoError(t, err)
	require.NoError(t, p.stdin.Close())
	code := p.wait(t)

	return scripttest.Result{Code: code, Stdout: p.stdout.String(), Stderr: p.stderr.String()}
}

// assertErrorLines checks that every stderr line but the WARNING lines starts with "release.sh: phase <phase>: ".
func assertErrorLines(t *testing.T, stderr, phase string) {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimRight(stderr, "\n"), "\n") {
		if strings.HasPrefix(line, "release.sh: WARNING: ") {
			continue
		}
		assert.True(t, strings.HasPrefix(line, "release.sh: phase "+phase+": "), "error line without the phase prefix: %q", line)
	}
}

// assertOwnLines checks that every stderr line of release.sh itself ("release.sh: ...") but the
// WARNING lines starts with "release.sh: phase <phase>: ". Lines of failing tools are not checked.
func assertOwnLines(t *testing.T, stderr, phase string) {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimRight(stderr, "\n"), "\n") {
		if !strings.HasPrefix(line, "release.sh: ") || strings.HasPrefix(line, "release.sh: WARNING: ") {
			continue
		}
		assert.True(t, strings.HasPrefix(line, "release.sh: phase "+phase+": "), "error line without the phase prefix: %q", line)
	}
}

// localTags returns the local tags of version.
func localTags(r *scripttest.Repo, version string) string {
	return r.Git("tag", "--list", version, "*/"+version)
}

// mergedRelease sets up the state "release PR merged, no tags" and returns the merged C.
func mergedRelease(t *testing.T, r *scripttest.Repo) string {
	t.Helper()
	releasePR(t, r, rc1, 7, "MERGED")
	rebaseMerge(r, rc1)

	return r.Git("rev-parse", "HEAD^")
}

// R4: DRY=1 still runs git fetch --prune --tags origin.
func TestDryFetches(t *testing.T) {
	t.Parallel()
	r := fixture(t)
	r.TagAll(rc1, "HEAD")
	r.GH.On(`{"isDraft":false}`, "release", "view", rc1)
	r.Git("push", "-q", "origin", "HEAD:refs/heads/stale")
	r.Git("fetch", "-q", "origin")
	require.NotEmpty(t, r.Git("branch", "-r", "--list", "origin/stale"))
	// On origin only: a new tag, and the deletion of stale.
	r.Cmd("", nil, "git", "--git-dir", r.Origin, "tag", "probe", "HEAD")
	r.Cmd("", nil, "git", "--git-dir", r.Origin, "update-ref", "-d", "refs/heads/stale")
	before := r.OriginRefs()

	res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1"})
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
	assert.Equal(t, "probe", r.Git("tag", "--list", "probe"), "DRY=1 did not fetch the tags")
	assert.Empty(t, r.Git("branch", "-r", "--list", "origin/stale"), "DRY=1 did not prune")
	r.AssertNoWrites(before)
}

// R8: a non-default RELEASE_PROXY or RELEASE_SUMDB prints a WARNING; the defaults print none.
func TestTestOnlyWarnings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		env   []string
		proxy bool
		sumdb bool
	}{
		{name: "test proxy and sumdb", proxy: true, sumdb: true},
		{name: "defaults", env: []string{"RELEASE_PROXY=", "RELEASE_SUMDB="}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			// The first check refuses, so that the run uses no network.
			r.GH.Fail(1, "not logged in\n", "auth", "status", "--hostname", "github.com")
			res := r.Run(script, append([]string{"VERSION=" + rc1}, c.env...))
			require.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Equal(t, c.proxy, strings.Contains(res.Stderr, "release.sh: WARNING: RELEASE_PROXY is"), res.Stderr)
			assert.Equal(t, c.sumdb, strings.Contains(res.Stderr, "release.sh: WARNING: RELEASE_SUMDB is"), res.Stderr)
		})
	}
}

// R10: a signal exits 130 and removes the worktree, the caches and the local tags.
func TestSignal(t *testing.T) {
	t.Parallel()
	signal := func(t *testing.T, r *scripttest.Repo, sig syscall.Signal, prompt string, tags bool) {
		t.Helper()
		before := r.OriginRefs()
		p := start(t, r, []string{"VERSION=" + rc1})
		p.waitFor(t, prompt)
		if tags {
			require.NotEmpty(t, localTags(r, rc1))
		} else {
			require.Len(t, strings.Split(r.Git("worktree", "list"), "\n"), 2, "Phase 1 worktree")
		}
		require.NoError(t, p.cmd.Process.Signal(sig))
		code := p.wait(t)
		assert.Equal(t, 130, code, "%v: stdout:\n%s\nstderr:\n%s", sig, p.stdout, p.stderr)
		assert.Empty(t, localTags(r, rc1), "%v: local tags left behind", sig)
		if tags {
			assert.Contains(t, p.stdout.String(), "deleted local tag cmd/tool/"+rc1, sig)
		}
		r.AssertNoWrites(before)
		assertNothingLeft(t, r)
	}
	// At the Phase 2 prompt, the Phase 1 worktree and module cache exist.
	t.Run("TERM at the Phase 2 prompt", func(t *testing.T) {
		t.Parallel()
		r := fixture(t)
		writeNotes(r, rc1)
		signal(t, r, syscall.SIGTERM, "push rel/"+rc1+" to origin", false)
	})
	// At the tag prompt, the local tags exist.
	t.Run("INT TERM HUP at the tag prompt", func(t *testing.T) {
		t.Parallel()
		r := fixture(t)
		mergedRelease(t, r)
		for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
			signal(t, r, sig, "push the tag set to origin [y/N]", true)
		}
	})
}

// R11: each error line starts with "release.sh: phase <n>:", also for multi-line messages.
func TestErrorLinePrefix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		version string
		setup   func(t *testing.T, r *scripttest.Repo)
		code    int
		want    string
		// passthrough is the stderr of a failing tool call. It reaches the terminal without the prefix.
		passthrough string
	}{
		{name: "multi-line message", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.GH.Fail(1, "HTTP 502: Bad Gateway\nsecond line\n", "release", "view", rc1)
		}, code: 1, want: "release.sh: phase 0: second line"},
		{name: "failing gh call", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.Fail(1, "HTTP 500\n", "api", milestones)
		}, code: 1, want: "release.sh: phase 0: gh api repos/LFDT-Panurus/panurus/milestones failed", passthrough: "HTTP 500\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			if c.setup != nil {
				c.setup(t, r)
			}
			version := c.version
			if version == "" {
				version = rc1
			}
			writeNotes(r, version)
			res := r.Run(script, []string{"VERSION=" + version, "DRY=1"})
			require.Equal(t, c.code, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stderr, c.want)
			stderr := res.Stderr
			if c.passthrough != "" {
				require.Contains(t, stderr, c.passthrough)
				stderr = strings.Replace(stderr, c.passthrough, "", 1)
			}
			assertErrorLines(t, stderr, "0")
			if c.name == "multi-line message" {
				res = r.Run(script, []string{"VERSION=v0.29.0-rc.01"})
				require.Equal(t, 2, res.Code)
				assert.Contains(t, res.Stderr, "release.sh: phase 0: usage error")
				assertErrorLines(t, res.Stderr, "0")
			}
		})
	}
}

// R12, R20, R44: Phase 1 resolves Panurus modules from a throwaway clone and GOMODCACHE, with
// GIT_CONFIG_COUNT and not the git config; C builds with -mod=readonly and passes go mod verify;
// every go command after Phase 0 runs with GOTOOLCHAIN=go<go line of the root go.mod>.
func TestLocalCloneEnvironment(t *testing.T) {
	t.Parallel()
	r := fixture(t)
	writeNotes(r, rc1)
	home := envValue(r, "HOME")
	gitconfig, err := os.ReadFile(filepath.Join(home, ".gitconfig"))
	require.NoError(t, err)
	repoConfig := r.Git("config", "--local", "--list")
	goLine := r.Cmd("", nil, "go", "mod", "edit", "-json")
	var m struct{ Go string }
	require.NoError(t, json.Unmarshal([]byte(goLine), &m))
	path, log := goShim(t, r, "")

	res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1", path})
	require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)

	after, err := os.ReadFile(filepath.Join(home, ".gitconfig"))
	require.NoError(t, err)
	assert.Equal(t, string(gitconfig), string(after), "~/.gitconfig changed")
	assert.Equal(t, repoConfig, r.Git("config", "--local", "--list"), ".git/config changed")
	assert.NotContains(t, r.Git("config", "--global", "--list"), "insteadof")
	// No Panurus module at rc1 in the user's module cache.
	userCache := envValue(r, "GOMODCACHE")
	require.NoError(t, filepath.Walk(userCache, func(p string, _ os.FileInfo, err error) error {
		if err == nil {
			assert.NotContains(t, p, rc1, "user module cache holds %s", p)
		}

		return nil
	}))

	tmp := envValue(r, "TMPDIR")
	var build, verify, lc bool
	for _, c := range goCalls(t, log) {
		if c.GitConfigCount != "" {
			lc = true
			assert.Equal(t, "1", c.GitConfigCount)
			assert.Equal(t, scripttest.RootPath, c.Noproxy, c.Args)
			assert.True(t, strings.HasPrefix(c.Modcache, tmp+"/release."), "local-clone GOMODCACHE %s is not throwaway", c.Modcache)
		}
		if strings.HasPrefix(c.Args, "mod tidy") || strings.HasPrefix(c.Args, "build") || c.Args == "mod verify" {
			assert.Equal(t, "go"+m.Go, c.Toolchain, "GOTOOLCHAIN of go %s in %s", c.Args, c.Pwd)
		}
		if !strings.HasSuffix(c.Pwd, "/wt/"+scripttest.ToolDir) || c.GitConfigCount == "" {
			continue
		}
		switch c.Args {
		case "build -o /dev/null ./...":
			build = true
			assert.Equal(t, "-mod=readonly", c.Goflags)
		case "mod verify":
			assert.True(t, build, "go mod verify before the build of C")
			verify = true
		}
	}
	assert.True(t, lc, "no go command in the local-clone environment")
	assert.True(t, build, "C is not built with -mod=readonly")
	assert.True(t, verify, "go mod verify did not run on C")
}

// R20, R21: Phase 1 refuses when C does not verify or changes more than cmd/*/go.mod and go.sum.
func TestPhase1Refusals(t *testing.T) {
	t.Parallel()
	tool := `[[ $PWD == */wt/cmd/tool && -n ${GONOPROXY-} ]]`
	cases := []struct {
		name, snippet, want string
	}{
		{name: "go mod verify fails", snippet: `if ` + tool + ` && [[ $* == "mod verify" ]]; then echo "go: verify failed" >&2; exit 1; fi`,
			want: "release.sh: phase 1: C: go build -mod=readonly or go mod verify failed in cmd/tool"},
		{name: "C changes a file next to go.mod", snippet: `if ` + tool + ` && [[ $* == "mod tidy" ]]; then "$REALGO" "$@" || exit; touch stray.txt; exit 0; fi`,
			want: "release.sh: phase 1: C: cmd/tool/stray.txt changed; only cmd/*/go.mod and go.sum may change"},
		{name: "C changes a library", snippet: `if ` + tool + ` && [[ $* == "mod tidy" ]]; then "$REALGO" "$@" || exit; echo >>../../lib/lib.go; exit 0; fi`,
			want: "release.sh: phase 1: C: lib/lib.go changed; only cmd/*/go.mod and go.sum may change"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			writeNotes(r, rc1)
			before := r.OriginRefs()
			path, _ := goShim(t, r, c.snippet)
			res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1", path})
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stderr, c.want)
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
		})
	}
}

// R13, R14, R23, R25, R26: Phase 2 pushes rel/vX and opens the release PR with its metadata;
// the body lists the SHAs; L is omitted when it changes nothing; a leftover rel/vX is deleted
// after a prompt and replaced.
func TestPhase2(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		version   string
		setup     func(t *testing.T, r *scripttest.Repo)
		milestone string
		noL       bool
		leftover  bool
	}{
		{name: "RC over a leftover rel branch without a PR", version: rc1, milestone: "v0.29.0", leftover: true, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("push", "-q", "origin", "HEAD:refs/heads/rel/"+rc1)
		}},
		{name: "patch", version: "v0.29.1", milestone: "v0.29.1", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll("v0.29.0", "HEAD")
			r.CommitPR("[release-0.29] fix(lib): fix Y (#20)", 21)
			r.Push(branch)
		}},
		{name: "no L when the library requires are at vX", version: rc1, milestone: "v0.29.0", noL: true, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			edit(t, r, "lib/go.mod", "require "+scripttest.RootPath+" "+scripttest.BaseVersion, "require "+scripttest.RootPath+" "+rc1)
			commitPush(r, "[release-0.29] build: require the RC (#22)")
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
			r.GH.On("https://github.com/LFDT-Panurus/panurus/pull/7\n", "pr", "create")
			base := r.Git("rev-parse", "origin/"+branch)

			res := r.Run(script, []string{"VERSION=" + c.version, "YES=1"})
			require.Equal(t, 0, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, "push rel/"+c.version+" to origin and open the PR 'chore(release): "+c.version+"' into "+branch+" [y/N]")
			assert.Contains(t, res.Stdout, "release PR: https://github.com/LFDT-Panurus/panurus/pull/7")
			assert.Equal(t, c.leftover, strings.Contains(res.Stdout, "delete the branch rel/"+c.version+" on origin, which has no open PR [y/N]"))

			writes := r.GH.WriteCalls()
			require.Len(t, writes, 1, "gh writes: %v", writes)
			create := strings.Join(writes[0], "\x00")
			for _, want := range []string{"pr\x00create", "--base\x00" + branch, "--head\x00rel/" + c.version,
				"--title\x00chore(release): " + c.version, "--assignee\x00@me", "--label\x00release",
				"--milestone\x00" + c.milestone, "--project\x00Panurus"} {
				assert.Contains(t, create, want)
			}
			body := writes[0][indexOf(writes[0], "--body")+1]

			r.Git("fetch", "-q", "origin")
			head := r.Git("rev-parse", "origin/rel/"+c.version)
			subjects := []string{"docs(release): " + c.version + " notes", "chore(release): " + c.version + ": bump library requires",
				"chore(release): " + c.version, "chore(release): " + c.version + ": restore replaces"}
			labels := []string{"D", "L", "C", "R"}
			if c.noL {
				subjects = append(subjects[:1], subjects[2:]...)
				labels = []string{"D", "C", "R"}
			}
			shas := strings.Fields(r.Git("rev-list", "--reverse", base+".."+head))
			require.Len(t, shas, len(subjects), "commits of rel/%s", c.version)
			want := "Release " + c.version + ", built by ci/scripts/release.sh.\n\n"
			var wantSb530 strings.Builder
			for i, sha := range shas {
				assert.Equal(t, subjects[i], r.Git("log", "-1", "--format=%s", sha))
				wantSb530.WriteString(labels[i] + ": " + sha + "\n")
			}
			want += wantSb530.String()
			assert.Equal(t, want, body)
			assertNothingLeft(t, r)
		})
	}
}

// R14: a leftover rel/vX with an open PR refuses; one without a PR is deleted only after a yes.
func TestLeftoverRelBranch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		open bool
		want string
	}{
		{name: "open PR refuses", open: true, want: "release.sh: phase 2: rel/" + rc1 + " on origin has an open PR"},
		{name: "declined delete", want: "release.sh: phase 2: declined: delete the branch rel/" + rc1 + " on origin, which has no open PR"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			r.Git("push", "-q", "origin", "HEAD:refs/heads/rel/"+rc1)
			if c.open {
				r.GH.On(`[{"number":7}]`, "pr", "list", "--head", "rel/"+rc1, "--state", "open")
			}
			writeNotes(r, rc1)
			before := r.OriginRefs()
			res := r.Run(script, []string{"VERSION=" + rc1})
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stderr, c.want)
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
		})
	}
}

// rejectPushes makes origin log each pushed ref with its object type and commit to the returned
// file, then reject the push.
func rejectPushes(t *testing.T, r *scripttest.Repo) string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "pushed")
	writeExec(t, filepath.Join(r.Origin, "hooks"), "pre-receive", "#!/usr/bin/env bash\necho push >>"+shellQuote(log)+"\n"+
		"while read -r old new ref; do echo \"$ref $(git cat-file -t \"$new\") $(git rev-parse \"$new^{commit}\")\" >>"+
		shellQuote(log)+"; done\nexit 1\n")

	return log
}

// R17: only y or yes continues; every other answer, or end of input, stops with exit 1.
// The prompt is the tag prompt; origin rejects the push of an accepted prompt.
func TestPromptAnswers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		answer string
		yes    bool
	}{
		{answer: "y\n", yes: true},
		{answer: "yes\n", yes: true},
		// End of input right after y: read fails, so this counts as end of input.
		{answer: "y"},
		{answer: "n\n"},
		{answer: "Y\n"},
		{answer: "YES\n"},
		{answer: "no\n"},
		{answer: "yess\n"},
		// read trims the blanks around the answer.
		{answer: " y \n", yes: true},
		{answer: "\n"},
		{answer: ""},
	}
	// One repository: a declined or rejected run leaves the state as it was.
	r := fixture(t)
	mergedRelease(t, r)
	log := rejectPushes(t, r)
	before := r.OriginRefs()
	for _, c := range cases {
		require.NoError(t, os.RemoveAll(log))
		res := runAnswer(t, r, []string{"VERSION=" + rc1}, c.answer)
		assert.Equal(t, 1, res.Code, "answer %q: stdout:\n%s\nstderr:\n%s", c.answer, res.Stdout, res.Stderr)
		if c.yes {
			assert.Contains(t, res.Stderr, "release.sh: phase 3: the tag push failed", "answer %q", c.answer)
			assert.FileExists(t, log, "no push after answer %q", c.answer)
		} else {
			assert.Contains(t, res.Stderr, "release.sh: phase 3: declined: push the tag set to origin", "answer %q", c.answer)
			assert.NoFileExists(t, log, "push after answer %q", c.answer)
		}
		assert.Empty(t, localTags(r, rc1), "answer %q", c.answer)
		r.AssertNoWrites(before)
	}
}

// R29, R30: Phase 3 refuses when the merged R tree differs, or when a tag of the tag set exists locally.
func TestPhase3Refusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, r *scripttest.Repo)
		want  []string
		tag   string
	}{
		{name: "merged R tree differs", setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			mergedRelease(t, r)
			r.WriteFiles(map[string]string{"RELEASE.txt": "other R\n"})
			commitPush(r, "chore(release): "+rc1+": restore replaces")
		}, want: []string{"release.sh: phase 3: the merged R", "has another tree than the reviewed R", "revert the release (release-guide.md, section 7)"}},
		{name: "local tag", tag: "lib/" + rc1, setup: func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			mergedRelease(t, r)
			r.Tag("lib/"+rc1, "HEAD")
		}, want: []string{"release.sh: phase 3: tag lib/" + rc1 + " exists locally; delete it with git tag -d lib/" + rc1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			c.setup(t, r)
			before := r.OriginRefs()
			res := r.Run(script, []string{"VERSION=" + rc1, "DRY=1"})
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			for _, w := range c.want {
				assert.Contains(t, res.Stderr, w)
			}
			assertOwnLines(t, res.Stderr, "3")
			// release.sh deletes only the tags it created.
			assert.Equal(t, c.tag, localTags(r, rc1))
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
		})
	}
}

// R15, R31, R32: before the tag push, Phase 3 prints the tag set, C, origin and "cannot be undone",
// then asks. It pushes the whole tag set as annotated tags on the merged C in one atomic push.
// A declined prompt or a failed push deletes the local tags.
func TestTagPush(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		reject bool
		want   string
	}{
		{name: "declined", want: "release.sh: phase 3: declined: push the tag set to origin"},
		{name: "push rejected", reject: true, want: "release.sh: phase 3: the tag push failed; the local tags are deleted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			mergedC := mergedRelease(t, r)
			env := []string{"VERSION=" + rc1}
			log := ""
			if c.reject {
				log = rejectPushes(t, r)
				env = append(env, "YES=1")
			}
			before := r.OriginRefs()
			res := r.Run(script, env)
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stderr, c.want)

			tagSet := strings.Join(scripttest.TagSet(rc1), " ")
			out := res.Stdout
			order := []string{"release.sh: tag set: " + tagSet + "\n", "release.sh: commit C: " + mergedC + "\n",
				"release.sh: origin: " + r.Origin + "\n", "release.sh: the tag push cannot be undone\n", "release.sh: push the tag set to origin [y/N]\n"}
			last := -1
			for _, w := range order {
				i := strings.Index(out, w)
				assert.Greater(t, i, last, "%q not after the previous line in:\n%s", w, out)
				last = i
			}
			for _, tag := range scripttest.TagSet(rc1) {
				assert.Contains(t, out, "deleted local tag "+tag)
			}
			assert.Empty(t, localTags(r, rc1), "local tags left behind")
			assert.Equal(t, before, r.OriginRefs(), "origin refs changed")
			if c.reject {
				data, err := os.ReadFile(log)
				require.NoError(t, err)
				var want []string
				want = append(want, "push")
				for _, tag := range scripttest.TagSet(rc1) {
					want = append(want, "refs/tags/"+tag+" tag "+mergedC)
				}
				assert.ElementsMatch(t, want, strings.Split(strings.TrimSpace(string(data)), "\n"), "one atomic push of the annotated tag set on C")
			}
			assertNothingLeft(t, r)
		})
	}
}

// R34, R35, R36: in the state "tag set on origin, no Release", a SECURITY ERROR from the proxy
// burns vX; a proxy that does not serve a module times out with a rerun hint, and the rerun resumes;
// a failing go install fails the smoke test.
func TestProxyPoll(t *testing.T) {
	t.Parallel()
	lib := scripttest.RootPath + "/" + scripttest.LibDir
	poll := `[[ -z ${GONOPROXY-} && $* == "mod download -json ` + lib + `@` + rc1 + `" ]]`
	cases := []struct {
		name    string
		snippet string
		want    string
	}{
		{name: "SECURITY ERROR", snippet: `if ` + poll + `; then echo "verifying ` + lib + `@` + rc1 + `: checksum mismatch" >&2; ` +
			`echo "SECURITY ERROR" >&2; exit 1; fi`,
			want: "release.sh: phase 3: SECURITY ERROR for " + lib + "@" + rc1 + "; " + rc1 + " is burned (release-guide.md, section 7)"},
		{name: "timeout", snippet: `if ` + poll + `; then echo "not found" >&2; exit 1; fi`,
			want: "release.sh: phase 3: timed out waiting for the proxy: " + lib + "; rerun make release VERSION=" + rc1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			r.TagAll(rc1, "HEAD")
			before := r.OriginRefs()
			path, _ := goShim(t, r, c.snippet)
			clock := clockShim(t, r)
			path = strings.Replace(path, "PATH=", "PATH="+clock+string(os.PathListSeparator), 1)
			res := r.Run(script, []string{"VERSION=" + rc1, "YES=1", path})
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, "state: the tag set is on origin, no Release")
			assert.Contains(t, res.Stderr, c.want)
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
			if c.name != "timeout" {
				return
			}
			// The rerun resumes: the proxy now serves every module. HEAD keeps its replaces,
			// so the smoke test fails.
			res = r.Run(script, []string{"VERSION=" + rc1, "YES=1"})
			assert.Equal(t, 1, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			assert.Contains(t, res.Stdout, "the proxy serves every module at "+rc1+" with the hashes of C")
			assert.Contains(t, res.Stderr, "release.sh: phase 3: smoke test: go install "+scripttest.RootPath+"/"+scripttest.ToolDir+"@"+rc1+" failed:")
			r.AssertNoWrites(before)
			assertNothingLeft(t, r)
		})
	}
}

// Phase 4 dispatches bom.yml on the tag with release.yml, under one prompt: the atomic push of the
// tag set sends no push event. A failed bom.yml dispatch only warns. An active release.yml run,
// a complete release and DRY=1 dispatch nothing.
func TestPhase4Dispatch(t *testing.T) {
	t.Parallel()
	prompt := "dispatch release.yml on main and bom.yml on " + rc1 + " for " + rc1 + " [y/N]"
	timeout := "release.sh: phase 4: the dispatched release.yml run did not appear within 7 seconds"
	warning := "release.sh: phase 4: warning: gh workflow run bom.yml failed; run it by hand: gh workflow run bom.yml --ref " + rc1
	cases := []struct {
		name   string
		env    []string
		setup  func(r *scripttest.Repo)
		code   int
		want   []string
		writes [][]string
	}{
		{name: "dispatches release.yml and bom.yml", env: []string{"YES=1"}, code: 1, setup: func(r *scripttest.Repo) {
			r.GH.On("", "workflow", "run")
		}, want: []string{prompt, timeout},
			writes: [][]string{{"workflow", "run", "release.yml", "--ref", "main", "-f", "version=" + rc1}, {"workflow", "run", "bom.yml", "--ref", rc1}}},
		{name: "failed bom.yml dispatch warns", env: []string{"YES=1"}, code: 1, setup: func(r *scripttest.Repo) {
			r.GH.On("", "workflow", "run")
			r.GH.Fail(1, "HTTP 403\n", "workflow", "run", "bom.yml")
		}, want: []string{prompt, warning, timeout},
			writes: [][]string{{"workflow", "run", "release.yml", "--ref", "main", "-f", "version=" + rc1}, {"workflow", "run", "bom.yml", "--ref", rc1}}},
		{name: "active run: no dispatch", env: []string{"YES=1"}, setup: func(r *scripttest.Repo) {
			r.GH.On(`[{"databaseId":55,"status":"queued","displayTitle":"release `+rc1+`"}]`, "run", "list", "--workflow", "release.yml")
			r.GH.On("", "run", "watch", "55")
			r.GH.On(`{"url":"https://github.com/LFDT-Panurus/panurus/releases/tag/untagged-1"}`, "release", "view", rc1, "--json", "url")
		}, want: []string{"watching release.yml run 55", "draft Release: https://github.com/LFDT-Panurus/panurus/releases/tag/untagged-1"}},
		{name: "complete release: no dispatch", env: []string{"YES=1"}, setup: func(r *scripttest.Repo) {
			r.GH.On(`{"isDraft":false}`, "release", "view", rc1)
		}, want: []string{rc1 + " complete"}},
		{name: "DRY=1: no dispatch", env: []string{"DRY=1"},
			want: []string{"then Phase 4" + ", which dispatches release.yml and bom.yml"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			r.TagAll(rc1, "HEAD")
			r.GH.On("[]", "run", "list", "--workflow", "release.yml")
			if c.setup != nil {
				c.setup(r)
			}
			before := r.OriginRefs()
			// go install passes, so the smoke test passes despite the replaces of HEAD.
			path, _ := goShim(t, r, `if [[ $1 == install ]]; then exit 0; fi`)
			path = strings.Replace(path, "PATH=", "PATH="+clockShim(t, r)+string(os.PathListSeparator), 1)
			res := r.Run(script, append([]string{"VERSION=" + rc1, path, "DISPATCH_TIMEOUT=7"}, c.env...))
			assert.Equal(t, c.code, res.Code, "stdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
			for _, w := range c.want {
				assert.Contains(t, res.Stdout+res.Stderr, w)
			}
			assert.Equal(t, c.writes, r.GH.WriteCalls())
			assert.Equal(t, before, r.OriginRefs(), "origin refs changed")
			assertNothingLeft(t, r)
		})
	}
}

// R70, R71: the make targets pass their variables; through make a script failure exits 2
// and make prints "make: *** [<target>] Error 1".
func TestMakeTargets(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(root, "ci", "scripts", "release.sh"))
	errorLine := func(code int) *regexp.Regexp {
		// GNU make 4 prints "[Makefile:351: release]"; under a parent make it prints "make[1]:".
		return regexp.MustCompile(`(?m)^make(\[[0-9]+\])?: \*\*\* \[([^]]*: ?)?release\] Error ` + strconv.Itoa(code) + `$`)
	}
	mk, err := exec.LookPath("make")
	require.NoError(t, err)
	makeRun := func(env []string, args ...string) (int, string, string) {
		cmd := exec.Command(mk, append([]string{"-C", root}, args...)...)
		cmd.Env = env
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			code = exitErr.ExitCode()
		}

		return code, stdout.String(), stderr.String()
	}

	t.Run("variables", func(t *testing.T) {
		cases := []struct {
			args []string
			want string
		}{
			{args: []string{"release", "VERSION=v0.29.0", "DRY=1"}, want: `VERSION="v0.29.0" DRY="1" ./ci/scripts/release.sh`},
			{args: []string{"changelog", "VERSION=v0.29.0", "PREV=v0.28.0", "DRY=1"}, want: `VERSION="v0.29.0" PREV="v0.28.0" DRY="1" ./ci/scripts/changelog.sh`},
			{args: []string{"api-report", "BASE=v0.28.0", "HEAD=main", "MODULES=.", "TAGS=pkcs11", "FORMAT=json"},
				want: `BASE="v0.28.0" HEAD="main" MODULES="." TAGS="pkcs11" FORMAT="json"`},
			{args: []string{"release-preflight"}, want: `./ci/scripts/release-preflight.sh`},
		}
		for _, c := range cases {
			code, out, errOut := makeRun(os.Environ(), append([]string{"-n"}, c.args...)...)
			require.Equal(t, 0, code, errOut)
			assert.Contains(t, out, c.want)
		}
	})

	// A directory with only bash: release.sh finds no git and refuses with exit 1.
	bashOnly := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.MkdirAll(bashOnly, 0o750))
	bash, err := exec.LookPath("bash")
	require.NoError(t, err)
	require.NoError(t, os.Symlink(bash, filepath.Join(bashOnly, "bash")))
	cases := []struct {
		name       string
		env        []string
		scriptCode string
		exit       int
	}{
		{name: "failed check", env: []string{"PATH=" + bashOnly, "HOME=" + t.TempDir()}, scriptCode: "required tool git is not on PATH", exit: 1},
		{name: "usage error", env: append(os.Environ(), "MAKEFLAGS="), scriptCode: "usage error: VERSION must match", exit: 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			version := "VERSION=v0.29.0-rc.1"
			if c.name == "usage error" {
				version = "VERSION=0.29"
			}
			code, out, errOut := makeRun(c.env, "release", version, "DRY=1")
			assert.Equal(t, 2, code, "stdout:\n%s\nstderr:\n%s", out, errOut)
			assert.Contains(t, errOut, c.scriptCode)
			assert.Regexp(t, errorLine(c.exit), errOut, "make prints the script exit code")
		})
	}
}

// toolsWithout returns an envf whose PATH holds git, go, jq and gh but not tool (R39).
func toolsWithout(tool string) func(t *testing.T, r *scripttest.Repo) []string {
	return func(t *testing.T, r *scripttest.Repo) []string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "tools")
		require.NoError(t, os.MkdirAll(dir, 0o750))
		for _, name := range []string{"git", "go", "jq", "gh"} {
			if name == tool {
				continue
			}
			p := filepath.Join(filepath.Dir(helperPath(r)), "gh")
			if name != "gh" {
				var err error
				p, err = exec.LookPath(name)
				require.NoError(t, err)
			}
			require.NoError(t, os.Symlink(p, filepath.Join(dir, name)))
		}

		return []string{"PATH=" + dir}
	}
}

// goEnvFile returns an envf that sets GOENV to a file holding entry, as go env -w does (R42).
func goEnvFile(entry string) func(t *testing.T, r *scripttest.Repo) []string {
	return func(t *testing.T, _ *scripttest.Repo) []string {
		t.Helper()
		f := filepath.Join(t.TempDir(), "goenv")
		require.NoError(t, os.WriteFile(f, []byte(entry+"\n"), 0o600))

		return []string{"GOENV=" + f}
	}
}

// R45: with two failing Phase 0 checks, the one that release-scripts.md section 1.4 lists first wins.
func TestPhase0Order(t *testing.T) {
	t.Parallel()
	setups := map[string]func(t *testing.T, r *scripttest.Repo){
		"gh login": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.Fail(1, "not logged in\n", "auth", "status", "--hostname", "github.com")
		},
		"origin": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("remote", "set-url", "origin", "git@github.com:LFDT-Panurus/panurus-fork.git")
		},
		"no branch": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("push", "-q", "origin", "--delete", branch)
		},
		"go line": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			var m struct{ Go string }
			require.NoError(t, json.Unmarshal([]byte(r.Cmd("", nil, "go", "mod", "edit", "-json")), &m))
			edit(t, r, "go.mod", "go "+m.Go+"\n", "go 1.27\n")
			commitPush(r, "chore: two-part go line")
		},
		"wrong branch": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.Git("checkout", "-q", "main")
		},
		"not clean": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{"stray.txt": "x\n"})
		},
		"HEAD ahead": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.CommitPR("fix: local only", 30)
		},
		"module": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{"extra/go.mod": "module " + scripttest.RootPath + "/extra\n\ngo 1.20\n"})
			commitPush(r, "chore: stray module")
		},
		"go change": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.TagAll(rc1, "HEAD")
			r.WriteFiles(map[string]string{"fix.go": "package panurus\n\n// Fix is a fix.\nfunc Fix() {}\n"})
			commitPush(r, "[release-0.29] fix: fix Z (#40)")
		},
		"open PR": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On(`[{"title":"chore(release): v0.29.0-rc.2"}]`, "pr", "list", "--base", branch, "--state", "open")
		},
		"gitattributes": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.WriteFiles(map[string]string{".gitattributes": "x export-ignore\n"})
			commitPush(r, "chore: attributes")
		},
		"milestone": func(t *testing.T, r *scripttest.Repo) {
			t.Helper()
			r.GH.On(`[]`, "api", milestones)
		},
	}
	const (
		ghLogin   = "gh is not logged in"
		origin    = "origin is git@github.com:LFDT-Panurus/panurus-fork.git"
		goprivate = "GOPRIVATE is set"
		noBranch  = "origin has no branch release-0.29"
		goLine    = "needs three parts"
		wrongBr   = "is released from release-0.29"
		notClean  = "the working tree is not clean"
		ahead     = "is not origin/release-0.29"
		module    = "extra/go.mod is outside GO_MODULES"
		version   = "is not the next version of line 0.29"
		goChange  = "release v0.29.0-rc.2 instead"
		openPR    = "open release PR for another version exists"
		attrs     = ".gitattributes uses export-ignore"
		milestone = "milestone v0.29.0 is missing or closed"
		tool      = "required tool jq is not on PATH"
	)
	cases := []struct {
		name    string
		version string
		first   []string
		envf    func(t *testing.T, r *scripttest.Repo) []string
		env     []string
		want    string
		notWant string
	}{
		{name: "tools before gh login", first: []string{"gh login"}, envf: toolsWithout("jq"), want: tool, notWant: ghLogin},
		{name: "gh login before origin", first: []string{"gh login", "origin"}, want: ghLogin, notWant: origin},
		{name: "origin before GO env", first: []string{"origin"}, env: []string{"GOPRIVATE=example.com"}, want: origin, notWant: goprivate},
		{name: "GO env before release branch", first: []string{"no branch"}, env: []string{"GOPRIVATE=example.com"}, want: goprivate, notWant: noBranch},
		{name: "go line before branch", first: []string{"go line", "wrong branch"}, want: goLine, notWant: wrongBr},
		{name: "branch before clean tree", first: []string{"wrong branch", "not clean"}, want: wrongBr, notWant: notClean},
		{name: "clean tree before HEAD", first: []string{"HEAD ahead", "not clean"}, want: notClean, notWant: ahead},
		{name: "HEAD before modules", first: []string{"module", "HEAD ahead"}, want: ahead, notWant: module},
		{name: "modules before version", version: "v0.29.0-rc.2", first: []string{"module"}, want: module, notWant: version},
		{name: "version before open PR", version: "v0.29.0-rc.3", first: []string{"open PR"}, want: version, notWant: openPR},
		{name: "Go change before open PR", version: "v0.29.0", first: []string{"go change", "open PR"}, want: goChange, notWant: openPR},
		{name: "open PR before gitattributes", first: []string{"open PR", "gitattributes"}, want: openPR, notWant: attrs},
		{name: "gitattributes before milestone", first: []string{"gitattributes", "milestone"}, want: attrs, notWant: milestone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := fixture(t)
			for _, name := range c.first {
				setups[name](t, r)
			}
			runRefusal(t, r, refusal{version: c.version, env: c.env, envf: c.envf, want: c.want, notWant: c.notWant})
		})
	}
}
