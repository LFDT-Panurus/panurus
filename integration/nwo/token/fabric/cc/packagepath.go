/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cc

import (
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	// fscGithubMarker and fscDirName are the literals the FSC chaincode packager
	// (integration/nwo/fabric/packager/golang.moduleInfo, FSC v0.31.0) cuts paths at.
	fscGithubMarker = "github."
	fscDirName      = "fabric-smart-client"
)

// packagerPath returns the path to pass to the FSC chaincode packager so that it
// packages importPath as built from the module of the working directory.
//
// FSC does not use the import path as is. It computes the source directory from
// the module root of the working directory, so a checkout whose directory name
// differs from its import path (a git worktree) packages the wrong tree.
// packagerPath resolves the real directory and returns the path that FSC maps
// back to it. It mirrors moduleInfo and must be revisited when FSC changes it.
func packagerPath(importPath string) (string, error) {
	pkgDir, err := goOutput("list", "-f", "{{.Dir}}", importPath)
	if err != nil {
		return "", errors.Wrapf(err, "failed to locate the source of [%s]", importPath)
	}
	gomod, err := goOutput("env", "GOMOD")
	if err != nil {
		return "", errors.Wrap(err, "failed to determine the module root")
	}
	if gomod == "" || gomod == "/dev/null" || gomod == "NUL" {
		return "", errors.New("the working directory is not inside a Go module")
	}

	return packagerPathFor(importPath, filepath.Dir(gomod), pkgDir), nil
}

// packagerPathFor returns the path that makes the FSC packager read pkgDir when
// the module root of the working directory is moduleRootDir. If pkgDir is outside
// the tree FSC reads from (for example the module cache), it returns importPath.
func packagerPathFor(importPath, moduleRootDir, pkgDir string) string {
	if before, _, ok := strings.Cut(moduleRootDir, fscGithubMarker); ok {
		// FSC reads: before + path
		if !strings.HasPrefix(pkgDir, before) {
			return importPath
		}

		return strings.TrimPrefix(pkgDir, before)
	}

	// FSC reads: moduleRootDir + path[index(path, fscDirName)+len(fscDirName):]
	rel, err := filepath.Rel(moduleRootDir, pkgDir)
	if err != nil {
		return importPath
	}

	return fscDirName + string(filepath.Separator) + rel
}

func goOutput(args ...string) (string, error) {
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		if exitErr, ok := errors.Cause(err).(*exec.ExitError); ok {
			return "", errors.Wrapf(err, "go %s: %s", strings.Join(args, " "), exitErr.Stderr)
		}

		return "", errors.Wrapf(err, "go %s", strings.Join(args, " "))
	}

	return strings.TrimSpace(string(out)), nil
}
