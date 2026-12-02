/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package release_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// The tests of this file check the claims of docs/development/release-scripts.md section 5
// on .github/workflows/release.yml. They run the shell of its steps with a fake gh.

type wfStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	With map[string]any    `yaml:"with"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

type wfJob struct {
	Uses        string            `yaml:"uses"`
	Needs       any               `yaml:"needs"`
	With        map[string]any    `yaml:"with"`
	Outputs     map[string]string `yaml:"outputs"`
	Permissions map[string]string `yaml:"permissions"`
	Environment string            `yaml:"environment"`
	Steps       []wfStep          `yaml:"steps"`
}

type workflow struct {
	On          map[string]map[string]map[string]map[string]any `yaml:"on"`
	Permissions map[string]string                               `yaml:"permissions"`
	Jobs        map[string]wfJob                                `yaml:"jobs"`
}

func loadWorkflow(t *testing.T) workflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", ".github", "workflows", "release.yml"))
	require.NoError(t, err)
	var wf workflow
	require.NoError(t, yaml.Unmarshal(data, &wf))

	return wf
}

func (j wfJob) step(t *testing.T, name string) wfStep {
	t.Helper()
	for _, s := range j.Steps {
		if s.Name == name {
			return s
		}
	}
	require.Failf(t, "no step", "%q", name)

	return wfStep{}
}

// runStep runs the shell of a step as GitHub does (bash -eo pipefail) in dir, with env and a
// fake gh that logs its args to the returned file and answers GH_STDOUT, GH_STDERR and GH_EXIT.
func runStep(t *testing.T, run, dir string, env ...string) (int, string, string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	log := filepath.Join(bin, "gh.log")
	writeExec(t, bin, "gh", "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >>"+shellQuote(log)+
		"\nprintf '%s' \"${GH_STDOUT-}\"\nprintf '%s' \"${GH_STDERR-}\" >&2\nexit \"${GH_EXIT:-0}\"\n")
	cmd := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", run)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + t.TempDir(),
		"GITHUB_OUTPUT=" + filepath.Join(bin, "output"), "GITHUB_REPOSITORY=LFDT-Panurus/panurus"}, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		code = exitErr.ExitCode()
	}
	calls, _ := os.ReadFile(log)
	output, _ := os.ReadFile(filepath.Join(bin, "output"))

	return code, stdout.String() + stderr.String() + string(output), string(calls)
}

// R72, R76: no push trigger; workflow_dispatch with version and dry_run; least permissions.
func TestWorkflowTriggerAndPermissions(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t)
	require.Len(t, wf.On, 1, "triggers: %v", wf.On)
	inputs := wf.On["workflow_dispatch"]["inputs"]
	require.Len(t, inputs, 2)
	assert.Equal(t, true, inputs["version"]["required"])
	assert.Equal(t, "string", inputs["version"]["type"])
	assert.Equal(t, "boolean", inputs["dry_run"]["type"])
	assert.Equal(t, false, inputs["dry_run"]["default"])
	assert.Empty(t, wf.Permissions)
	assert.Equal(t, map[string]string{"contents": "read"}, wf.Jobs["build"].Permissions)
	assert.Empty(t, wf.Jobs["build"].Environment)
	// Only publish gets id-token: keyless signing and the attestation.
	assert.Equal(t, map[string]string{"contents": "write", "id-token": "write", "attestations": "write"}, wf.Jobs["publish"].Permissions)
	assert.Equal(t, map[string]string{"contents": "read"}, wf.Jobs["sbom"].Permissions)
	assert.Equal(t, "./.github/workflows/sbom.yml", wf.Jobs["sbom"].Uses)
	assert.Equal(t, "release", wf.Jobs["publish"].Environment)
}

// The SBOMs come from the commit that build checked, without the shared Actions cache, and
// publish waits for them and downloads them.
func TestWorkflowSBOM(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t)
	assert.Equal(t, "build", wf.Jobs["sbom"].Needs)
	assert.ElementsMatch(t, []any{"build", "sbom"}, wf.Jobs["publish"].Needs)
	assert.Equal(t, "${{ needs.build.outputs.sha }}", wf.Jobs["sbom"].With["ref"])
	assert.Equal(t, false, wf.Jobs["sbom"].With["cache"])
	assert.Equal(t, "${{ steps.commit.outputs.sha }}", wf.Jobs["build"].Outputs["sha"])
	assert.Equal(t, "commit", wf.Jobs["build"].step(t, "Check that HEAD is the tag commit").ID)
	assert.Equal(t, "sbom", wf.Jobs["publish"].step(t, "Download the SBOMs").With["name"])

	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", ".github", "workflows", "sbom.yml"))
	require.NoError(t, err)
	var sbom struct {
		On struct {
			Call struct {
				Inputs map[string]map[string]any `yaml:"inputs"`
			} `yaml:"workflow_call"`
		} `yaml:"on"`
		Jobs map[string]wfJob `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(data, &sbom))
	assert.Equal(t, "boolean", sbom.On.Call.Inputs["cache"]["type"])
	assert.Equal(t, true, sbom.On.Call.Inputs["cache"]["default"])
	assert.Equal(t, "${{ inputs.cache }}", sbom.Jobs["sbom"].step(t, "Set up Go").With["cache"])
}

