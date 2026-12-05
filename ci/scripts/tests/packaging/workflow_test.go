/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package packaging

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

type workflow struct {
	Env  map[string]string `yaml:"env"`
	Jobs map[string]struct {
		Env   map[string]string `yaml:"env"`
		Steps []step            `yaml:"steps"`
	} `yaml:"jobs"`
}

type step struct {
	Name string            `yaml:"name"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

func loadRelease(t *testing.T) workflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "release.yml"))
	require.NoError(t, err)
	var w workflow
	require.NoError(t, yaml.Unmarshal(data, &w))

	return w
}

// stepIndex returns the index of step name in job.
func (w workflow) stepIndex(t *testing.T, job, name string) int {
	t.Helper()
	for i, s := range w.Jobs[job].Steps {
		if s.Name == name {
			return i
		}
	}
	require.FailNow(t, "no step", "%s/%s", job, name)

	return -1
}

func (w workflow) step(t *testing.T, job, name string) step {
	t.Helper()

	return w.Jobs[job].Steps[w.stepIndex(t, job, name)]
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

var (
	semverRE = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// TestGoreleaserPin checks the goreleaser pin at the top of release.yml (E16).
func TestGoreleaserPin(t *testing.T) {
	t.Parallel()
	w := loadRelease(t)
	version := w.Env["GORELEASER_VERSION"]
	m := semverRE.FindStringSubmatch(version)
	require.NotNil(t, m, "GORELEASER_VERSION %q is not vX.Y.Z", version)
	assert.Regexp(t, sha256RE, w.Env["GORELEASER_SHA256"], "GORELEASER_SHA256 is not 64 lowercase hex characters")
	// goreleaser vN reads the config version N.
	assert.Equal(t, m[1], w.Env["GORELEASER_CONFIG_VERSION"], "GORELEASER_CONFIG_VERSION does not match the major of GORELEASER_VERSION")
	assert.Equal(t, w.Env["GORELEASER_CONFIG_VERSION"], strconv.Itoa(loadGoreleaser(t).Version), ".goreleaser.yaml version differs from GORELEASER_CONFIG_VERSION")
	// One place only: no job overrides the pin.
	for name, job := range w.Jobs {
		for _, k := range []string{"GORELEASER_VERSION", "GORELEASER_SHA256", "GORELEASER_CONFIG_VERSION"} {
			assert.NotContains(t, job.Env, k, "job %s overrides %s", name, k)
		}
	}
}

// TestCosignPin checks the cosign pin at the top of release.yml.
func TestCosignPin(t *testing.T) {
	t.Parallel()
	w := loadRelease(t)
	assert.Regexp(t, semverRE, w.Env["COSIGN_VERSION"])
	assert.Regexp(t, sha256RE, w.Env["COSIGN_SHA256"])
	for name, job := range w.Jobs {
		for _, k := range []string{"COSIGN_VERSION", "COSIGN_SHA256"} {
			assert.NotContains(t, job.Env, k, "job %s overrides %s", name, k)
		}
	}
}

// TestGoreleaserConfigVersionCheck runs the config version step of release.yml on fixtures (E9).
func TestGoreleaserConfigVersionCheck(t *testing.T) {
	t.Parallel()
	w := loadRelease(t)
	const name = "Check the goreleaser config version"
	i := w.stepIndex(t, "build", name)
	assert.Equal(t, w.stepIndex(t, "build", "Check that HEAD is the tag commit")+1, i, "the check must run right after the tag checkout")
	s := w.Jobs["build"].Steps[i]
	realConfig, err := os.ReadFile(filepath.Join(repoRoot(t), ".goreleaser.yaml"))
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		config *string
		code   int
		want   string
	}{
		{name: "real config", config: new(string(realConfig))},
		{name: "quoted with a comment", config: new("version: \"2\" # schema\nbuilds: []\n")},
		{name: "newer version", config: new("version: 3\n"), code: 1, want: "has version '3', but release.yml on main runs goreleaser"},
		{name: "no version", config: new("builds: []\n"), code: 1, want: "has version 'none'"},
		{name: "nested version only", config: new("x:\n  version: 2\n"), code: 1, want: "has version 'none'"},
		{name: "no config", code: 1, want: "tag v0.1.0 has no .goreleaser.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tc.config != nil {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".goreleaser.yaml"), []byte(*tc.config), 0o600))
			}
			code, log, err := runStep(t, dir, s.Run, []string{
				"PATH=" + os.Getenv("PATH"), "VERSION=v0.1.0",
				"GORELEASER_VERSION=" + w.Env["GORELEASER_VERSION"],
				"GORELEASER_CONFIG_VERSION=" + w.Env["GORELEASER_CONFIG_VERSION"],
			})
			require.NoError(t, err)
			assert.Equal(t, tc.code, code, log)
			if tc.want != "" {
				assert.Contains(t, log, tc.want)
			}
		})
	}
}

// TestReleaseFlags runs the flag steps of release.yml: an RC is a pre-release,
// an older line is not latest and the highest final is latest (S16).
func TestReleaseFlags(t *testing.T) {
	t.Parallel()
	w := loadRelease(t)
	flags := w.step(t, "publish", "Compute the Release flags")
	create := w.step(t, "publish", "Create the draft Release")

	for _, tc := range []struct {
		name      string
		tags      []string
		version   string
		final     string
		latest    string
		createArg []string
	}{
		{name: "highest final", tags: []string{"v0.1.0", "v0.2.0"}, version: "v0.2.0",
			final: "true", latest: "true", createArg: []string{"--latest"}},
		{name: "patch of an older line", tags: []string{"v0.1.0", "v0.2.0", "v0.1.1"}, version: "v0.1.1",
			final: "true", latest: "false", createArg: []string{"--latest=false"}},
		{name: "RC above the highest final", tags: []string{"v0.2.0", "v0.3.0-rc.1"}, version: "v0.3.0-rc.1",
			final: "false", latest: "false", createArg: []string{"--prerelease", "--latest=false"}},
		{name: "version order is numeric", tags: []string{"v0.9.0", "v0.10.0"}, version: "v0.10.0",
			final: "true", latest: "true", createArg: []string{"--latest"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := scripttest.New(t)
			for _, tag := range tc.tags {
				r.Tag(tag, "HEAD")
			}
			r.Push(tc.tags...)
			// Drop the local tags: the step must read them from origin.
			r.Git(append([]string{"tag", "-d"}, tc.tags...)...)
			r.WriteFiles(map[string]string{
				"docs/releases/" + tc.version + ".md": "notes\n",
				"dist/panurus_linux_amd64.tar.gz":     "archive\n",
				"dist/checksums.txt":                  "sums\n",
			})
			out := filepath.Join(t.TempDir(), "output")
			env := append(append([]string{}, r.Env...), "VERSION="+tc.version, "GITHUB_OUTPUT="+out)
			code, log, err := runStep(t, r.Dir, flags.Run, env)
			require.NoError(t, err)
			require.Equal(t, 0, code, log)
			data, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Equal(t, "final="+tc.final+"\nlatest="+tc.latest+"\n", string(data))

			code, log, err = runStep(t, r.Dir, create.Run, append(env,
				"FINAL="+tc.final, "LATEST="+tc.latest, "DRY_RUN=true", "GITHUB_REPOSITORY=LFDT-Panurus/panurus"))
			require.NoError(t, err)
			require.Equal(t, 0, code, log)
			args := strings.Fields(strings.TrimPrefix(strings.TrimSpace(log), "dry run: gh "))
			for _, a := range tc.createArg {
				assert.Contains(t, args, a)
			}
			if tc.final == "true" {
				assert.NotContains(t, args, "--prerelease")
			}
			if tc.latest == "true" {
				assert.NotContains(t, args, "--latest=false")
			}
		})
	}
}
