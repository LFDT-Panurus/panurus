#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Reports the API changes of the Panurus modules between BASE and HEAD with
# apidiff. It implements `make api-report`.
# See docs/development/release-scripts.md, section "api-report.sh".
#
# Environment: BASE, HEAD (default HEAD), MODULES (default GO_MODULES),
# TAGS, FORMAT (md or json, default md), DRY.
# The script is read-only: it works on `git archive` copies in a temporary
# directory, so DRY=1 changes nothing.
#
# The report never fails on API changes. A module that apidiff cannot compare gets an
# apidiff-failed record, and a ::warning:: when GITHUB_ACTIONS is set; the other modules are
# still reported.
# Exit codes: 0, or 2 on a tool or input error.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

readonly PROG="api-report.sh"
readonly FILTER_RE='(^|/)(mocks?|fakes?|testutils)(\.|/|:|$)|(^|/)ci/scripts(\.|/|:|$)'
readonly ROOT_TAG_RE='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'

die() {
    local code="$1"
    shift
    printf '%s: %s\n' "${PROG}" "$*" >&2
    exit "${code}"
}

usage() {
    die 2 "usage: [BASE=<rev>] [HEAD=<rev>] [MODULES=<dirs>] [TAGS=<a,b>] [FORMAT=md|json] [DRY=1] $0"
}

check_flag() {
    local name="$1" value="$2"
    if [[ -n "${value}" && "${value}" != "1" ]]; then
        die 2 "${name} must be 1 or empty, got '${value}'"
    fi
}

# ---------------------------------------------------------------- inputs

if [[ $# -gt 0 ]]; then
    usage
fi

BASE="${BASE:-}"
HEAD="${HEAD:-HEAD}"
MODULES="${MODULES:-}"
TAGS="${TAGS:-}"
FORMAT="${FORMAT:-md}"
DRY="${DRY:-}"

check_flag DRY "${DRY}"
case "${FORMAT}" in
    md | json) ;;
    *) die 2 "FORMAT must be md or json, got '${FORMAT}'" ;;
esac
if [[ -n "${TAGS}" && ! "${TAGS}" =~ ^[A-Za-z0-9_.]+(,[A-Za-z0-9_.]+)*$ ]]; then
    die 2 "TAGS must be a comma-separated list of build tags, got '${TAGS}'"
fi

for tool in git go jq apidiff; do
    if ! command -v "${tool}" >/dev/null 2>&1; then
        die 2 "required tool '${tool}' not found on PATH (run make install-tools)"
    fi
done

TOP="$(git rev-parse --show-toplevel 2>/dev/null)" || die 2 "not inside a git repository"
cd "${TOP}"

HEAD_SHA="$(git rev-parse -q --verify "${HEAD}^{commit}")" || die 2 "HEAD '${HEAD}' is not a commit"

# parse_go_modules <rev> <makefile> sets RELEASE_MODULES from the Makefile text at <rev>.
parse_go_modules() {
    if ! release_parse_go_modules "$2"; then
        case "${RELEASE_ERR}" in
            invalid*) die 2 "invalid GO_MODULES entry '${RELEASE_ERR#invalid }' at $1" ;;
            duplicate*) die 2 "duplicate GO_MODULES entry '${RELEASE_ERR#duplicate }' at $1" ;;
            *) die 2 "the Makefile at $1 must have exactly one non-empty 'GO_MODULES :=' line" ;;
        esac
    fi
}

# GO_MODULES from the Makefile at HEAD.
makefile="$(git show "${HEAD_SHA}:Makefile" 2>/dev/null)" || die 2 "no Makefile at ${HEAD}"
parse_go_modules "${HEAD}" "${makefile}"
GO_MODULES=("${RELEASE_MODULES[@]}")

in_go_modules() {
    local want="$1" d
    for d in "${GO_MODULES[@]}"; do
        if [[ "${d}" == "${want}" ]]; then
            return 0
        fi
    done
    return 1
}

if [[ -z "${MODULES}" ]]; then
    SELECTED=("${GO_MODULES[@]}")
