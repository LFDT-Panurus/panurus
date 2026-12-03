/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package scripttest runs the release scripts of ci/scripts against a synthetic
// repository, a bare origin, a file:// module proxy and a fake gh.
// See docs/development/release-scripts.md, section "Script tests".
package scripttest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

const (
	// RootPath is the module path of the synthetic root module.
	RootPath = "github.com/LFDT-Panurus/panurus"
	// LibDir is the directory of the synthetic library submodule.
	LibDir = "lib"
	// ToolDir is the directory of the synthetic cmd module.
	ToolDir = "cmd/tool"
	// FSCPath is the module path of the stub FSC module.
	FSCPath = "github.com/hyperledger-labs/fabric-smart-client"
	// FSCVersion is the version of the stub FSC module in the proxy, required by the root module.
	FSCVersion = "v0.9.0"
	// BaseVersion is the version that the synthetic modules require of each other, through local replaces.
	BaseVersion = "v0.1.0"
)

// Modules is the GO_MODULES list of the synthetic Makefile.
var Modules = []string{".", LibDir, ToolDir}

// helperBin is the helper binary that Setup builds once per test binary.
var helperBin string

// Main runs the tests of a package that uses New: it calls Setup, runs m and removes the helper.
// Call it from TestMain: os.Exit(scripttest.Main(m)).
func Main(m *testing.M) int {
	stop, err := Setup()
	if err != nil {
		println("scripttest: " + err.Error())

		return 1
	}
	defer stop()

	return m.Run()
}

// Setup builds the helper of the fake gh and the proxy once for the test binary. New requires it.
// The returned function removes the helper. Use Main unless TestMain has more to set up.
func Setup() (func(), error) {
	realRoot, err := findRepoRoot()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "scripttest-helper")
	if err != nil {
		return nil, errors.Wrap(err, "create the helper directory")
	}
	stop := func() { _ = os.RemoveAll(dir) }
	bin := filepath.Join(dir, "scripttest-helper")
	build := exec.Command("go", "build", "-o", bin, "./ci/scripts/internal/scripttest/helper")
	build.Dir = realRoot
	if out, err := build.CombinedOutput(); err != nil {
		stop()

		return nil, errors.Wrapf(err, "build the helper: %s", out)
	}
	helperBin = bin

	return stop, nil
}

// Repo is a synthetic repository with its origin, proxy and fake gh.
type Repo struct {
	t *testing.T
	// Dir is the working clone. Scripts run here.
	Dir string
	// Origin is the bare origin repository.
	Origin string
	// Proxy is the GOPROXY directory, rebuilt from origin's tags on every push.
	Proxy string
	// GH is the fake gh on PATH.
	GH *FakeGH
	// Env is the controlled environment of every command, as KEY=VALUE entries.
	Env []string
	// ScriptsDir is the real ci/scripts directory.
	ScriptsDir string
}

// Result is the outcome of a script run.
type Result struct {
	Code   int
	Stdout string
	Stderr string
}

// ProxyURL returns the file:// URL of the proxy.
func (r *Repo) ProxyURL() string { return "file://" + filepath.ToSlash(r.Proxy) }