// R73: both jobs check the version against the VERSION expression and GITHUB_REF against refs/heads/main.
func TestWorkflowInputCheck(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t)
	cases := []struct {
		version, ref string
		ok           bool
	}{
		{version: "v0.29.0", ref: "refs/heads/main", ok: true},
		{version: "v0.29.0-rc.1", ref: "refs/heads/main", ok: true},
		{version: "v1.0.12", ref: "refs/heads/main", ok: true},
		{version: "v0.029.0", ref: "refs/heads/main"},
		{version: "v0.29.0-rc.0", ref: "refs/heads/main"},
		{version: "v0.29.0-rc.01", ref: "refs/heads/main"},
		{version: "0.29.0", ref: "refs/heads/main"},
		{version: "v0.29", ref: "refs/heads/main"},
		{version: "v0.29.0-beta.1", ref: "refs/heads/main"},
		{version: "", ref: "refs/heads/main"},
		{version: "v0.29.0", ref: "refs/heads/release-0.29"},
		{version: "v0.29.0", ref: "refs/tags/v0.29.0"},
	}
	for _, job := range []string{"build", "publish"} {
		run := wf.Jobs[job].step(t, "Check the input").Run
		for _, c := range cases {
			code, out, _ := runStep(t, run, t.TempDir(), "VERSION="+c.version, "GITHUB_REF="+c.ref)
			assert.Equal(t, c.ok, code == 0, "%s: %s on %s: %s", job, c.version, c.ref, out)
		}
	}
}

// R74: the jobs check out the tag, and build refuses when HEAD is not the commit of the tag.
func TestWorkflowTagCommit(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t)
	for _, job := range []string{"build", "publish"} {
		assert.Equal(t, "refs/tags/${{ inputs.version }}", wf.Jobs[job].step(t, "Checkout the tag").With["ref"], job)
	}
	run := wf.Jobs["build"].step(t, "Check that HEAD is the tag commit").Run

	dir := t.TempDir()
	origin, work := filepath.Join(dir, "origin.git"), filepath.Join(dir, "work")
	git := func(d string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = d
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git(dir, "init", "-q", "--bare", origin)
	git(dir, "init", "-q", work)
	git(work, "remote", "add", "origin", origin)
	git(work, "commit", "-q", "--allow-empty", "-m", "a")
	git(work, "tag", "-a", "v0.29.0", "-m", "v0.29.0")
	git(work, "commit", "-q", "--allow-empty", "-m", "b")
	git(work, "push", "-q", "origin", "HEAD:refs/heads/main", "v0.29.0")

	output := filepath.Join(dir, "output")
	code, out, _ := runStep(t, run, work, "VERSION=v0.29.0", "GITHUB_OUTPUT="+output)
	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "but tag v0.29.0 points at")
	git(work, "checkout", "-q", "v0.29.0")
	code, out, _ = runStep(t, run, work, "VERSION=v0.29.0", "GITHUB_OUTPUT="+output)
	assert.Equal(t, 0, code, out)
	sha, err := exec.Command("git", "-C", work, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	got, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, "sha="+strings.TrimSpace(string(sha))+"\n", string(got))
}