else
    read -r -a SELECTED <<<"${MODULES}"
    if [[ ${#SELECTED[@]} -eq 0 ]]; then
        die 2 "MODULES is empty"
    fi
    for dir in "${SELECTED[@]}"; do
        in_go_modules "${dir}" || die 2 "MODULES entry '${dir}' is not in GO_MODULES"
    done
fi

if [[ -z "${BASE}" ]]; then
    branch="$(git symbolic-ref -q --short HEAD 2>/dev/null || true)"
    if [[ "${branch}" =~ ^release-([0-9]+)\.([0-9]+)$ ]]; then
        # PREV of release-process.md, "Version numbers": the VERSION is unknown here, so the
        # latest final tag of the line, else the highest final root tag below vM.N.0.
        BASE="$(release_prev "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${HEAD_SHA}" auto)" ||
            die 2 "BASE: no PREV for ${branch}: no final root tag below v${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.0"
    else
        die 2 "BASE is required outside a release-M.N branch"
    fi
fi
BASE_SHA="$(git rev-parse -q --verify "${BASE}^{commit}")" || die 2 "BASE '${BASE}' is not a commit"
# GO_MODULES from the Makefile at BASE. A BASE without a Makefile or a GO_MODULES line
# lists no module.
BASE_MODULES=()
if makefile="$(git show "${BASE_SHA}:Makefile" 2>/dev/null)"; then
    if release_parse_go_modules "${makefile}"; then
        BASE_MODULES=("${RELEASE_MODULES[@]}")
    elif [[ "${RELEASE_ERR}" != none ]]; then
        parse_go_modules "${BASE}" "${makefile}"
    fi
fi
BASE_IS_ROOT_TAG=""
if [[ "${BASE}" =~ ${ROOT_TAG_RE} ]] && git rev-parse -q --verify "refs/tags/${BASE}" >/dev/null; then
    BASE_IS_ROOT_TAG=1
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/api-report.XXXXXX")" || die 2 "cannot create a temporary directory"
cleanup() {
    if [[ -n "${WORK:-}" && -d "${WORK}" ]]; then
        chmod -R u+w "${WORK}" 2>/dev/null || true
        rm -rf "${WORK}"
    fi
}
trap cleanup EXIT

# ---------------------------------------------------------------- sources

# src_dir <commit> prints a directory holding `git archive <commit>`.
src_dir() {
    local sha="$1" d="${WORK}/src/$1"
    if [[ ! -d "${d}" ]]; then
        mkdir -p "${d}.tmp"
        if ! git archive --format=tar "${sha}" | tar -xf - -C "${d}.tmp"; then
            die 2 "cannot extract ${sha}"
        fi
        mv "${d}.tmp" "${d}"
    fi
    printf '%s\n' "${d}"
}

# module_line <commit> <dir> prints the module path of <dir>/go.mod at <commit>.
module_line() {
    local file="go.mod"
    if [[ "$2" != "." ]]; then
        file="$2/go.mod"
    fi
    { git show "$1:${file}" 2>/dev/null || true; } | awk '$1 == "module" { gsub(/"/, "", $2); print $2; exit }'
}

# base_of <dir> prints the base commit of the module in <dir>, or nothing for a new module.
base_of() {
    local dir="$1" sha
    if [[ "${dir}" == "." ]]; then
        sha="${BASE_SHA}"
    elif [[ -n "${BASE_IS_ROOT_TAG}" ]]; then
        sha="$(git rev-parse -q --verify "refs/tags/${dir}/${BASE}^{commit}" 2>/dev/null)" || return 0
    else
        sha="${BASE_SHA}"
    fi
    if [[ -n "$(module_line "${sha}" "${dir}")" ]]; then
        printf '%s\n' "${sha}"
    fi
}

# run_tool <log> <dir> <cmd...> runs cmd in dir, logging its stderr.
run_tool() {
    local log="$1" dir="$2"
    shift 2
    (cd "${dir}" && "$@") 2>"${log}"
}

# record <module> <dir> <kind> <package> <message> appends a record.
record() {
    jq -cn --arg m "$1" --arg d "$2" --arg k "$3" --arg p "$4" --arg msg "$5" \
        '{module: $m, dir: $d, kind: $k, package: $p, message: $msg}' >>"${RECORDS}" ||
        die 2 "cannot write a record"
}

# removed <dir> records the removal of the module in <dir>, if it has a base.
removed() {
    local dir="$1" base_sha base_mod
    base_sha="$(base_of "${dir}")"
    [[ -n "${base_sha}" ]] || return 1
    base_mod="$(module_line "${base_sha}" "${dir}")"
    jq -cn --arg m "${base_mod}" --arg d "${dir}" '{module: $m, dir: $d}' >>"${MODLIST}"
    record "${base_mod}" "${dir}" incompatible "${base_mod}" "module removed"
}

# pass_env <tags> <cgo> prints the env assignments of an apidiff pass.
pass_env() {
    local tags="$1" cgo="$2" flags="-mod=mod"
    if [[ -n "${tags}" ]]; then
        flags="${flags} -tags=${tags}"
    fi
    printf '%s\n' "GOOS=linux" "CGO_ENABLED=${cgo}" "GOWORK=off" "GOFLAGS=${flags}"
}

RECORDS="${WORK}/records.jsonl"
: >"${RECORDS}"
MODLIST="${WORK}/modules.jsonl"
: >"${MODLIST}"

# Modules of GO_MODULES at BASE that are not in GO_MODULES at HEAD, whatever MODULES selects.
for dir in ${BASE_MODULES[@]+"${BASE_MODULES[@]}"}; do
    in_go_modules "${dir}" || removed "${dir}" || true
done

for dir in "${SELECTED[@]}"; do
    head_mod="$(module_line "${HEAD_SHA}" "${dir}")"
    if [[ -z "${head_mod}" ]]; then
        removed "${dir}" || die 2 "${dir}: no go.mod with a module line at ${HEAD} or at ${BASE}"
        continue
    fi
    jq -cn --arg m "${head_mod}" --arg d "${dir}" '{module: $m, dir: $d}' >>"${MODLIST}"
    base_sha="$(base_of "${dir}")"
    if [[ -z "${base_sha}" ]]; then
        record "${head_mod}" "${dir}" new-module "${head_mod}" "new module: no base at ${BASE}"
        continue
    fi
    base_mod="$(module_line "${base_sha}" "${dir}")"
    if [[ "${base_mod}" != "${head_mod}" ]]; then
        record "${head_mod}" "${dir}" path-changed "${head_mod}" "MODULE PATH CHANGED: ${base_mod} -> ${head_mod}"
    fi
    base_dir="$(src_dir "${base_sha}")/${dir}"
    head_dir="$(src_dir "${HEAD_SHA}")/${dir}"
    key="$(printf '%s' "${dir}" | tr '/.' '__')"
    for pass in "${RELEASE_API_PASSES[@]}"; do
        # pass is "<tags>:<cgo>"; TAGS adds to the tags of every pass.
        tags="${pass%%:*}"
        tags="${tags}${tags:+${TAGS:+,}}${TAGS}"
        envs=()
        while IFS= read -r e; do envs+=("${e}"); done < <(pass_env "${tags}" "${pass##*:}")
        name="${pass%%:*}"
        out="${WORK}/${key}.${name:-default}"
        step=""
        if ! run_tool "${out}.base.log" "${base_dir}" env "${envs[@]}" apidiff -m -w "${out}.base" .; then
            step=base
        elif ! run_tool "${out}.head.log" "${head_dir}" env "${envs[@]}" apidiff -m -w "${out}.head" .; then
            step=head
        elif ! run_tool "${out}.diff.log" "${WORK}" apidiff -m "${out}.base" "${out}.head" >"${out}.diff"; then
            step=diff
        fi
        if [[ -n "${step}" ]]; then
            # The module cannot be compared: record the error and go on with the next module.
            record "${head_mod}" "${dir}" apidiff-failed "${head_mod}" \
                "apidiff failed on the ${step} of the ${name:-default} pass:"$'\n'"$(tail -n 20 "${out}.${step}.log")"
            if [[ -n "${GITHUB_ACTIONS:-}" ]]; then
                echo "::warning::${PROG}: apidiff failed for ${dir}; see the report" >&2
            fi
            break
        fi
        awk -v mod="${head_mod}" -v dir="${dir}" '
            /^Incompatible changes:$/ { kind = "incompatible"; next }
            /^Compatible changes:$/ { kind = "compatible"; next }
            kind != "" && /^- / { printf "%s\t%s\t%s\t\t%s\n", mod, dir, kind, substr($0, 3) }
        ' "${out}.diff" | jq -R -c 'split("\t") | {module: .[0], dir: .[1], kind: .[2], package: .[3], message: .[4]}' >>"${RECORDS}" ||
            die 2 "cannot parse the apidiff output of ${dir}"
    done
done

# ---------------------------------------------------------------- report

REPORT="${WORK}/report.json"
# Records: module, dir, kind, package (empty: derived from the message), message.
# Kinds: incompatible, compatible, new-module, path-changed, apidiff-failed.
jq -s \
    --arg filter "${FILTER_RE}" \
    --arg reportonly " ${RELEASE_REPORT_ONLY_MODULES[*]} " '
    def object: (index(": ")) as $i | if $i then .[:$i] else . end;
    # [package, identifier] of an apidiff -m message in module $mod.
    def locate($mod):
        (object) as $o
        | if ($o | startswith("package ")) then [$o[8:], ""]
          elif ($o | startswith("./")) then
            ($o | capture("^\\./(?<p>(?:[^/]*/)*[^./]*)\\.(?<id>.*)$")) as $c | [$mod + "/" + $c.p, $c.id]
          elif ($o | contains("/")) then
            ($o | capture("^(?<p>(?:[^/]*/)+[^./]*)\\.(?<id>.*)$")) as $c | [$c.p, $c.id]
          else [$mod, $o] end;
    [ .[]
      | (.module as $mm | if .package == "" then (.message | locate($mm)) else [.package, ""] end) as $loc
      | .package = $loc[0]
      | .filtered = (
            (.kind == "incompatible" or .kind == "compatible") and (
                (.message | object | test($filter))
                or ((.dir as $d | $reportonly | contains(" " + $d + " ")) and ($loc[1] | test("^\\(?\\*?Test")))
            ))
    ]
    | unique_by([.module, .package, .kind, .message])
    | sort_by(.module, .package, .kind, .message)
' "${RECORDS}" >"${REPORT}" || die 2 "cannot build the report"

if [[ "${FORMAT}" == "json" ]]; then
    jq '[.[] | {module, package, kind, message, filtered}]' "${REPORT}" || die 2 "cannot print the report"
else
    jq -r -s \
        --slurpfile report "${REPORT}" \
        --arg base "${BASE}" \
        --arg head "${HEAD}" \
        --arg headSha "${HEAD_SHA}" '
        def items($rs): $rs | group_by(.package)[] | "#### `\(.[0].package)`\n\n" + ([.[] | "- \(.message)"] | join("\n")) + "\n";
        "# API report\n\nBase: `\($base)`. Head: `\($head)` (\($headSha)).\n",
        (.[] | .module as $m | [$report[0][] | select(.module == $m)] as $rs
            | "## \($m)\n",
              ([$rs[] | select(.kind == "path-changed")][] | "**\(.message)**\n"),
              ([$rs[] | select(.kind == "new-module")][] | "New module: no base at `\($base)`.\n"),
              ([$rs[] | select(.kind == "apidiff-failed")][]
                | (.message | index("\n")) as $i
                | "**apidiff failed**: \(.message[:$i])\n\n```text\n\(.message[$i + 1:])\n```\n"),
              (if ([$rs[] | select(.kind != "path-changed")] | length) == 0
               then "No API changes.\n" else empty end),
              ([$rs[] | select(.kind == "incompatible" and (.filtered | not))] as $x
                | if ($x | length) > 0 then "### Incompatible changes\n", items($x) else empty end),
              ([$rs[] | select(.kind == "compatible" and (.filtered | not))] as $x
                | if ($x | length) > 0 then "### Compatible changes\n", items($x) else empty end),
              ([$rs[] | select(.filtered)] as $x
                | if ($x | length) > 0 then
                    "<details><summary>Filtered changes (\($x | length))</summary>\n",
                    ([$x[] | "- `\(.package)` (\(.kind)): \(.message)"] | join("\n")) + "\n",
                    "</details>\n"
                  else empty end)
        )
    ' "${MODLIST}" || die 2 "cannot print the report"
fi