// New creates the synthetic repository on branch main, pushed to origin.
// Directories live under t.TempDir.
func New(t *testing.T) *Repo {
	t.Helper()
	require.NotEmpty(t, helperBin, "call scripttest.Main or scripttest.Setup from TestMain")
	realRoot, err := findRepoRoot()
	require.NoError(t, err)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	// Module cache files are read-only; make everything writable so TempDir can remove it.
	t.Cleanup(func() { makeWritable(root) })

	// Origin ends in LFDT-Panurus/panurus.git, as the origin check of release.sh requires.
	r := &Repo{
		t:          t,
		Dir:        filepath.Join(root, "work"),
		Origin:     filepath.Join(root, "LFDT-Panurus", "panurus.git"),
		Proxy:      filepath.Join(root, "proxy"),
		ScriptsDir: filepath.Join(realRoot, "ci", "scripts"),
	}
	bin, home, tmp := filepath.Join(root, "bin"), filepath.Join(root, "home"), filepath.Join(root, "tmp")
	for _, d := range []string{r.Dir, r.Proxy, bin, home, tmp} {
		require.NoError(t, os.MkdirAll(d, 0o750))
	}
	// A copy per repository: the fake gh and the proxy hook name it, and tests find it on PATH.
	helper := filepath.Join(bin, "scripttest-helper")
	data, err := os.ReadFile(helperBin)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(helper, data, 0o700)) //nolint:gosec // the helper must be executable
	r.GH = newFakeGH(t, filepath.Join(root, "gh"), bin, helper)

	r.Env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
		"USER=scripttest",
		"TMPDIR=" + tmp,
		"LANG=C",
		"TERM=dumb",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GOENV=off",
		"GOTOOLCHAIN=local",
		"GOPATH=" + filepath.Join(root, "gopath"),
		"GOMODCACHE=" + filepath.Join(root, "gopath", "pkg", "mod"),
		"GOCACHE=" + goEnv(t, "GOCACHE"),
		"GOPROXY=" + r.ProxyURL(),
		"GOSUMDB=off",
		"RELEASE_PROXY=" + r.ProxyURL(),
		"RELEASE_SUMDB=off",
	}
	// release.sh signs tags: an SSH key without a passphrase, so no prompt.
	signKey := filepath.Join(home, "signing_key")
	r.cmd("", "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "scripttest", "-f", signKey)
	writeFile(t, filepath.Join(home, ".gitconfig"), "[user]\n\tname = Script Test\n\temail = scripttest@example.com\n"+
		"\tsigningkey = "+filepath.ToSlash(signKey)+".pub\n[gpg]\n\tformat = ssh\n"+
		"[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n[tag]\n\tgpgsign = false\n")

	// Stub FSC module, served by the proxy.
	fsc := filepath.Join(root, "fsc")
	writeFile(t, filepath.Join(fsc, "go.mod"), "module "+FSCPath+"\n\ngo 1.20\n")
	writeFile(t, filepath.Join(fsc, "fsc.go"), "// Package fsc is a stub.\npackage fsc\n\n// Version returns the stub version.\nfunc Version() string { return \""+FSCVersion+"\" }\n")
	r.cmd("", helper, "add", r.Proxy, FSCPath, FSCVersion, fsc)

	// Bare origin with the proxy hook.
	r.cmd("", "git", "init", "-q", "--bare", "-b", "main", r.Origin)
	writeFile(t, filepath.Join(r.Origin, "hooks", "post-receive"), "#!/usr/bin/env bash\nset -euo pipefail\ncat >/dev/null\nexec "+
		shellQuote(helper)+" rebuild "+shellQuote(r.Proxy)+" "+shellQuote(r.Origin)+"\n")
	require.NoError(t, os.Chmod(filepath.Join(r.Origin, "hooks", "post-receive"), 0o700)) //nolint:gosec // hooks must be executable

	goLine := strings.TrimPrefix(runtime.Version(), "go")
	replace := func(rel string) string { return "replace " + RootPath + " => " + rel + "\n" }
	pub, err := os.ReadFile(signKey + ".pub")
	require.NoError(t, err)
	pubFields := strings.Fields(string(pub))
	require.GreaterOrEqual(t, len(pubFields), 2)
	r.WriteFiles(map[string]string{
		// The test signing key, as in docs/development/allowed_signers.
		"docs/development/allowed_signers": "scripttest@example.com namespaces=\"git\" " + pubFields[0] + " " + pubFields[1] + "\n",
		"Makefile":                         "GO_MODULES := " + strings.Join(Modules, " ") + "\nTIDY_GO_MODULES := $(GO_MODULES)\n",
		// release.sh checks that the goreleaser config versions agree.
		".goreleaser.yaml":              "version: 2\n",
		".github/workflows/release.yml": "env:\n  GORELEASER_CONFIG_VERSION: '2'\n",
		"go.mod":                        "module " + RootPath + "\n\ngo " + goLine + "\n\nrequire " + FSCPath + " " + FSCVersion + "\n",
		"panurus.go": "// Package panurus is the synthetic root package.\npackage panurus\n\nimport \"" + FSCPath + "\"\n\n" +
			"// FSC returns the FSC version.\nfunc FSC() string { return fsc.Version() }\n",
		LibDir + "/go.mod": "module " + RootPath + "/" + LibDir + "\n\ngo " + goLine + "\n\nrequire " + RootPath + " " + BaseVersion + "\n\n" + replace("../"),
		LibDir + "/lib.go": "// Package lib is the synthetic library.\npackage lib\n\nimport \"" + RootPath + "\"\n\n" +
			"// FSC returns the FSC version.\nfunc FSC() string { return panurus.FSC() }\n",
		ToolDir + "/go.mod": "module " + RootPath + "/" + ToolDir + "\n\ngo " + goLine + "\n\nrequire (\n\t" + RootPath + " " + BaseVersion +
			"\n\t" + RootPath + "/" + LibDir + " " + BaseVersion + "\n)\n\n" + replace("../../") +
			"replace " + RootPath + "/" + LibDir + " => ../../" + LibDir + "\n",
		ToolDir + "/main.go": "// Command tool is the synthetic tool.\npackage main\n\nimport \"" + RootPath + "/" + LibDir + "\"\n\n" +
			"func main() { println(lib.FSC()) }\n",
	})
	r.cmd(r.Dir, "git", "init", "-q", "-b", "main")
	r.cmd(r.Dir, "git", "remote", "add", "origin", r.Origin)
	for _, m := range Modules {
		r.run(filepath.Join(r.Dir, m), []string{"GOWORK=off"}, "go", "mod", "tidy")
	}
	r.Commit("chore: initial synthetic repository")
	r.Push("main")

	return r
}

