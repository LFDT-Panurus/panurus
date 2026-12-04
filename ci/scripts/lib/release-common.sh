#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Shared definitions of the release scripts of ci/scripts and of apidiff.yml.
# See docs/development/release-scripts.md. Sourcing this file only defines variables and
# functions: it runs no command and changes no shell option.
#
# Usage: source "<dir of the script>/lib/release-common.sh"

# shellcheck disable=SC2034 # each script uses a part of these definitions

# ---------------------------------------------------------------- repository identity

# RELEASE_REPO is the GitHub repository. RELEASE_ROOT is the module path of the root module of
# major 0 or 1. RELEASE_ORIGIN_RE matches the https and ssh URLs of RELEASE_REPO.
RELEASE_REPO=LFDT-Panurus/panurus
RELEASE_ROOT=github.com/$RELEASE_REPO
RELEASE_ORIGIN_RE="[:/]${RELEASE_REPO}(\\.git)?\$"

# RELEASE_FSC_REPO is the GitHub repository of FSC. RELEASE_FSC_PATH is its module path.
# FSC supports only its latest two minors.
RELEASE_FSC_REPO=hyperledger-labs/fabric-smart-client
RELEASE_FSC_PATH=github.com/$RELEASE_FSC_REPO

# ---------------------------------------------------------------- versions and commits

# RELEASE_VERSION_RE is the VERSION expression: vM.N.P or vM.N.P-rc.K, no leading zeros, K >= 1.
# BASH_REMATCH: 1 major, 2 minor, 3 patch, 4 the -rc.K suffix, 5 K.
# .github/workflows/release.yml has copies; a test checks that they agree.
RELEASE_VERSION_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.([1-9][0-9]*))?$'
# RELEASE_FINAL_RE matches a final version vM.N.P.
RELEASE_FINAL_RE='^v[0-9]+\.[0-9]+\.[0-9]+$'
# RELEASE_SUBJECT_RE matches the subjects of the release commits D, L, C and R.
RELEASE_V_RE='v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?'
RELEASE_SUBJECT_RE="^(chore\\(release\\): ${RELEASE_V_RE}(: bump library requires|: restore replaces)?|docs\\(release\\): ${RELEASE_V_RE} notes)\$"

# ---------------------------------------------------------------- modules

# RELEASE_UNRELEASED_MODULES are the module directories outside GO_MODULES that are never released.
RELEASE_UNRELEASED_MODULES=(tools cmd/profiler)
# RELEASE_REPORT_ONLY_MODULES are the test-infrastructure modules of GO_MODULES: the API report
# filters their Test* identifiers, and the apidiff gate does not block on them.
RELEASE_REPORT_ONLY_MODULES=(integration)
# RELEASE_API_PASSES are the apidiff passes of api-report.sh, as "<build tags>:<CGO_ENABLED>".
# Empty tags is the default pass.
RELEASE_API_PASSES=(":0" "pkcs11:1")
# RELEASE_DIR_RE matches a GO_MODULES entry other than ".".
RELEASE_DIR_RE='^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$'

# ---------------------------------------------------------------- GitHub metadata

RELEASE_LABEL=release
RELEASE_BREAKING_LABEL=breaking-change
# The backport label of line M.N is ${RELEASE_BACKPORT_LABEL_PREFIX}release-M.N.
RELEASE_BACKPORT_LABEL_PREFIX=backport/
RELEASE_PROJECT=Panurus
# RELEASE_PROJECT_STATUS is the Status of the project that a release PR gets (AGENTS.md).
RELEASE_PROJECT_STATUS="In Review"
RELEASE_CHANNEL='#panurus'
RELEASE_ENVIRONMENT=release
RELEASE_RULESETS=("Release branches" "Release-branch creation" "Tag creation" "Tag immutability")
RELEASE_FUZZ_WORKFLOW=nightly-fuzz.yml
RELEASE_CODEQL_WORKFLOW=codeql-analysis.yml
# The largest GitHub Release body; release.yml uploads docs/releases/vX.md as the body.
# Bytes are at least the characters that GitHub counts.
RELEASE_NOTES_MAX_BYTES=125000

# ---------------------------------------------------------------- functions

