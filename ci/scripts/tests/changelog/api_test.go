/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package changelog_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var headerRE = regexp.MustCompile(`(?m)^##+ .*$`)

// headers returns the "##" and "###" lines of note, in order.
func headers(note string) []string { return headerRE.FindAllString(note, -1) }

// topHeaders returns the "## " lines of note, in order.
func topHeaders(note string) []string {
	var out []string
	for _, h := range headers(note) {
		if strings.HasPrefix(h, "## ") {
			out = append(out, h)
		}
	}

	return out
}

// apiSection returns the body of the "### module" section of note, or "" when it is absent.
func apiSection(note, module string) string {
	_, rest, ok := strings.Cut(note, "\n### "+module+"\n")
	if !ok {
		return ""
	}
	body, _, _ := strings.Cut(rest, "\n### ")

	return strings.TrimSpace(body)
}

// TestAPIChanges checks the apidiff part of the note: unfiltered incompatible changes are breaking,
// and each module gets one section with its kinds of changes.
func TestAPIChanges(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	r.WriteFiles(map[string]string{
		"old.go":        "package panurus\n\n// Old goes away.\nfunc Old() {}\n",
		"mocks/mock.go": "// Package mocks holds fakes.\npackage mocks\n\n// FakeOld goes away.\nfunc FakeOld() {}\n",
	})
	r.Commit("chore: base API")
	r.TagAll("v0.28.0", "HEAD")
	r.GH.On("[]", "api")

	r.Git("rm", "-q", "old.go")
	r.WriteFiles(map[string]string{
		"added.go":      "package panurus\n\n// Added is new.\nfunc Added() {}\n",
		"mocks/mock.go": "// Package mocks holds fakes.\npackage mocks\n\n// FakeNew is new.\nfunc FakeNew() {}\n",
	})
	squash(t, r, 50, "refactor(api)!: drop Old", "alice")
	// A module path change: nothing requires cmd/tool, so only its go.mod changes.
	r.Cmd(r.Dir+"/"+scripttest.ToolDir, []string{"GOWORK=off"}, "go", "mod", "edit", "-module="+scripttest.RootPath+"/"+scripttest.ToolDir+"/v2")
	r.Commit("chore: move tool")
	r.ReleaseBranch("0.29")

	res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)
	note := res.Stdout

	// C12: the unfiltered incompatible change and the ! title are breaking; the removed mock is not.
	breaking := section(note, "Breaking changes")
	assert.Contains(t, breaking, "- `"+scripttest.RootPath+"`: Old: removed", note)
	assert.Contains(t, breaking, entry("refactor(api)!: drop Old", 50, "alice"), note)
	assert.NotContains(t, breaking, "FakeOld", note)
	assert.NotContains(t, breaking, "Added", note)

	// C18: one section per module, with Incompatible, Compatible and collapsed mocks.
	root := apiSection(note, scripttest.RootPath)
	assert.Contains(t, root, "#### Incompatible\n\n- `"+scripttest.RootPath+"`: Old: removed", root)
	assert.Contains(t, root, "#### Compatible\n\n- `"+scripttest.RootPath+"`: Added: added", root)
	_, mocks, ok := strings.Cut(root, "<details>\n<summary>Mocks and test helpers</summary>\n\n")
	require.True(t, ok, root)
	assert.Contains(t, mocks, "FakeOld")
	assert.Contains(t, mocks, "FakeNew")
	assert.True(t, strings.HasSuffix(mocks, "\n\n</details>"), mocks)
	incompatible, _, _ := strings.Cut(root, "#### Compatible")
	assert.NotContains(t, incompatible, "FakeOld", "a mock is not listed as incompatible")

	tool := apiSection(note, scripttest.RootPath+"/"+scripttest.ToolDir+"/v2")
	assert.Contains(t, tool, "**MODULE PATH CHANGED**: ", note)
	assert.NotContains(t, tool, "MODULE PATH CHANGED: ", "the label is not repeated")
	assert.Contains(t, tool, scripttest.RootPath+"/"+scripttest.ToolDir+" -> "+scripttest.RootPath+"/"+scripttest.ToolDir+"/v2", note)
	// api-report.sh lists only modules with records; the notes add the root module.
	assert.NotContains(t, note, "\n### "+scripttest.RootPath+"/"+scripttest.LibDir+"\n", "an unchanged submodule has no section")
}

// TestNewModules checks that submodules without a <dir>/PREV tag are listed as new modules (C19).
func TestNewModules(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	// Only the root tag, as for v0.28.0 in the real repository.
	r.Tag("v0.28.0", "HEAD")
	r.Push("v0.28.0")
	r.GH.On("[]", "api")
	r.Commit("chore: after the root tag")
	r.ReleaseBranch("0.29")

	res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)
	for _, m := range []string{scripttest.LibDir, scripttest.ToolDir} {
		assert.Equal(t, "New module.", apiSection(res.Stdout, scripttest.RootPath+"/"+m), m)
	}
	assert.NotContains(t, apiSection(res.Stdout, scripttest.RootPath), "New module.")
}

// TestEmptySections checks that empty sections are omitted, and that API changes per module
// and the root module section stay (C16).
func TestEmptySections(t *testing.T) {
	t.Parallel()
	r := setup(t)
	r.ReleaseBranch("0.29")

	res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)
	assert.Equal(t, []string{
		"## API changes per module",
		"### " + scripttest.RootPath,
	}, headers(res.Stdout), res.Stdout)
}

// TestAPIFailedModule checks that a module apidiff cannot compare gets a note in its section and
// a warning on stderr, and that the other modules are still reported.
func TestAPIFailedModule(t *testing.T) {
	t.Parallel()
	r := scripttest.New(t)
	r.WriteFiles(map[string]string{scripttest.LibDir + "/bad.go": "package lib\n\n// Bad does not build.\nfunc Bad() { undefinedFunc() }\n"})
	r.Commit("chore: base API")
	r.TagAll("v0.28.0", "HEAD")
	r.GH.On("[]", "api")

	r.Git("rm", "-q", scripttest.LibDir+"/bad.go")
	r.WriteFiles(map[string]string{"added.go": "package panurus\n\n// Added is new.\nfunc Added() {}\n"})
	squash(t, r, 51, "feat: add Added", "alice")
	r.ReleaseBranch("0.29")

	res := r.Run(script, []string{"VERSION=v0.29.0", "DRY=1"})
	require.Equal(t, 0, res.Code, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)
	lib := scripttest.RootPath + "/" + scripttest.LibDir
	assert.Contains(t, apiSection(res.Stdout, lib), "**apidiff failed**: the API changes of this module are unknown.", res.Stdout)
	assert.Contains(t, apiSection(res.Stdout, scripttest.RootPath), "Added", res.Stdout)
	assert.Contains(t, res.Stderr, "changelog.sh: WARNING: apidiff failed for "+lib+"; its API changes are not in the notes")
}
