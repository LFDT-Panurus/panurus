#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# changelog.sh writes docs/releases/vX.md.
# Spec: docs/development/release-scripts.md, section "changelog.sh".
#
# Environment: VERSION (required), PREV, DRY (1 prints instead of writing).
# Exit codes: 0 success, 1 refusal or tool error, 2 usage error.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

REPO=$RELEASE_REPO
FSC_PATH="github.com/hyperledger-labs/fabric-smart-client"
VERSION_RE=$RELEASE_VERSION_RE
FINAL_RE=$RELEASE_FINAL_RE
BREAKING_TITLE_RE='^[A-Za-z]+(\([^)]*\))?!: '

# SECTIONS are the sections of the note, in order, as "key|heading|patterns". A PR title with
# "!" before ": ", or a PR with the breaking-change label, goes to breaking; else to the first section with a shell pattern that matches
# it; else to other.
SECTIONS=(
    "breaking|Breaking changes|"
    "features|Features|feat:* feat(*"
    "fixes|Fixes|fix:* fix(*"
    "performance|Performance|perf:* perf(*"
    "docs|Docs|docs:* docs(*"
    "cibuild|CI/Build|ci:* ci(* build:* build(*"
    "deps|Dependencies|chore(deps)* Bump*"
    "other|Other|"
)

usage() {
    echo "changelog.sh: $*" >&2
    echo "changelog.sh: usage: VERSION=vM.N.P[-rc.K] [PREV=vM.N.P] [DRY=1] ci/scripts/changelog.sh" >&2
    exit 2
}

die() {
    echo "changelog.sh: $*" >&2
    exit 1
}

info() {
    echo "changelog.sh: $*" >&2
}

# --- inputs -----------------------------------------------------------------

[[ $# -eq 0 ]] || usage "unexpected arguments: $*"

VERSION="${VERSION:-}"
PREV="${PREV:-}"
DRY="${DRY:-}"

[[ -n "$VERSION" ]] || usage "VERSION is required"
[[ "$VERSION" =~ $VERSION_RE ]] || usage "VERSION '$VERSION' does not match vM.N.P or vM.N.0-rc.K"
MAJOR="${BASH_REMATCH[1]}"
MINOR="${BASH_REMATCH[2]}"
PATCH="${BASH_REMATCH[3]}"
RC="${BASH_REMATCH[4]}"
if [[ -n "$RC" && "$PATCH" != "0" ]]; then
    usage "VERSION '$VERSION': an RC must be vM.N.0-rc.K"
fi
case "$DRY" in
    "" | 1) ;;
    *) usage "DRY must be 1 or unset, got '$DRY'" ;;
esac
if [[ -n "$PREV" && ! "$PREV" =~ $FINAL_RE ]]; then
    usage "PREV '$PREV' must be a final version vM.N.P"
fi

LINE="${MAJOR}.${MINOR}"
BRANCH="release-${LINE}"
# A patch is vM.N.P with P > 0.
IS_PATCH=0
if [[ -z "$RC" && "$PATCH" != "0" ]]; then
    IS_PATCH=1
fi

for tool in git go jq gh; do
    command -v "$tool" >/dev/null 2>&1 || die "required tool '$tool' is not on PATH"
done

TOP="$(git rev-parse --show-toplevel 2>/dev/null)" || die "not inside a git repository"
cd "$TOP"
SCRIPTS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
[[ -f "$SCRIPTS_DIR/api-report.sh" ]] || die "missing $SCRIPTS_DIR/api-report.sh"

TMP="$(mktemp -d)" || die "cannot create a temporary directory"
cleanup() { rm -rf "$TMP"; }
trap cleanup EXIT

# --- checks -----------------------------------------------------------------

head_sha="$(git rev-parse --verify --quiet 'HEAD^{commit}')" || die "HEAD is not a commit"
origin_sha="$(git rev-parse --verify --quiet "refs/remotes/origin/${BRANCH}^{commit}")" ||
    die "origin/${BRANCH} does not exist; run git fetch origin"
[[ "$head_sha" == "$origin_sha" ]] ||
    die "HEAD ($head_sha) is not origin/${BRANCH} ($origin_sha); check out origin/${BRANCH}"

NOTES="docs/releases/${VERSION}.md"

[[ ! -e "$NOTES" ]] || die "$NOTES already exists; delete it to regenerate"

# --- PREV -------------------------------------------------------------------