# release_parse_go_modules parses the GO_MODULES of Makefile text $1 into the array
# RELEASE_MODULES. It joins lines continued with a backslash, drops comments, and applies
# one "GO_MODULES :=" line and any "GO_MODULES +=" lines in order. On failure it returns 1
# and sets RELEASE_ERR to "none" (no or empty list), "many" (more than one := line),
# "invalid <entry>" or "duplicate <entry>".
release_parse_go_modules() {
    local defs line d n=0 entries=() seen=" "
    RELEASE_MODULES=() RELEASE_ERR=""
    defs=$(awk '
        /\\$/ { sub(/\\$/, ""); buf = buf $0 " "; next }
        { $0 = buf $0; buf = "" }
        /^GO_MODULES[[:space:]]*:=/ { sub(/^GO_MODULES[[:space:]]*:=/, ""); sub(/#.*/, ""); print "=" $0; next }
        /^GO_MODULES[[:space:]]*\+=/ { sub(/^GO_MODULES[[:space:]]*\+=/, ""); sub(/#.*/, ""); print "+" $0 }
    ' <<<"$1")
    while IFS= read -r line; do
        [[ -n $line ]] || continue
        read -r -a d <<<"${line:1}" || true
        if [[ ${line:0:1} == = ]]; then
            n=$((n + 1))
            entries=(${d[@]+"${d[@]}"})
        else
            entries+=(${d[@]+"${d[@]}"})
        fi
    done <<<"$defs"
    if [[ $n -gt 1 ]]; then
        RELEASE_ERR=many
        return 1
    fi
    if [[ $n -eq 0 || ${#entries[@]} -eq 0 ]]; then
        RELEASE_ERR=none
        return 1
    fi
    for d in "${entries[@]}"; do
        if [[ $d != . && ! $d =~ $RELEASE_DIR_RE ]]; then
            RELEASE_ERR="invalid $d"
            return 1
        fi
        if [[ $seen == *" $d "* ]]; then
            RELEASE_ERR="duplicate $d"
            return 1
        fi
        seen+="$d "
    done
    RELEASE_MODULES=("${entries[@]}")
}

# release_fsc_check checks the FSC version $1 against the two latest FSC minors, read from the
# tags of RELEASE_FSC_REPO with gh. It returns 0 when FSC supports the minor of $1, 1 when it
# does not, and 2 when it cannot tell (gh failed, no final FSC tag, or $1 is a v0.0.0 pseudo-version).
# It sets RELEASE_FSC_SUPPORTED to "vA.B and vC.D" when it knows the minors.
release_fsc_check() {
    local tags minors want
    RELEASE_FSC_SUPPORTED=""
    [[ $1 =~ ^v([0-9]+)\.([0-9]+)\.[0-9]+ && $1 != v0.0.0-* ]] || return 2
    want="v${BASH_REMATCH[1]}.${BASH_REMATCH[2]}"
    tags=$(gh api --paginate "repos/$RELEASE_FSC_REPO/tags?per_page=100" --jq '.[].name' 2>/dev/null) || return 2
    minors=$(grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' <<<"$tags" | sed -E 's/\.[0-9]+$//' | sort -u -t. -k1.2,1n -k2,2n | tail -n 2) || return 2
    [[ -n $minors ]] || return 2
    RELEASE_FSC_SUPPORTED=${minors//$'\n'/ and }
    [[ $'\n'$minors$'\n' == *$'\n'$want$'\n'* ]] || return 1
}

# release_modpath prints the module path of GO_MODULES entry $1 for major $2: from major 2,
# the path ends in /v<major>.
release_modpath() {
    local p=$RELEASE_ROOT
    [[ $1 == . ]] || p=$p/$1
    [[ $2 -lt 2 ]] || p=$p/v$2
    printf '%s' "$p"
}

# release_is_unreleased reports whether module directory $1 is in RELEASE_UNRELEASED_MODULES.
release_is_unreleased() {
    local d
    for d in "${RELEASE_UNRELEASED_MODULES[@]}"; do
        [[ $d != "$1" ]] || return 0
    done
    return 1
}

# release_is_tool reports whether GO_MODULES entry $1 is a tool: a module under cmd/. A tool
# drops its replaces in the release commit C; every other submodule is a library.
release_is_tool() { [[ $1 == cmd/* ]]; }

# release_is_library reports whether GO_MODULES entry $1 is a library submodule.
release_is_library() { [[ $1 != . ]] && ! release_is_tool "$1"; }

# release_current_commit sets CUR to the newest commit on ref $1 with subject $2 that no
# later commit reverts ("This reverts commit <sha>" in its body), and NEWEST to the newest
# commit with that subject. Both are empty when there is none. It returns 1 when git log fails.
release_current_commit() {
    local ref=$1 log c body
    CUR="" NEWEST=""
    log=$(git log --format='%H %s' "$ref") || return 1
    for c in $(awk -v s="$2" 'substr($0, 42) == s { print $1 }' <<<"$log"); do
        [[ -n $NEWEST ]] || NEWEST=$c
        body=$(git log --format=%B "$c..$ref") || return 1
        if ! grep -qF "This reverts commit $c" <<<"$body"; then
            CUR=$c
            return 0
        fi
    done
}

# release_prev prints PREV of release-process.md, "Version numbers", for line $1.$2 at commit
# $3. Mode $4: "patch" prints the latest final v$1.$2.* tag reachable from $3; "minor" prints
# the highest final root tag below v$1.$2.0 by semver; "auto" tries patch, then minor.
# It returns 1 when there is none. It reads the local tags.
release_prev() {
    local maj=$1 min=$2 rev=$3 mode=$4 tag
    if [[ $mode != minor ]]; then
        if tag=$(git describe --tags --abbrev=0 --match "v$maj.$min.*" --exclude "v$maj.$min.*-*" "$rev" 2>/dev/null) &&
            [[ $tag =~ ^v$maj\.$min\.[0-9]+$ ]]; then
            printf '%s\n' "$tag"
            return 0
        fi
        [[ $mode == auto ]] || return 1
    fi
    tag=$(git tag -l 'v*' |
        sed -n 's/^v\([0-9][0-9]*\)\.\([0-9][0-9]*\)\.\([0-9][0-9]*\)$/\1 \2 \3/p' |
        awk -v M="$maj" -v N="$min" '($1 < M) || ($1 == M && $2 < N)' |
        sort -k1,1n -k2,2n -k3,3n |
        tail -n 1 |
        awk '{ printf "v%s.%s.%s\n", $1, $2, $3 }')
    [[ -n $tag ]] || return 1
    printf '%s\n' "$tag"
}
