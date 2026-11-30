/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package apireport

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

type workflow struct {
	On   map[string]trigger `yaml:"on"`
	Env  map[string]string  `yaml:"env"`
	Jobs map[string]struct {
		Env   map[string]string `yaml:"env"`
		Steps []step            `yaml:"steps"`
	} `yaml:"jobs"`
}

type trigger struct {
	Branches []string `yaml:"branches"`
	Types    []string `yaml:"types"`
}

type step struct {
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

// repoRoot returns the real repository root.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
}

func loadWorkflow(t *testing.T, name string) workflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", name))
	require.NoError(t, err)
	var w workflow
	require.NoError(t, yaml.Unmarshal(data, &w))

	return w
}

func (w workflow) step(t *testing.T, job, name string) step {
	t.Helper()
	for _, s := range w.Jobs[job].Steps {
		if s.Name == name {
			return s
		}
	}
	require.FailNow(t, "no step", "%s/%s", job, name)

	return step{}
}

// runStep runs a workflow step script as GitHub does: bash -eo pipefail.
func runStep(t *testing.T, dir, script string, env []string) (int, string, error) {
	t.Helper()
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
	cmd.Dir = dir
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		return -1, out.String(), errors.Wrap(err, "run step")
	}

	return cmd.ProcessState.ExitCode(), out.String(), nil
}

// TestApidiffTriggers checks that apidiff.yml runs on PRs into main and release-*, label changes included (A14).
func TestApidiffTriggers(t *testing.T) {
	t.Parallel()
	w := loadWorkflow(t, "apidiff.yml")
	require.Contains(t, w.On, "pull_request")
	assert.ElementsMatch(t, []string{"main", "release-*"}, w.On["pull_request"].Branches)
	assert.Subset(t, w.On["pull_request"].Types, []string{"opened", "reopened", "synchronize", "labeled", "unlabeled"})
}

// scopeOutputs runs the "Compute the base and the changed modules" step and returns its outputs.
func scopeOutputs(t *testing.T, r *scripttest.Repo, s step, baseRef, baseSHA string) map[string]string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "output")
	code, log, err := runStep(t, r.Dir, s.Run, append(append([]string{}, r.Env...),
		"BASE_REF="+baseRef, "BASE_SHA="+baseSHA, "GITHUB_OUTPUT="+out, "GITHUB_WORKSPACE="+repoRoot(t)))
	require.NoError(t, err)
	require.Equal(t, 0, code, log)
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	got := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		got[k] = v
	}

	return got
}

// TestApidiffScope checks the base and the changed modules of apidiff.yml (A15, A18).
func TestApidiffScope(t *testing.T) {
	t.Parallel()
	s := loadWorkflow(t, "apidiff.yml").step(t, "apidiff", "Compute the base and the changed modules")

	t.Run("into main: merge-base and deepest module", func(t *testing.T) {
		t.Parallel()
		r := scripttest.New(t)
		fork := r.Git("rev-parse", "HEAD")
		r.Git("checkout", "-q", "-b", "feature")
		r.WriteFiles(map[string]string{
			"README.md":                   "readme\n",
			"libx/a.txt":                  "not lib\n",
			scripttest.ToolDir + "/x.txt": "tool\n",
		})
		r.Commit("feat: feature")
		// main moves on after the fork: its changes take no part.
		r.Git("checkout", "-q", "main")
		r.WriteFiles(map[string]string{scripttest.LibDir + "/y.txt": "lib\n"})
		r.Commit("feat: main")
		mainSHA := r.Git("rev-parse", "HEAD")
		r.Git("checkout", "-q", "feature")

		got := scopeOutputs(t, r, s, "main", mainSHA)
		assert.Equal(t, fork, got["base"])
		assert.Equal(t, ". "+scripttest.ToolDir, got["modules"])
	})

	t.Run("into release-*: latest line tag with RCs", func(t *testing.T) {
		t.Parallel()
		r := scripttest.New(t)
		r.ReleaseBranch("0.1")
		r.Tag("v0.1.0", "HEAD")
		r.Commit("fix: one")
		r.Tag("v0.1.1-rc.1", "HEAD")
		baseSHA := r.Git("rev-parse", "HEAD")
		r.Git("checkout", "-q", "-b", "fix")
		r.WriteFiles(map[string]string{scripttest.LibDir + "/z.txt": "lib\n"})
		r.Commit("fix: two")

		got := scopeOutputs(t, r, s, "release-0.1", baseSHA)
		assert.Equal(t, "v0.1.1-rc.1", got["base"])
		assert.Equal(t, scripttest.LibDir, got["modules"])
	})

	t.Run("into release-*: cut commit before the first tag", func(t *testing.T) {
		t.Parallel()
		r := scripttest.New(t)
		cut := r.Git("rev-parse", "HEAD")
		r.ReleaseBranch("0.2")
		r.Commit("fix: on the line")
		baseSHA := r.Git("rev-parse", "HEAD")
		r.Git("checkout", "-q", "main")
		r.Commit("feat: main moves on")
		r.Push("main")
		r.Git("checkout", "-q", "release-0.2")

		got := scopeOutputs(t, r, s, "release-0.2", baseSHA)
		assert.Equal(t, cut, got["base"])
		assert.Empty(t, got["modules"])
	})
}