AUTO_PREV=0
if [[ -z "$PREV" ]]; then
    AUTO_PREV=1
    if [[ "$IS_PATCH" == 1 ]]; then
        PREV="$(release_prev "$MAJOR" "$MINOR" HEAD patch)" || die "no v${LINE}.* tag below HEAD; set PREV"
    else
        PREV="$(release_prev "$MAJOR" "$MINOR" HEAD minor)" || die "no final root tag below v${LINE}.0; set PREV"
    fi
fi
[[ "$PREV" =~ $FINAL_RE ]] || die "PREV '$PREV' is not a final version"
git rev-parse --verify --quiet "refs/tags/${PREV}^{commit}" >/dev/null || die "tag $PREV does not exist locally; run git fetch --tags origin"
info "PREV=$PREV"
# A burned version has tags but no published Release; the notes must not start there.
if [[ "$AUTO_PREV" == 1 ]]; then
    draft="$(gh release view "$PREV" --repo "$REPO" --json isDraft --jq .isDraft 2>/dev/null)" || draft=""
    if [[ "$draft" != false ]]; then
        info "WARNING: PREV $PREV has no published GitHub Release; if $PREV is burned, set PREV to the last published version"
    fi
fi

# --- FSC and Go -------------------------------------------------------------

FSC_VERSION="$(GOWORK=off go list -mod=readonly -m -f '{{.Version}}' "$FSC_PATH")" ||
    die "go list -m $FSC_PATH failed"
[[ -n "$FSC_VERSION" ]] || die "the root go.mod does not require $FSC_PATH"
GO_VERSION="$(GOWORK=off go list -mod=readonly -m -f '{{.GoVersion}}')" || die "go list -m failed"
[[ -n "$GO_VERSION" ]] || die "the root go.mod has no go directive"
FSC_SUPPORT=""
fsc_rc=0
release_fsc_check "$FSC_VERSION" || fsc_rc=$?
case $fsc_rc in
    0) ;;
    1) FSC_SUPPORT="WARNING: FSC supports only $RELEASE_FSC_SUPPORTED; line ${LINE} gets no FSC fixes" ;;
    *) info "WARNING: cannot check whether FSC supports $FSC_VERSION" ;;
esac
FSC_COMMIT=""
if [[ "$FSC_VERSION" =~ [.-][0-9]{14}-([0-9a-f]{12})$ ]]; then
    FSC_COMMIT="${BASH_REMATCH[1]}"
fi

# --- commits ----------------------------------------------------------------

for s in "${SECTIONS[@]}"; do : >"$TMP/${s%%|*}"; done
: >"$TMP/seen"

# skip_subject reports whether a commit is a release commit (D, L, C or R) or a revert of one.
skip_subject() {
    local subject="$1" inner
    if [[ "$subject" =~ $RELEASE_SUBJECT_RE ]]; then
        return 0
    fi
    if [[ "$subject" == 'Revert "'*'"' ]]; then
        inner="${subject#Revert \"}"
        inner="${inner%\"}"
        [[ "$inner" =~ $RELEASE_SUBJECT_RE ]] && return 0
    fi

    return 1
}

# section_of prints the SECTIONS key of a PR title.
section_of() {
    local title="$1" s rest pat pats
    if [[ "$title" =~ $BREAKING_TITLE_RE ]]; then
        echo breaking
        return
    fi
    for s in "${SECTIONS[@]}"; do
        rest="${s#*|}"
        read -r -a pats <<<"${rest#*|}" || true
        for pat in ${pats[@]+"${pats[@]}"}; do
            # shellcheck disable=SC2053 # pat is a shell pattern
            if [[ "$title" == $pat ]]; then
                echo "${s%%|*}"
                return
            fi
        done
    done
    echo other
}

