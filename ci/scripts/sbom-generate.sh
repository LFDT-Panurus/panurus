#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Writes one CycloneDX SBOM per Go module, with detected licenses, to the output directory.
# Usage: ci/scripts/sbom-generate.sh [OUTDIR]   (default: sbom)
# Needs cyclonedx-gomod (the version in ci/scripts/cyclonedx-gomod.version) on PATH and the network.
# Used by bom.yml, license-policy.yml, release.yml and `make license-policy-check`.
# The script works in a temporary copy of the tracked files, so it never writes to the checkout.
# A module whose graph does not resolve fails the run (see `make module-graph-check`).

set -euo pipefail

src=$(git rev-parse --show-toplevel)
cd "$src"
out=${1:-sbom}
mkdir -p "$out"
out=$(cd "$out" && pwd)

if ! command -v cyclonedx-gomod >/dev/null 2>&1; then
  echo "sbom-generate.sh: cyclonedx-gomod is not on PATH; run:" >&2
  echo "  go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@$(cat ci/scripts/cyclonedx-gomod.version)" >&2
  exit 2
fi

# The tracked files with their working-tree content (not .git). Relative replaces in the go.mod
# files keep their meaning in the copy. A tracked file deleted in the working tree is skipped.
top=$(mktemp -d)
trap 'rm -rf "$top"' EXIT
git ls-files -z | while IFS= read -r -d '' f; do
  if [ -e "$f" ] || [ -L "$f" ]; then printf '%s\0' "$f"; fi
done | tar --null -T - -cf - | tar -xf - -C "$top"
# cyclonedx-gomod reads the module versions from git: point the copy at the repository (read only).
printf 'gitdir: %s\n' "$(git rev-parse --absolute-git-dir)" >"$top/.git"
cd "$top"

# Workflow commands are for the GitHub log; elsewhere print plain text.
group() { if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::group::$1"; else echo "== $1"; fi; }
endgroup() { if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::endgroup::"; fi; }

mods=$(find . -name go.mod -not -path './.git/*' | sed 's|^\./||' | sort)
for modfile in $mods; do
  dir=$(dirname "$modfile")
  if [ "$dir" = "." ]; then
    name=panurus
  else
    name="panurus-$(printf '%s' "$dir" | tr '/' '-')"
  fi
  # The command-line tools are applications; everything else is consumed as a library.
  case "$dir" in
    cmd/*) type=application ;;
    *) type=library ;;
  esac
  group "${dir} -> ${name}.cdx.json (${type})"

  # 'make module-graph-check' keeps every module graph resolvable; fail here too rather than
  # build an SBOM from a broken graph.
  ci/scripts/module-graph-check.sh "$dir"

  # License detection reads each dependency's source from the module cache, so fetch it first;
  # a download failure is then reported by go itself rather than as a missing license.
  (cd "$dir" && go mod download)
  cyclonedx-gomod mod -json -licenses -type "$type" \
    -output-version 1.6 -output "$out/${name}.cdx.json" "$dir"
  endgroup
done
