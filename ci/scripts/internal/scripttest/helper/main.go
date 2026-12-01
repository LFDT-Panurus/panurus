/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Command helper backs the scripttest harness. It has three modes:
//
//	helper rebuild <proxyDir> <gitDir>                 write every module tag of gitDir into a GOPROXY directory
//	helper add <proxyDir> <modPath> <version> <srcDir> write the module in srcDir into a GOPROXY directory
//	helper gh <stateDir> <args...>                     act as a fake gh: log the call, answer from rules.json
package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

func main() {
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "gh" {
		os.Exit(fakeGH(args[1], args[2:]))
	}
	if err := run(args); err != nil {
		_, _ = os.Stderr.WriteString("scripttest helper: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 3 && args[0] == "rebuild":
		return rebuild(args[1], args[2])
	case len(args) == 5 && args[0] == "add":
		return add(args[1], args[2], args[3], args[4])
	}

	return errors.Errorf("usage: helper rebuild|add|gh ...; got %q", args)
}

var semverRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

type file struct {
	name string
	data []byte
}

// rebuild writes one proxy entry per module tag (vX or <dir>/vX) of the repository.
func rebuild(proxyDir, gitDir string) error {
	out, err := git(gitDir, "for-each-ref", "--format=%(refname:short)", "refs/tags")
	if err != nil {
		return err
	}
	versions := map[string][]string{}
	for tag := range strings.FieldsSeq(out) {
		dir, version := ".", tag
		if i := strings.LastIndex(tag, "/"); i >= 0 {
			dir, version = tag[:i], tag[i+1:]
		}
		if !semverRE.MatchString(version) {
			continue
		}
		modPath, err := writeTag(proxyDir, gitDir, tag, dir, version)
		if err != nil {
			return errors.WithMessagef(err, "tag %s", tag)
		}
		if modPath != "" {
			versions[modPath] = append(versions[modPath], version)
		}
	}
	for modPath, vs := range versions {
		sort.Strings(vs)
		if err := writeFile(filepath.Join(proxyDir, escape(modPath), "@v", "list"), []byte(strings.Join(vs, "\n")+"\n")); err != nil {
			return err
		}
	}

	return nil
}

// writeTag writes the module at dir of tag. It returns "" when dir holds no go.mod at tag.
func writeTag(proxyDir, gitDir, tag, dir, version string) (string, error) {
	commit := tag + "^{commit}"
	tree, err := git(gitDir, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return "", err
	}
	type entry struct{ mode, sha, name string }
	var entries []entry
	modDirs := map[string]bool{}
	for line := range strings.SplitSeq(tree, "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 3 || f[1] != "blob" || f[0] == "120000" {
			continue
		}
		entries = append(entries, entry{f[0], f[2], name})
		if path.Base(name) == "go.mod" {
			modDirs[path.Dir(name)] = true
		}
	}
	if !modDirs[dir] {
		return "", nil
	}
	var files []file
	var gomod []byte
	for _, e := range entries {
		rel, ok := within(dir, e.name)
		if !ok || nested(dir, rel, modDirs) {
			continue
		}
		data, err := git(gitDir, "cat-file", "blob", e.sha)
		if err != nil {
			return "", err
		}
		files = append(files, file{rel, []byte(data)})
		if rel == "go.mod" {
			gomod = []byte(data)
		}
	}
	modPath := modulePath(gomod)
	if modPath == "" {
		return "", errors.Errorf("no module line in %s/go.mod", dir)
	}
	ts, err := git(gitDir, "log", "-1", "--format=%cI", commit)
	if err != nil {
		return "", err
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(ts))
	if err != nil {
		return "", errors.Wrapf(err, "parse commit time")
	}

	return modPath, writeVersion(proxyDir, modPath, version, t, gomod, files)
}

// within reports name relative to dir, if name is inside dir.
func within(dir, name string) (string, bool) {
	if dir == "." {
		return name, true
	}
	if strings.HasPrefix(name, dir+"/") {
		return name[len(dir)+1:], true
	}

	return "", false
}

// nested reports whether rel (relative to dir) lies under a directory with its own go.mod.
func nested(dir, rel string, modDirs map[string]bool) bool {
	for d := path.Dir(rel); d != "."; d = path.Dir(d) {
		if modDirs[path.Join(dir, d)] {
			return true
		}
	}

	return false
}

