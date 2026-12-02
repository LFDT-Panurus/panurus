#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Writes one CycloneDX SBOM per Go module, with detected licenses, to the output directory.
# Usage: ci/scripts/sbom-generate.sh [OUTDIR]   (default: sbom)
# Needs cyclonedx-gomod on PATH and the network. Used by bom.yml and license-policy-check.
# A module that does not resolve on its own gets its go.mod and go.sum edited for the run;
# the script restores both on exit. A go.sum that did not exist is removed again on exit.

set -euo pipefail

top=$(git rev-parse --show-toplevel)
cd "$top"
out=${1:-sbom}
mkdir -p "$out"
out=$(cd "$out" && pwd)
rm -f "$out/go-mod-amended.txt"

backup=$(mktemp -d)
restore() {
  for d in "$backup"/*; do
    [ -d "$d" ] || continue
    rel=$(cat "$d/dir")
    cp "$d/go.mod" "$top/$rel/go.mod"
    if [ -f "$d/go.sum" ]; then cp "$d/go.sum" "$top/$rel/go.sum"; else rm -f "$top/$rel/go.sum"; fi
    rm -f "$top/$rel/list.err"
  done
  rm -rf "$backup"
}
trap restore EXIT

mods=$(git ls-files '*go.mod' | sort)
n=0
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
  echo "::group::${dir} -> ${name}.cdx.json (${type})"

  n=$((n + 1))
  mkdir -p "$backup/$n"
  printf '%s' "$dir" >"$backup/$n/dir"
  cp "$dir/go.mod" "$backup/$n/go.mod"
  [ ! -f "$dir/go.sum" ] || cp "$dir/go.sum" "$backup/$n/go.sum"

  # Some modules require a sibling module at a placeholder version (v0.0.0) without replacing
  # it, so their full module graph does not resolve on its own even though they build. For
  # those, point every in-repo module at this checkout, in the job's copy of go.mod only, and
  # record that it was done.
  if ! (cd "$dir" && go list -mod=readonly -m all >/dev/null 2>list.err); then
    echo "::warning file=${modfile}::Module graph does not resolve as committed: $(head -n 1 "$dir/list.err")"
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
  rm -f "$dir/list.err"

  # License detection reads each dependency's source from the module cache, so fetch it first;
  # a download failure is then reported by go itself rather than as a missing license.
  (cd "$dir" && go mod download)
  cyclonedx-gomod mod -json -licenses -type "$type" \
    -output-version 1.6 -output "$out/${name}.cdx.json" "$dir"
  echo "::endgroup::"
done