// Git runs git in Dir and returns its trimmed stdout. It fails the test on error.
func (r *Repo) Git(args ...string) string {
	r.t.Helper()

	return strings.TrimSpace(r.cmd(r.Dir, "git", args...))
}

// WriteFiles writes files, relative to Dir, creating directories.
func (r *Repo) WriteFiles(files map[string]string) {
	r.t.Helper()
	for name, content := range files {
		writeFile(r.t, filepath.Join(r.Dir, filepath.FromSlash(name)), content)
	}
}

// Commit stages every change and commits it with sign-off. It returns the commit SHA.
func (r *Repo) Commit(subject string) string {
	r.t.Helper()
	r.Git("add", "-A")
	r.Git("commit", "-q", "-s", "--allow-empty", "-m", subject)

	return r.Git("rev-parse", "HEAD")
}

// CommitPR commits a change to CHANGES.txt with the subject "<subject> (#<pr>)",
// like a squash-merged PR. subject is a conventional-commit subject such as "feat(token): add X".
func (r *Repo) CommitPR(subject string, pr int) string {
	r.t.Helper()
	f, err := os.OpenFile(filepath.Join(r.Dir, "CHANGES.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	require.NoError(r.t, err)
	_, err = f.WriteString(subject + "\n")
	require.NoError(r.t, err)
	require.NoError(r.t, f.Close())

	return r.Commit(subject + " (#" + strconv.Itoa(pr) + ")")
}

// Tag creates the annotated tag name on rev.
func (r *Repo) Tag(name, rev string) {
	r.t.Helper()
	r.Git("tag", "-a", name, "-m", name, rev)
}

// TagSet returns the tag set of version: one tag per entry of Modules.
func TagSet(version string) []string {
	tags := make([]string, 0, len(Modules))
	for _, m := range Modules {
		if m == "." {
			tags = append(tags, version)
		} else {
			tags = append(tags, m+"/"+version)
		}
	}

	return tags
}

// TagAll creates the tag set of version on rev and pushes it to origin, which rebuilds the proxy.
func (r *Repo) TagAll(version, rev string) {
	r.t.Helper()
	tags := TagSet(version)
	for _, tag := range tags {
		r.Tag(tag, rev)
	}
	r.Push(tags...)
}

// Push pushes refspecs to origin atomically.
func (r *Repo) Push(refspecs ...string) {
	r.t.Helper()
	r.Git(append([]string{"push", "-q", "--atomic", "origin"}, refspecs...)...)
}

var lineRE = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)

// ReleaseBranch creates release-<line> (line is "M.N") at HEAD, pushes it to origin and checks it out.
func (r *Repo) ReleaseBranch(line string) string {
	r.t.Helper()
	require.Regexp(r.t, lineRE, line, "release line must be M.N")
	branch := "release-" + line
	r.Git("checkout", "-q", "-b", branch)
	r.Git("push", "-q", "-u", "origin", branch)

	return branch
}

// OriginRefs returns every ref of origin (branches and tags) mapped to its object ID.
func (r *Repo) OriginRefs() map[string]string {
	r.t.Helper()
	out := r.cmd("", "git", "--git-dir", r.Origin, "for-each-ref", "--format=%(refname) %(objectname)")
	refs := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if name, sha, ok := strings.Cut(line, " "); ok {
			refs[name] = sha
		}
	}

	return refs
}