# compat_paragraph prints the first paragraph of the "Compatibility" section of the Markdown on
# stdin as one line, or nothing when there is no such section or it is empty.
compat_paragraph() {
    awk '
        { sub(/\r$/, "") }
        st == 0 { if (tolower($0) ~ /^#+[ \t]+compatibility[ \t]*$/) st = 1; next }
        st == 1 { if ($0 ~ /^#/) exit; if ($0 ~ /[^ \t]/) { out = $0; st = 2 } next }
        st == 2 { if ($0 !~ /[^ \t]/ || $0 ~ /^#/) exit; out = out " " $0 }
        END { gsub(/[ \t]+/, " ", out); sub(/^ /, "", out); sub(/ $/, "", out); print out }
    '
}

git log --format='%H %s' "${PREV}..HEAD" >"$TMP/commits" || die "git log ${PREV}..HEAD failed"
while IFS= read -r line; do
    sha="${line%% *}"
    subject="${line#* }"
    [[ "$subject" != "$line" ]] || subject=""
    if skip_subject "$subject"; then
        continue
    fi
    pulls="$(gh api "repos/${REPO}/commits/${sha}/pulls")" || die "gh api commits/${sha}/pulls failed"
    pr="$(jq -r --arg b "$BRANCH" '[.[] | select(.merged_at != null and (.base.ref == "main" or .base.ref == $b)) | .number] | sort | .[0] // empty' <<<"$pulls")" ||
        die "cannot parse the PRs of commit $sha"
    if [[ -z "$pr" ]]; then
        echo "- ${subject}" >>"$TMP/other"
        continue
    fi
    [[ "$pr" =~ ^[0-9]+$ ]] || die "commit $sha: bad PR number '$pr'"
    if grep -qx -- "$pr" "$TMP/seen"; then
        continue
    fi
    echo "$pr" >>"$TMP/seen"
    view="$(gh pr view "$pr" --repo "$REPO" --json title,author,url,labels,body)" || die "gh pr view $pr failed"
    title="$(jq -r '.title // empty' <<<"$view")" || die "cannot parse PR #$pr"
    author="$(jq -r '.author.login // empty' <<<"$view")" || die "cannot parse PR #$pr"
    url="$(jq -r '.url // empty' <<<"$view")" || die "cannot parse PR #$pr"
    [[ -n "$title" && -n "$author" && -n "$url" ]] || die "PR #$pr lacks a title, author or URL"
    title="${title#\[${BRANCH}\] }"
    section="$(section_of "$title")"
    # The label marks a break that the title does not.
    if [[ "$section" != breaking ]] &&
        [[ "$(jq -r --arg l "$RELEASE_BREAKING_LABEL" 'any(.labels[]?; .name == $l)' <<<"$view")" == true ]]; then
        section=breaking
    fi
    echo "- ${title} ([#${pr}](${url})) @${author}" >>"$TMP/$section"
    # The first paragraph of the Compatibility section of the PR body, so that the releaser need not read the bodies.
    compat="$(jq -r '.body // ""' <<<"$view" | compat_paragraph)" || die "cannot read the body of PR #$pr"
    if [[ -n "$compat" ]]; then
        echo "  - Compatibility: ${compat}" >>"$TMP/$section"
    fi
done <"$TMP/commits"

# --- API changes ------------------------------------------------------------

env -u MODULES -u TAGS BASE="$PREV" HEAD=HEAD FORMAT=json bash "$SCRIPTS_DIR/api-report.sh" >"$TMP/api.json" ||
    die "api-report.sh BASE=$PREV failed"
jq -e 'type == "array"' "$TMP/api.json" >/dev/null 2>&1 || die "api-report.sh did not print a JSON array"

# API changes per module lists the incompatible changes; Breaking changes only counts them.
n_incompatible="$(jq '[.[] | select(.kind == "incompatible" and (.filtered | not))] | length' "$TMP/api.json")" ||
    die "cannot parse the api-report.sh output"
if [[ "$n_incompatible" != 0 ]]; then
    echo "- apidiff reports incompatible API changes: ${n_incompatible}. See [API changes per module](#api-changes-per-module)." >"$TMP/api-breaking"
    cat "$TMP/breaking" >>"$TMP/api-breaking"
    mv "$TMP/api-breaking" "$TMP/breaking"
fi

ROOT_MODULE="$(GOWORK=off go list -mod=readonly -m -f '{{.Path}}')" || die "go list -m failed"

# shellcheck disable=SC2016 # jq program, not shell expansion
# With $compact, a module lists counts per package instead of every change.
MODULE_JQ='
def changes($n): if $n == 1 then "1 change" else "\($n) changes" end;
def counts($xs): changes($xs | length) + ". Count per package:\n\n| Package | Changes |\n|---|---|\n"
  + ($xs | group_by(.package) | map({p: .[0].package, n: length}) | sort_by(-.n, .p)
     | map("| `\(.p)` | \(.n) |") | join("\n"));
def lines($xs): if $compact then counts($xs) else $xs | sort_by(.package) | map("- `\(.package)`: \(.message)") | join("\n") end;
[.[] | select(.module == $m)] as $c
| ($c | map(select(.filtered | not))) as $u
| ($u | map(select(.kind == "incompatible"))) as $i
| ($u | map(select(.kind == "compatible"))) as $k
| ($c | map(select(.filtered))) as $f
| [
    (if any($u[]; .kind == "new-module") then "New module." else empty end),
    ($u[] | select(.kind == "path-changed") | "**MODULE PATH CHANGED**: \(.message | ltrimstr("MODULE PATH CHANGED: "))"),
    ($u[] | select(.kind == "apidiff-failed") | "**apidiff failed**: the API changes of this module are unknown. \(.message | split("\n")[0])"),
    (if ($i | length) > 0 then "#### Incompatible\n\n" + lines($i) else empty end),
    (if ($k | length) > 0 then "#### Compatible\n\n" + lines($k) else empty end),
    (if ($f | length) == 0 then empty
     elif $compact then changes($f | length) + " in mocks and test helpers."
     else "<details>\n<summary>Mocks and test helpers</summary>\n\n" + lines($f) + "\n\n</details>" end)
  ]
| join("\n\n")'

# An apidiff-failed record means that the notes cannot list the API changes of that module.
failed="$(jq -r '[.[] | select(.kind == "apidiff-failed" and (.filtered | not)) | .module] | unique | .[]' "$TMP/api.json")" ||
    die "cannot parse the api-report.sh output"
for m in $failed; do
    info "WARNING: apidiff failed for $m; its API changes are not in the notes"
done

{ echo "$ROOT_MODULE"; jq -r '.[].module' "$TMP/api.json"; } | sort -u >"$TMP/modules"

# api_section prints the API changes per module; $1 is true for counts per package.
api_section() {
    local compact="$1" m body
    printf '## API changes per module\n\n'
    if [[ "$compact" == true ]]; then
        # shellcheck disable=SC2016 # Markdown backticks, not a command substitution
        printf 'The full report: `make api-report BASE=%s HEAD=%s`.\n\n' "$PREV" "$VERSION"
    fi
    while IFS= read -r m; do
        [[ -n "$m" ]] || continue
        echo "### ${m}"
        echo
        body="$(jq -r --arg m "$m" --argjson compact "$compact" "$MODULE_JQ" "$TMP/api.json")" ||
            die "cannot parse the api-report.sh output"
        if [[ -n "$body" ]]; then
            echo "$body"
            echo
        fi
    done <"$TMP/modules"
}

# --- note -------------------------------------------------------------------

# section prints a "## title" section with the entries of file, or nothing when it is empty.
section() {
    local title="$1" file="$2"
    [[ -s "$file" ]] || return 0
    printf '## %s\n\n' "$title"
    cat "$file"
    echo
}

{
    echo "# ${VERSION}"
    echo
    echo "FSC: ${FSC_VERSION}"
    if [[ -n "$FSC_SUPPORT" ]]; then
        echo "${FSC_SUPPORT}"
    fi
    if [[ -n "$FSC_COMMIT" ]]; then
        echo "FSC commit: ${FSC_COMMIT} (TODO: reason)"
    fi
    echo "Go: ${GO_VERSION}"
    echo
    for s in "${SECTIONS[@]}"; do
        rest="${s#*|}"
        section "${rest%%|*}" "$TMP/${s%%|*}"
    done
} >"$TMP/head"

# size prints the number of bytes of file $1.
size() {
    local n
    n="$(wc -c <"$1")" || die "cannot read $1"
    echo "${n//[[:space:]]/}"
}

# release.yml uploads the note as the GitHub Release body, which has a size cap. Above
# COMPACT_BYTES, the note lists counts per package, which leaves room for the releaser's edits.
COMPACT_BYTES=100000
api_section false >"$TMP/api" || die "cannot write the API changes"
cat "$TMP/head" "$TMP/api" >"$TMP/note"
if (($(size "$TMP/note") > COMPACT_BYTES)); then
    info "the note is over $COMPACT_BYTES bytes, too close to the $RELEASE_NOTES_MAX_BYTES of a GitHub Release body; it lists the API changes as counts per package"
    api_section true >"$TMP/api" || die "cannot write the API changes"
    cat "$TMP/head" "$TMP/api" >"$TMP/note"
fi
n="$(size "$TMP/note")"
if ((n > RELEASE_NOTES_MAX_BYTES)); then
    info "WARNING: the note has $n bytes, over the $RELEASE_NOTES_MAX_BYTES of a GitHub Release body; shorten it, or make release refuses it"
fi

if [[ "$DRY" == 1 ]]; then
    echo "=== ${NOTES} ==="
    cat "$TMP/note"
    info "DRY=1: wrote nothing"
    exit 0
fi

mkdir -p "$(dirname "$NOTES")" || die "cannot create $(dirname "$NOTES")"
cp "$TMP/note" "$NOTES" || die "cannot write $NOTES"
info "wrote $NOTES"