// R75: outside a dry run, publish refuses when a Release exists; it creates a draft only,
// with --prerelease for an RC and --latest only for the highest final; a dry run creates nothing.
func TestWorkflowRelease(t *testing.T) {
	t.Parallel()
	wf := loadWorkflow(t)
	publish := wf.Jobs["publish"]

	t.Run("no Release exists", func(t *testing.T) {
		t.Parallel()
		s := publish.step(t, "Check that no Release exists")
		assert.Equal(t, "${{ !inputs.dry_run }}", s.If)
		cases := []struct {
			name   string
			env    []string
			ok     bool
			output string
		}{
			{name: "exists", env: []string{"GH_STDOUT={}"}, output: "a Release for v0.29.0 already exists"},
			{name: "not found", env: []string{"GH_EXIT=1", "GH_STDERR=release not found"}, ok: true},
			{name: "other error", env: []string{"GH_EXIT=1", "GH_STDERR=HTTP 502"}, output: "gh release view v0.29.0 failed: HTTP 502"},
		}
		for _, c := range cases {
			code, out, calls := runStep(t, s.Run, t.TempDir(), append([]string{"VERSION=v0.29.0"}, c.env...)...)
			assert.Equal(t, c.ok, code == 0, "%s: %s", c.name, out)
			assert.Contains(t, out, c.output, c.name)
			assert.Contains(t, calls, "release view v0.29.0", c.name)
		}
	})

	t.Run("flags", func(t *testing.T) {
		t.Parallel()
		run := publish.step(t, "Compute the Release flags").Run
		dir := t.TempDir()
		origin, work := filepath.Join(dir, "origin.git"), filepath.Join(dir, "work")
		for _, args := range [][]string{{"init", "-q", "--bare", origin}, {"init", "-q", work}} {
			out, err := exec.Command("git", args...).CombinedOutput()
			require.NoError(t, err, "%s", out)
		}
		gitIn := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = work
			cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
				"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "git %v: %s", args, out)
		}
		gitIn("remote", "add", "origin", origin)
		gitIn("commit", "-q", "--allow-empty", "-m", "a")
		for _, tag := range []string{"v0.28.0", "v0.28.1", "v0.29.0-rc.1", "v0.29.0", "v0.30.0-rc.1"} {
			gitIn("tag", tag)
		}
		gitIn("push", "-q", "origin", "HEAD:refs/heads/main", "--tags")
		require.NoError(t, os.MkdirAll(filepath.Join(work, "dist"), 0o750))
		require.NoError(t, os.MkdirAll(filepath.Join(work, "docs", "releases"), 0o750))
		for _, f := range []string{"dist/a.tar.gz", "dist/checksums.txt", "docs/releases/v0.29.0.md", "docs/releases/v0.28.2.md",
			"docs/releases/v0.30.0-rc.1.md"} {
			require.NoError(t, os.WriteFile(filepath.Join(work, f), nil, 0o600))
		}
		cases := []struct {
			version, want string
		}{
			{version: "v0.29.0", want: "final=true\nlatest=true\n"},
			{version: "v0.28.2", want: "final=true\nlatest=false\n"},
			{version: "v0.30.0-rc.1", want: "final=false\nlatest=false\n"},
		}
		for _, c := range cases {
			code, out, _ := runStep(t, run, work, "VERSION="+c.version)
			require.Equal(t, 0, code, out)
			assert.True(t, strings.HasSuffix(out, c.want), "%s: %s", c.version, out)
		}
	})

	t.Run("create", func(t *testing.T) {
		t.Parallel()
		run := publish.step(t, "Create the draft Release").Run
		cases := []struct {
			name           string
			env            []string
			want, notWant  []string
			noCall         bool
			wantOutputPart string
		}{
			{name: "RC", env: []string{"VERSION=v0.29.0-rc.1", "FINAL=false", "LATEST=false", "DRY_RUN=false"},
				want: []string{"--draft", "--prerelease", "--latest=false", "--verify-tag", "--title Panurus v0.29.0-rc.1", "--notes-file docs/releases/v0.29.0-rc.1.md"}},
			{name: "highest final", env: []string{"VERSION=v0.29.0", "FINAL=true", "LATEST=true", "DRY_RUN=false"},
				want: []string{"--draft", "--title Panurus v0.29.0 ", "--latest "}, notWant: []string{"--prerelease", "--latest=false"}},
			{name: "older final", env: []string{"VERSION=v0.28.2", "FINAL=true", "LATEST=false", "DRY_RUN=false"},
				want: []string{"--draft", "--latest=false"}, notWant: []string{"--prerelease"}},
			{name: "dry run", env: []string{"VERSION=v0.29.0", "FINAL=true", "LATEST=true", "DRY_RUN=true"}, noCall: true,
				wantOutputPart: "dry run: gh release create v0.29.0"},
		}
		for _, c := range cases {
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "dist"), 0o750))
			for _, f := range []string{"dist/a.tar.gz", "dist/a.cdx.json", "dist/checksums.txt", "dist/checksums.txt.sigstore.json"} {
				require.NoError(t, os.WriteFile(filepath.Join(dir, f), nil, 0o600))
			}
			code, out, calls := runStep(t, run, dir, c.env...)
			require.Equal(t, 0, code, "%s: %s", c.name, out)
			if c.noCall {
				assert.Empty(t, calls, c.name)
				assert.Contains(t, out, c.wantOutputPart)

				continue
			}
			assert.True(t, strings.HasPrefix(calls, "release create "), "%s: %s", c.name, calls)
			for _, w := range c.want {
				assert.Contains(t, calls, w, c.name)
			}
			for _, w := range c.notWant {
				assert.NotContains(t, calls, w, c.name)
			}
			assert.Contains(t, calls, "dist/a.tar.gz dist/a.cdx.json dist/checksums.txt dist/checksums.txt.sigstore.json", c.name)
		}
	})

	t.Run("dry run creates nothing and lists no bundle", func(t *testing.T) {
		t.Parallel()
		_, out, _ := runStep(t, publish.step(t, "Create the draft Release").Run, t.TempDir(), "VERSION=v0.29.0", "FINAL=true", "LATEST=true", "DRY_RUN=true")
		assert.NotContains(t, out, "sigstore.json")
		assert.Contains(t, out, "dist/*.cdx.json dist/checksums.txt")
	})

	t.Run("SBOMs join checksums.txt", func(t *testing.T) {
		t.Parallel()
		run := publish.step(t, "Add the SBOMs to checksums.txt").Run
		dir := t.TempDir()
		for _, d := range []string{"dist", "sbom"} {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, d), 0o750))
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dist", "checksums.txt"), []byte("aa  a.tar.gz\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sbom", "panurus.cdx.json"), []byte("{}"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sbom", "go-mod-amended.txt"), []byte("x"), 0o600))
		code, out, _ := runStep(t, run, dir)
		require.Equal(t, 0, code, out)
		got, err := os.ReadFile(filepath.Join(dir, "dist", "checksums.txt"))
		require.NoError(t, err)
		// sha256 of "{}".
		assert.Equal(t, "aa  a.tar.gz\n44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a  panurus.cdx.json\n", string(got))
		assert.NoFileExists(t, filepath.Join(dir, "dist", "go-mod-amended.txt"))

		// No SBOM: fail.
		code, out, _ = runStep(t, run, t.TempDir())
		assert.NotEqual(t, 0, code)
		assert.Contains(t, out, "sbom/ has no SBOM")
	})
}