// AssertNoWrites checks that origin's refs equal before and that the fake gh logged no write call.
func (r *Repo) AssertNoWrites(before map[string]string) {
	r.t.Helper()
	require.Equal(r.t, before, r.OriginRefs(), "origin refs changed")
	require.Empty(r.t, r.GH.WriteCalls(), "fake gh logged write calls")
}

// Run executes ci/scripts/<script> with bash in Dir, with Env plus extra KEY=VALUE entries.
// Stdin is empty, so a prompt reads end of input.
func (r *Repo) Run(script string, extra []string, args ...string) Result {
	r.t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(r.ScriptsDir, script)}, args...)...)
	cmd.Dir = r.Dir
	cmd.Env = append(append([]string{}, r.Env...), extra...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if err != nil {
		var exitErr *exec.ExitError
		require.ErrorAs(r.t, err, &exitErr, "run %s", script)
		res.Code = exitErr.ExitCode()
	}

	return res
}

// Cmd runs name with args in dir (Dir when empty) with Env plus extra entries, and returns its stdout.
// It fails the test on error.
func (r *Repo) Cmd(dir string, extra []string, name string, args ...string) string {
	r.t.Helper()
	if dir == "" {
		dir = r.Dir
	}

	return r.run(dir, extra, name, args...)
}

func (r *Repo) cmd(dir, name string, args ...string) string {
	r.t.Helper()

	return r.run(dir, nil, name, args...)
}