// TestApidiffSummary checks that the job writes the unfiltered changes to the job summary (A16).
func TestApidiffSummary(t *testing.T) {
	t.Parallel()
	s := loadWorkflow(t, "apidiff.yml").step(t, "apidiff", "Write the job summary")
	for name, tc := range map[string]struct {
		report string
		want   string
	}{
		"changes": {
			`[{"module":"m","package":"m/p","kind":"incompatible","message":"X: removed","filtered":false},` +
				`{"module":"m","package":"m/mock","kind":"incompatible","message":"Y: removed","filtered":true}]`,
			"- incompatible `m/p`: X: removed\n",
		},
		"only filtered": {`[{"module":"m","package":"m/mock","kind":"compatible","message":"Y: added","filtered":true}]`, "No API changes.\n"},
		"apidiff failed": {
			`[{"module":"m","package":"m","kind":"apidiff-failed","message":"apidiff failed on the base of the default pass:\nerr 1\nerr 2","filtered":false}]`,
			"- apidiff-failed `m`: apidiff failed on the base of the default pass:\n\n  ```text\n  err 1\n  err 2\n  ```\n",
		},
		"empty": {`[]`, "No API changes.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tmp := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(tmp, "apidiff"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(tmp, "apidiff", "report.json"), []byte(tc.report), 0o600))
			summary := filepath.Join(tmp, "summary.md")
			code, log, err := runStep(t, tmp, s.Run, append(os.Environ(), "RUNNER_TEMP="+tmp, "GITHUB_STEP_SUMMARY="+summary))
			require.NoError(t, err)
			require.Equal(t, 0, code, log)
			data, err := os.ReadFile(summary)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(data))
		})
	}
}

