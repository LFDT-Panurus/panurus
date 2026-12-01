/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package scripttest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/ci/scripts/internal/scripttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) { os.Exit(scripttest.Main(m)) }

func TestRepoBuilds(t *testing.T) {
	r := scripttest.New(t)
	assert.Contains(t, r.Git("show", "HEAD:Makefile"), "GO_MODULES := . lib cmd/tool\n")
	for _, m := range scripttest.Modules {
		r.Cmd(filepath.Join(r.Dir, m), []string{"GOWORK=off", "GOFLAGS=-mod=readonly"}, "go", "build", "./...")
	}
	assert.Equal(t, r.Git("rev-parse", "HEAD"), r.OriginRefs()["refs/heads/main"])

	sha := r.CommitPR("feat(lib): add X", 12)
	assert.Equal(t, "feat(lib): add X (#12)", r.Git("log", "-1", "--format=%s", sha))
	assert.Equal(t, "release-0.29", r.ReleaseBranch("0.29"))
	assert.Equal(t, sha, r.OriginRefs()["refs/heads/release-0.29"])
}

type download struct {
	Sum, GoModSum, Error string
}

func downloadJSON(t *testing.T, r *scripttest.Repo, extra []string, mod string) download {
	t.Helper()
	dir := t.TempDir()
	env := append([]string{"GOWORK=off", "GOFLAGS=-modcacherw", "GOMODCACHE=" + filepath.Join(dir, "modcache")}, extra...)
	var d download
	require.NoError(t, json.Unmarshal([]byte(r.Cmd(dir, env, "go", "mod", "download", "-json", mod)), &d))
	require.Empty(t, d.Error)
	require.NotEmpty(t, d.Sum)

	return d
}

func TestProxyServesPushedTag(t *testing.T) {
	r := scripttest.New(t)
	r.TagAll("v0.2.0", "HEAD")
	assert.Equal(t, "v0.2.0\n", readFile(t, filepath.Join(r.Proxy, "github.com/!l!f!d!t-!panurus/panurus/lib/@v/list")))

	// The local-clone environment of release-scripts.md section 1.3: the go command reads the
	// Panurus modules from origin directly, so its hashes must equal the proxy's.
	direct := []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=url.file://" + r.Origin + ".insteadOf",
		"GIT_CONFIG_VALUE_0=https://" + scripttest.RootPath,
		"GIT_ALLOW_PROTOCOL=file:https",
		"GONOPROXY=" + scripttest.RootPath,
		"GONOSUMDB=" + scripttest.RootPath,
	}
	for _, m := range scripttest.Modules {
		mod := scripttest.RootPath
		if m != "." {
			mod += "/" + m
		}
		fromProxy := downloadJSON(t, r, nil, mod+"@v0.2.0")
		fromOrigin := downloadJSON(t, r, direct, mod+"@v0.2.0")
		assert.Equal(t, fromOrigin, fromProxy, mod)
	}
	downloadJSON(t, r, nil, scripttest.FSCPath+"@"+scripttest.FSCVersion)
}

func TestFakeGH(t *testing.T) {
	r := scripttest.New(t)
	r.ScriptsDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(r.ScriptsDir, "probe.sh"), []byte(`set -euo pipefail
echo "GOFLAGS=${GOFLAGS-unset} GOPROXY=$GOPROXY"
gh release view v1 --json isDraft --jq .isDraft
gh pr create --title x || echo "create exit $?"
gh api repos/o/r -X PATCH -f a=b || true
exit 3
`), 0o644))
	r.GH.On(`{"isDraft":false}`, "release", "view")
	r.GH.On(`{"isDraft":true}`, "release", "view", "v1")

	before := r.OriginRefs()
	res := r.Run("probe.sh", nil)
	assert.Equal(t, 3, res.Code)
	assert.Equal(t, "GOFLAGS=unset GOPROXY="+r.ProxyURL()+"\ntrue\ncreate exit 1\n", res.Stdout)
	assert.Contains(t, res.Stderr, "fake gh: no rule for: gh pr create --title x")
	assert.Len(t, r.GH.Calls(), 3)
	assert.Equal(t, [][]string{{"pr", "create", "--title", "x"}, {"api", "repos/o/r", "-X", "PATCH", "-f", "a=b"}}, r.GH.WriteCalls())
	assert.Equal(t, before, r.OriginRefs())
}

func TestIsWrite(t *testing.T) {
	for args, want := range map[string]bool{
		"auth status":                                   false,
		"pr list --base main --limit 1000":              false,
		"-R o/r run view 1 --json jobs":                 false,
		"api repos/LFDT-Panurus/panurus --jq .x":        false,
		"api graphql -f query={viewer{login}}":          false,
		"api graphql -f query=mutation{x}":              true,
		"api repos/o/r/labels -f name=x":                true,
		"api -X DELETE repos/o/r/git/refs/heads/x":      true,
		"api --method=GET repos/o/r -f per_page=1":      false,
		"pr create --title x":                           true,
		"pr close 1 --delete-branch":                    true,
		"workflow run release.yml --ref v1 -f version=": true,
		"release create v1":                             true,
		"gist create f":                                 true,
	} {
		assert.Equal(t, want, scripttest.IsWrite(strings.Fields(args)), args)
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	require.NoError(t, err)

	return string(data)
}