func (r *Repo) run(dir string, extra []string, name string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if r.Env != nil {
		cmd.Env = append(append([]string{}, r.Env...), extra...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(r.t, cmd.Run(), "%s %s: %s", name, strings.Join(args, " "), stderr.String())

	return stdout.String()
}

// FakeGH is the fake gh on PATH. It logs every call and answers from rules.
type FakeGH struct {
	t     *testing.T
	dir   string
	rules []ghRule
}

type ghRule struct {
	Match  []string `json:"match"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

func newFakeGH(t *testing.T, dir, bin, helper string) *FakeGH {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	writeFile(t, filepath.Join(bin, "gh"), "#!/usr/bin/env bash\nexec "+shellQuote(helper)+" gh "+shellQuote(dir)+" \"$@\"\n")
	require.NoError(t, os.Chmod(filepath.Join(bin, "gh"), 0o700)) //nolint:gosec // the fake gh must be executable
	g := &FakeGH{t: t, dir: dir}
	g.save()

	return g
}

// On answers stdout, exit 0, to every call whose args contain the match words in order.
// The newest matching rule wins. A --jq or -q expression in the call is applied with jq -r.
// A call with no matching rule fails with exit 1.
func (g *FakeGH) On(stdout string, match ...string) {
	g.rules = append(g.rules, ghRule{Match: match, Stdout: stdout})
	g.save()
}

// Fail answers stderr and exit code to every call whose args contain the match words in order.
func (g *FakeGH) Fail(exit int, stderr string, match ...string) {
	g.rules = append(g.rules, ghRule{Match: match, Stderr: stderr, Exit: exit})
	g.save()
}

func (g *FakeGH) save() {
	g.t.Helper()
	data, err := json.Marshal(append([]ghRule{}, g.rules...))
	require.NoError(g.t, err)
	writeFile(g.t, filepath.Join(g.dir, "rules.json"), string(data))
}

// Calls returns the args of every logged call, oldest first.
func (g *FakeGH) Calls() [][]string {
	g.t.Helper()
	f, err := os.Open(filepath.Join(g.dir, "calls.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(g.t, err)
	defer func() { require.NoError(g.t, f.Close()) }()
	var calls [][]string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var args []string
		require.NoError(g.t, json.Unmarshal(sc.Bytes(), &args))
		calls = append(calls, args)
	}
	require.NoError(g.t, sc.Err())

	return calls
}

// WriteCalls returns the logged calls that IsWrite reports.
func (g *FakeGH) WriteCalls() [][]string {
	g.t.Helper()
	var writes [][]string
	for _, c := range g.Calls() {
		if IsWrite(c) {
			writes = append(writes, c)
		}
	}

	return writes
}

var ghReads = map[string]bool{
	"auth status": true, "pr list": true, "pr view": true, "pr checks": true, "pr diff": true, "pr status": true,
	"run list": true, "run view": true, "run watch": true, "release view": true, "release list": true,
	"repo view": true, "issue list": true, "issue view": true, "label list": true, "workflow list": true,
	"workflow view": true, "project list": true, "project field-list": true,
}

// IsWrite reports whether a gh call (args without "gh") may change remote state.
// Only known read commands and GET api calls count as reads.
func IsWrite(args []string) bool {
	var words []string
	for i := 0; i < len(args) && len(words) < 2; i++ {
		switch a := args[i]; {
		case a == "-R" || a == "--repo":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			words = append(words, a)
		}
	}
	if len(words) == 0 {
		return false // gh --version, gh --help
	}
	if words[0] != "api" {
		return !ghReads[strings.Join(words, " ")]
	}
	method, hasFields := "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case (a == "-X" || a == "--method") && i+1 < len(args):
			method = args[i+1]
			i++
		case strings.HasPrefix(a, "--method="):
			method = strings.TrimPrefix(a, "--method=")
		case strings.HasPrefix(a, "-X") && len(a) > 2:
			method = a[2:]
		case a == "-f" || a == "-F" || a == "--field" || a == "--raw-field" || a == "--input":
			hasFields = true
			if words[1] == "graphql" && i+1 < len(args) && strings.Contains(args[i+1], "mutation") {
				return true
			}
			i++
		}
	}
	if method == "" {
		if hasFields && words[1] != "graphql" {
			return true
		}

		return false
	}

	return !strings.EqualFold(method, "GET")
}

// findRepoRoot finds the real repository root: the nearest parent of the working directory
// whose go.mod declares RootPath.
func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", errors.Wrap(err, "get the working directory")
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(data), "module "+RootPath+"\n") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.Errorf("no %s go.mod above the working directory", RootPath)
		}
		dir = parent
	}
}

func goEnv(t *testing.T, key string) string {
	t.Helper()
	out, err := exec.Command("go", "env", key).Output()
	require.NoError(t, err, "go env %s", key)

	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func makeWritable(root string) {
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode()&0o200 == 0 {
			_ = os.Chmod(p, info.Mode()|0o200) //nolint:gosec // only our own temp directory
		}

		return nil
	})
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