// TestApidiffGate checks the gate: none into main; into release-*, fail on an unfiltered
// incompatible change outside integration unless the PR has breaking-change (A17, A18), and on
// an apidiff-failed record outside integration with or without the label.
func TestApidiffGate(t *testing.T) {
	t.Parallel()
	w := loadWorkflow(t, "apidiff.yml")
	gate := w.step(t, "apidiff", "Gate")
	// Into main the gate step does not run; no other step reads the report kinds.
	assert.Equal(t, "github.base_ref != 'main'", gate.If)
	for _, s := range w.Jobs["apidiff"].Steps {
		if s.Name != "Gate" {
			assert.Empty(t, s.If, s.Name)
		}
	}

	// The steps source the lib of the checkout for ROOT and the report-only modules.
	workspace := "GITHUB_WORKSPACE=" + repoRoot(t)
	rec := func(module, kind string, filtered bool) string {
		f := "false"
		if filtered {
			f = "true"
		}

		return `{"module":"` + module + `","package":"` + module + `","kind":"` + kind + `","message":"X: removed","filtered":` + f + `}`
	}
	removed := `{"module":"` + lib + `","package":"` + lib + `","kind":"incompatible","message":"module removed","filtered":false}`
	for name, tc := range map[string]struct {
		report string
		labels string
		code   int
	}{
		"incompatible":                        {"[" + rec(lib, "incompatible", false) + "]", `[]`, 1},
		"incompatible with another label":     {"[" + rec(lib, "incompatible", false) + "]", `["bug"]`, 1},
		"incompatible with breaking-change":   {"[" + rec(lib, "incompatible", false) + "]", `["bug","breaking-change"]`, 0},
		"filtered incompatible":               {"[" + rec(lib, "incompatible", true) + "]", `[]`, 0},
		"integration incompatible":            {"[" + rec(root+"/integration", "incompatible", false) + "]", `[]`, 0},
		"integration v2 incompatible":         {"[" + rec(root+"/integration/v2", "incompatible", false) + "]", `[]`, 0},
		"integrationx incompatible":           {"[" + rec(root+"/integrationx", "incompatible", false) + "]", `[]`, 1},
		"compatible":                          {"[" + rec(lib, "compatible", false) + "]", `[]`, 0},
		"new module":                          {"[" + rec(lib, "new-module", false) + "]", `[]`, 0},
		"empty":                               {`[]`, `[]`, 0},
		"module removed":                      {"[" + removed + "]", `[]`, 1},
		"module removed with breaking-change": {"[" + removed + "]", `["breaking-change"]`, 0},
		"apidiff failed":                      {"[" + rec(lib, "apidiff-failed", false) + "]", `[]`, 1},
		"apidiff failed with breaking-change": {"[" + rec(lib, "apidiff-failed", false) + "]", `["breaking-change"]`, 1},
		"integration apidiff failed":          {"[" + rec(root+"/integration", "apidiff-failed", false) + "]", `[]`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tmp := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(tmp, "apidiff"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(tmp, "apidiff", "report.json"), []byte(tc.report), 0o600))
			code, log, err := runStep(t, tmp, gate.Run, append(os.Environ(), "RUNNER_TEMP="+tmp, workspace, "LABELS="+tc.labels))
			require.NoError(t, err)
			assert.Equal(t, tc.code, code, log)
		})
	}
}

// libBash runs script with bash after sourcing ci/scripts/lib/release-common.sh, and returns its output.
func libBash(t *testing.T, script string) string {
	t.Helper()
	lib := filepath.Join(repoRoot(t), "ci", "scripts", "lib", "release-common.sh")
	out, err := exec.Command("bash", "-c", "set -euo pipefail\nsource "+strconvQuote(lib)+"\n"+script).CombinedOutput()
	require.NoError(t, err, "%s", out)

	return string(out)
}

func strconvQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var versionCheckRE = regexp.MustCompile(`"\$VERSION" =~ (\^v\S+\$) \]\]`)

// TestReleaseWorkflowVersionRegex checks that each VERSION check of release.yml accepts and
// rejects the same versions as RELEASE_VERSION_RE of the lib (E6): release.yml cannot source it.
func TestReleaseWorkflowVersionRegex(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "release.yml"))
	require.NoError(t, err)
	copies := versionCheckRE.FindAllStringSubmatch(string(data), -1)
	require.NotEmpty(t, copies, "no VERSION check in release.yml")
	corpus := []string{
		"v0.29.0", "v0.29.0-rc.1", "v1.2.3", "v10.20.30", "v0.29.1-rc.1", "v0.29.0-rc.12",
		"", "0.29.0", "v0.029.0", "v01.0.0", "v0.29", "v0.29.0-rc.0", "v0.29.0-rc.01", "v0.29.0-beta.1",
		"v0.29.0-rc.1x", "v0.29.0-rc.", "v0.29.0 ", "xv0.29.0",
	}
	for _, c := range copies {
		var script strings.Builder
		for _, v := range corpus {
			script.WriteString("v=" + strconvQuote(v) + "\na=0 b=0\n[[ ! $v =~ $RELEASE_VERSION_RE ]] || a=1\n" +
				"[[ ! $v =~ " + c[1] + " ]] || b=1\necho \"$a$b\"\n")
		}
		got := strings.Fields(libBash(t, script.String()))
		require.Len(t, got, len(corpus))
		for i, v := range corpus {
			assert.Contains(t, []string{"00", "11"}, got[i], "release.yml %s and the lib disagree on %q", c[1], v)
		}
	}
}

