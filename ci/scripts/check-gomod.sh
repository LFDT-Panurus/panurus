#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Checks the go.mod files of the GO_MODULES list in the Makefile:
# - each module has a local replace, to the module's directory, for every
#   Panurus module it requires, directly or indirectly;
# - no Panurus require is v0.0.0 or v0.0.0-*;
# - no go.mod (tools/go.mod included) has a toolchain line.
# See docs/development/release-scripts.md, section 6 (check-gomod.sh).
#
# The script is read-only, so DRY=1 changes nothing.
# Exit codes: 0 on success, 1 on a failed check (one file:line per problem),
# 2 on a usage or tool error.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

readonly PROG="check-gomod.sh"
readonly ROOT_PATH="${RELEASE_ROOT}"

die() {
    local code="$1"
    shift
    printf '%s: %s\n' "${PROG}" "$*" >&2
    exit "${code}"
}

if [[ $# -gt 0 ]]; then
    die 2 "usage: [DRY=1] $0"
fi
DRY="${DRY:-}"
if [[ -n "${DRY}" && "${DRY}" != "1" ]]; then
    die 2 "DRY must be 1 or empty, got '${DRY}'"
fi
for tool in git go jq awk; do
    if ! command -v "${tool}" >/dev/null 2>&1; then
        die 2 "required tool '${tool}' not found on PATH"
    fi
done

TOP="$(git rev-parse --show-toplevel 2>/dev/null)" || die 2 "not inside a git repository"
cd "${TOP}"

if [[ ! -f Makefile ]]; then
    die 2 "no Makefile in ${TOP}"
fi
if ! release_parse_go_modules "$(cat Makefile)"; then
    case "${RELEASE_ERR}" in
        invalid*) die 2 "invalid GO_MODULES entry '${RELEASE_ERR#invalid }'" ;;
        *) die 2 "the Makefile must have exactly one non-empty 'GO_MODULES :=' line" ;;
    esac
fi
GO_MODULES=("${RELEASE_MODULES[@]}")

WORK="$(mktemp -d "${TMPDIR:-/tmp}/check-gomod.XXXXXX")" || die 2 "cannot create a temporary directory"
trap 'rm -rf "${WORK}"' EXIT

mods="${WORK}/mods.jsonl"
: >"${mods}"
problems="${WORK}/problems.txt"
: >"${problems}"

for dir in "${GO_MODULES[@]}"; do
    file="go.mod"
    if [[ "${dir}" != "." ]]; then
        file="${dir}/go.mod"
    fi
    if [[ ! -f "${file}" ]]; then
        printf '%s:0: missing go.mod of GO_MODULES entry %s\n' "${file}" "${dir}" >>"${problems}"
        continue
    fi
    json="$(GOWORK=off GOFLAGS='' go mod edit -json "${file}" 2>"${WORK}/err")" ||
        die 2 "go mod edit -json ${file} failed: $(cat "${WORK}/err")"
    jq -c --arg dir "${dir}" --arg file "${file}" '{dir: $dir, file: $file, mod: .}' <<<"${json}" >>"${mods}" ||
        die 2 "cannot parse go mod edit -json ${file}"
done

# Each finding is "file<TAB>kind<TAB>token<TAB>message"; kind selects the line:
# require (a require of token), replace (a replace of token), module.
jq -r -s --arg root "${ROOT_PATH}" '
    def panurus: . == $root or startswith($root + "/");
    # Cleans a slash-separated relative path.
    def clean: reduce (split("/")[] | select(. != "" and . != ".")) as $s ([];
        if $s == ".." and length > 0 and .[-1] != ".." then .[:-1] else . + [$s] end) | join("/");
    def dirpath: if . == "." then "" else . end;
    (map({key: .mod.Module.Path, value: .dir}) | from_entries) as $dirs
    | (map({key: .mod.Module.Path, value: [(.mod.Require // [])[] | .Path | select(panurus)]}) | from_entries) as $reqs
    | .[]
    | . as $m
    | ($m.mod.Require // []) as $req
    | ($m.mod.Replace // []) as $rep
    # Transitive Panurus requires.
    | ([$req[] | .Path | select(panurus)]
        | {seen: unique, frontier: unique}
        | until(.frontier | length == 0;
            ((.frontier | map($reqs[.] // []) | add // []) - .seen | unique) as $new
            | .seen += $new | .frontier = $new)
        | .seen | unique
        | map(select(. != $m.mod.Module.Path))) as $all
    | (
        ($req[] | select((.Path | panurus) and (.Version == "v0.0.0" or (.Version | startswith("v0.0.0-"))))
            | [$m.file, "require", .Path, "placeholder require \(.Path) \(.Version)"]),
        ($all[] as $p
            | ([$rep[] | select(.Old.Path == $p)] | first) as $r
            | (if ([$req[] | select(.Path == $p)] | length) > 0 then "require" else "module" end) as $kind
            | if $r == null then
                [$m.file, $kind, $p, "requires \($p) without a local replace"]
              elif ($r.New.Version // "") != "" or (($r.New.Path | startswith("./") or startswith("../")) | not) then
                [$m.file, "replace", $p, "replace of \($p) is not a local path: \($r.New.Path) \($r.New.Version // "")"]
              elif $dirs[$p] != null and ((($m.dir | dirpath) + "/" + $r.New.Path) | clean) != ($dirs[$p] | dirpath | clean) then
                [$m.file, "replace", $p, "replace of \($p) points to \($r.New.Path), not to the directory \($dirs[$p])"]
              else empty end)
      )
    | @tsv
' "${mods}" >"${WORK}/findings.tsv" || die 2 "cannot analyse the go.mod files"

while IFS=$'\t' read -r file kind token message; do
    line="$(awk -v kind="${kind}" -v tok="${token}" '
        {
            if (kind == "module" && $1 == "module") { print FNR; exit }
            for (i = 1; i <= NF; i++) {
                if ($i != tok) continue
                if (kind == "require" && $0 !~ /=>/ && $0 !~ /^[[:space:]]*(module|replace|exclude|retract)[[:space:]]/) { print FNR; exit }
                if (kind == "replace" && $0 ~ /=>/) { print FNR; exit }
            }
        }' "${file}")"
    printf '%s:%s: %s\n' "${file}" "${line:-0}" "${message}" >>"${problems}"
done <"${WORK}/findings.tsv"

# The toolchain rule covers every go.mod of the repository, tracked or not ignored.
all_gomods="$(git ls-files --cached --others --exclude-standard -- 'go.mod' '*/go.mod' | sort -u)" ||
    die 2 "git ls-files failed"
while IFS= read -r file; do
    [[ -n "${file}" && -f "${file}" ]] || continue
    awk -v f="${file}" '$1 == "toolchain" { printf "%s:%d: toolchain line is not allowed\n", f, FNR }' "${file}" >>"${problems}"
done <<<"${all_gomods}"

if [[ -s "${problems}" ]]; then
    cat "${problems}" >&2
    die 1 "$(wc -l <"${problems}" | tr -d ' ') problem(s) in the go.mod files"
fi
printf '%s: ok\n' "${PROG}"