// Signing: keyless, skipped on a dry run, verified before the upload, against the workflow on main.
func TestWorkflowSigning(t *testing.T) {
	t.Parallel()
	publish := loadWorkflow(t).Jobs["publish"]
	idx := map[string]int{}
	for i, s := range publish.Steps {
		idx[s.Name] = i
	}
	for _, n := range []string{"Install cosign", "Sign checksums.txt", "Verify the signature", "Attest the build provenance"} {
		require.Contains(t, idx, n)
		assert.Equal(t, "${{ !inputs.dry_run }}", publish.Steps[idx[n]].If, n)
		assert.Less(t, idx[n], idx["Create the draft Release"], n)
	}
	assert.Less(t, idx["Add the SBOMs to checksums.txt"], idx["Sign checksums.txt"])
	assert.Less(t, idx["Sign checksums.txt"], idx["Verify the signature"])
	assert.Less(t, idx["Verify the signature"], idx["Create the draft Release"])
	assert.Contains(t, publish.step(t, "Sign checksums.txt").Run, "cosign sign-blob --yes --bundle dist/checksums.txt.sigstore.json dist/checksums.txt")
	v := publish.step(t, "Verify the signature").Run
	assert.Contains(t, v, `/.github/workflows/release.yml@refs/heads/main"`)
	assert.Contains(t, v, "--certificate-oidc-issuer https://token.actions.githubusercontent.com")
	assert.NotContains(t, v, "${{", "no expression in shell")
	assert.Regexp(t, `^actions/attest-build-provenance@[0-9a-f]{40}$`, publish.step(t, "Attest the build provenance").Uses)
	assert.Equal(t, "dist/checksums.txt", publish.step(t, "Attest the build provenance").With["subject-checksums"])
}