// TestRepoIdentityInLib checks that the repository identity is only in the lib (E5): no
// release script or apidiff.yml spells it, and the harness root path is the lib's.
func TestRepoIdentityInLib(t *testing.T) {
	t.Parallel()
	assert.Equal(t, scripttest.RootPath, strings.TrimSpace(libBash(t, `echo "$RELEASE_ROOT"`)))
	for _, f := range []string{
		"ci/scripts/release.sh", "ci/scripts/changelog.sh", "ci/scripts/api-report.sh",
		"ci/scripts/release-preflight.sh", "ci/scripts/release-status.sh", ".github/workflows/apidiff.yml",
	} {
		data, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(f)))
		require.NoError(t, err)
		assert.NotContains(t, string(data), "LFDT-Panurus", f)
	}
}

// TestLibGoModules checks the GO_MODULES parser of the lib (E3).
func TestLibGoModules(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ makefile, want string }{
		"one line":         {"GO_MODULES := . lib cmd/tool\nTIDY_GO_MODULES := $(GO_MODULES) tools\n", "ok . lib cmd/tool"},
		"respaced":         {"GO_MODULES:=\t.   lib \n", "ok . lib"},
		"wrapped":          {"GO_MODULES := . \\\n\tlib \\\n\tcmd/tool # the tools\nX := 1\n", "ok . lib cmd/tool"},
		"appended":         {"GO_MODULES := .\nGO_MODULES += lib cmd/tool\n", "ok . lib cmd/tool"},
		"recipe line":      {"GO_MODULES := .\nx:\n\tGO_MODULES := lib\n", "ok ."},
		"none":             {"MODS := . lib\n", "err none"},
		"empty":            {"GO_MODULES :=\n", "err none"},
		"two := lines":     {"GO_MODULES := .\nGO_MODULES := lib\n", "err many"},
		"parent directory": {"GO_MODULES := . ../x\n", "err invalid ../x"},
		"dot segment":      {"GO_MODULES := . lib/./x\n", "err invalid lib/./x"},
		"glob":             {"GO_MODULES := . *\n", "err invalid *"},
		"duplicate":        {"GO_MODULES := . lib\nGO_MODULES += cmd/tool lib\n", "err duplicate lib"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := libBash(t, "if release_parse_go_modules "+strconvQuote(tc.makefile)+
				`; then echo "ok ${RELEASE_MODULES[*]}"; else echo "err $RELEASE_ERR"; fi`)
			assert.Equal(t, tc.want+"\n", got)
		})
	}
}

// TestLibModpath checks that a module path ends in /vM from major 2 (E1).
func TestLibModpath(t *testing.T) {
	t.Parallel()
	got := libBash(t, `for m in 0 1 2 3; do for d in . lib cmd/tool; do release_modpath "$d" "$m"; echo; done; done`)
	var want strings.Builder
	for _, m := range []string{"", "", "/v2", "/v3"} {
		for _, d := range []string{"", "/lib", "/cmd/tool"} {
			want.WriteString(scripttest.RootPath + d + m + "\n")
		}
	}
	assert.Equal(t, want.String(), got)
}

// TestLibModuleKinds checks the tool, library and unreleased classification of the lib (E4, E13).
func TestLibModuleKinds(t *testing.T) {
	t.Parallel()
	got := libBash(t, `for d in . lib cmd/tool tools cmd/profiler integration; do
		k=""
		! release_is_tool "$d" || k="${k}tool "
		! release_is_library "$d" || k="${k}library "
		! release_is_unreleased "$d" || k="${k}unreleased "
		echo "$d: $k"
	done`)
	assert.Equal(t, ".: \nlib: library \ncmd/tool: tool \ntools: library unreleased \n"+
		"cmd/profiler: tool unreleased \nintegration: library \n", got)
}