func add(proxyDir, modPath, version, srcDir string) error {
	var files []file
	var gomod []byte
	src := os.DirFS(srcDir)
	err := fs.WalkDir(src, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(src, rel)
		if err != nil {
			return err
		}
		files = append(files, file{rel, data})
		if rel == "go.mod" {
			gomod = data
		}

		return nil
	})
	if err != nil {
		return errors.Wrapf(err, "read %s", srcDir)
	}
	if modulePath(gomod) != modPath {
		return errors.Errorf("%s/go.mod does not declare module %s", srcDir, modPath)
	}
	if err := writeVersion(proxyDir, modPath, version, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), gomod, files); err != nil {
		return err
	}

	return writeFile(filepath.Join(proxyDir, escape(modPath), "@v", "list"), []byte(version+"\n"))
}

func writeVersion(proxyDir, modPath, version string, t time.Time, gomod []byte, files []file) error {
	base := filepath.Join(proxyDir, escape(modPath), "@v", escape(version))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, err := zw.Create(modPath + "@" + version + "/" + f.name)
		if err != nil {
			return errors.Wrapf(err, "zip %s", f.name)
		}
		if _, err := w.Write(f.data); err != nil {
			return errors.Wrapf(err, "zip %s", f.name)
		}
	}
	if err := zw.Close(); err != nil {
		return errors.Wrapf(err, "zip close")
	}
	info, err := json.Marshal(map[string]string{"Version": version, "Time": t.UTC().Format(time.RFC3339)})
	if err != nil {
		return errors.Wrapf(err, "marshal info")
	}
	for ext, data := range map[string][]byte{".info": info, ".mod": gomod, ".zip": buf.Bytes()} {
		if err := writeFile(base+ext, data); err != nil {
			return err
		}
	}

	return nil
}

func modulePath(gomod []byte) string {
	for line := range strings.SplitSeq(string(gomod), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "module" {
			return strings.Trim(f[1], `"`)
		}
	}

	return ""
}

// escape applies the module proxy case encoding: each upper-case letter becomes '!' plus its lower case.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}

	return b.String()
}

func writeFile(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil { //nolint:gosec // paths come from the harness
		return errors.Wrapf(err, "mkdir for %s", name)
	}

	return errors.Wrapf(os.WriteFile(name, data, 0o600), "write %s", name) //nolint:gosec // paths come from the harness
}

func git(gitDir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"--git-dir", gitDir}, args...)...) //nolint:gosec // args come from the harness
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", errors.Wrapf(err, "git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
	}

	return string(out), nil
}

// rule is one canned answer of the fake gh. The scripttest package writes the same JSON shape.
type rule struct {
	Match  []string `json:"match"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// fakeGH logs args to stateDir/calls.jsonl and answers with the newest rule of stateDir/rules.json
// whose Match words appear in args in order. A --jq/-q expression is applied to the answer with jq -r.
func fakeGH(stateDir string, args []string) int {
	fail := func(msg string) int {
		_, _ = os.Stderr.WriteString("fake gh: " + msg + "\n")

		return 1
	}
	line, err := json.Marshal(args)
	if err != nil {
		return fail(err.Error())
	}
	f, err := os.OpenFile(filepath.Join(stateDir, "calls.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // stateDir comes from the harness
	if err != nil {
		return fail(err.Error())
	}
	_, werr := f.Write(append(line, '\n'))
	if cerr := f.Close(); werr != nil || cerr != nil {
		return fail("cannot log call")
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "rules.json")) //nolint:gosec // stateDir comes from the harness
	if err != nil && !os.IsNotExist(err) {
		return fail(err.Error())
	}
	var rules []rule
	if len(data) > 0 {
		if err := json.Unmarshal(data, &rules); err != nil {
			return fail("rules.json: " + err.Error())
		}
	}
	for _, r := range slices.Backward(rules) {
		if !subsequence(r.Match, args) {
			continue
		}
		_, _ = os.Stderr.WriteString(r.Stderr)
		out := r.Stdout
		if expr, ok := jqExpr(args); ok && r.Exit == 0 {
			cmd := exec.Command("jq", "-r", expr) //nolint:gosec // jq runs the expression gh would run
			cmd.Stdin = strings.NewReader(out)
			cmd.Stderr = os.Stderr
			b, err := cmd.Output()
			if err != nil {
				return fail("jq " + expr + ": " + err.Error())
			}
			out = string(b)
		}
		_, _ = os.Stdout.WriteString(out)

		return r.Exit
	}

	return fail("no rule for: gh " + strings.Join(args, " "))
}

func subsequence(match, args []string) bool {
	i := 0
	for _, a := range args {
		if i < len(match) && a == match[i] {
			i++
		}
	}

	return i == len(match)
}

func jqExpr(args []string) (string, bool) {
	for i, a := range args {
		if (a == "--jq" || a == "-q") && i+1 < len(args) {
			return args[i+1], true
		}
		if v, ok := strings.CutPrefix(a, "--jq="); ok {
			return v, true
		}
	}

	return "", false
}
