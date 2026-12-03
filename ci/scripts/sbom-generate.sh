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
# A module that does not resolve on its own gets, in the copy, a replace of every in-repo module.

set -euo pipefail

src=$(git rev-parse --show-toplevel)
cd "$src"
out=${1:-sbom}
mkdir -p "$out"
out=$(cd "$out" && pwd)
rm -f "$out/go-mod-amended.txt"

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
warn() { if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::warning file=$1::$2"; else echo "warning: $1: $2"; fi; }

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

  # Some modules require a sibling module at a placeholder version (v0.0.0) without replacing
  # it, so their full module graph does not resolve on its own even though they build. For
  # those, point every in-repo module at the copy and record that it was done.
  if ! (cd "$dir" && go list -mod=readonly -m all >/dev/null 2>"$top/list.err"); then
    warn "$modfile" "Module graph does not resolve as committed: $(head -n 1 "$top/list.err")"
    echo "Using this checkout for in-repo modules."
    for other in $mods; do
      odir=$(dirname "$other")
      [ "$odir" = "$dir" ] && continue
      opath=$(awk '$1 == "module" { print $2; exit }' "$other")
      # No "/." for the root module: cyclonedx-gomod hashes a replaced module's directory
      # and mangles file names when the path does not end in a directory name.
      target="$top"
      [ "$odir" = "." ] || target="$top/${odir}"
      (cd "$dir" && go mod edit -replace "${opath}=${target}")
    done
    printf '%s\n' "$dir" >>"$out/go-mod-amended.txt"
  fi
  rm -f "$top/list.err"

  # License detection reads each dependency's source from the module cache, so fetch it first;
  # a download failure is then reported by go itself rather than as a missing license.
  (cd "$dir" && go mod download)
  cyclonedx-gomod mod -json -licenses -type "$type" \
    -output-version 1.6 -output "$out/${name}.cdx.json" "$dir"
  endgroup
done
