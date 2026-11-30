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

REPO="LFDT-Panurus/panurus"
FSC_PATH="github.com/hyperledger-labs/fabric-smart-client"
# The VERSION expression of release.sh (release-scripts.md, 1.1): no leading zeros, K >= 1.
VERSION_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.([1-9][0-9]*))?$'
FINAL_RE='^v[0-9]+\.[0-9]+\.[0-9]+$'
V_RE='v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?'
BREAKING_TITLE_RE='^[A-Za-z]+(\([^)]*\))?!: '
RELEASE_SUBJECT_RE="^(chore\\(release\\): ${V_RE}(: bump library requires|: restore replaces)?|docs\\(release\\): ${V_RE} notes)\$"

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

if [[ -z "$PREV" ]]; then
    if [[ "$IS_PATCH" == 1 ]]; then
        PREV="$(git describe --tags --abbrev=0 --match "v${LINE}.*" --exclude "v${LINE}.*-*" HEAD 2>/dev/null)" ||
            die "no v${LINE}.* tag below HEAD; set PREV"
    else
        # The highest final root tag below vM.N.0 by semver.
        PREV="$(git tag -l 'v*' | grep -E "$FINAL_RE" | sed 's/^v//' |
            awk -F. -v M="$MAJOR" -v N="$MINOR" '($1 < M) || ($1 == M && $2 < N)' |
            sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)" || true
        [[ -n "$PREV" ]] || die "no final root tag below v${LINE}.0; set PREV"
        PREV="v${PREV}"
    fi
fi
[[ "$PREV" =~ $FINAL_RE ]] || die "PREV '$PREV' is not a final version"
git rev-parse --verify --quiet "refs/tags/${PREV}^{commit}" >/dev/null || die "tag $PREV does not exist locally; run git fetch --tags origin"
info "PREV=$PREV"

# --- FSC and Go -------------------------------------------------------------

FSC_VERSION="$(GOWORK=off go list -mod=readonly -m -f '{{.Version}}' "$FSC_PATH")" ||
    die "go list -m $FSC_PATH failed"
[[ -n "$FSC_VERSION" ]] || die "the root go.mod does not require $FSC_PATH"
GO_VERSION="$(GOWORK=off go list -mod=readonly -m -f '{{.GoVersion}}')" || die "go list -m failed"
[[ -n "$GO_VERSION" ]] || die "the root go.mod has no go directive"
FSC_COMMIT=""
if [[ "$FSC_VERSION" =~ [.-][0-9]{14}-([0-9a-f]{12})$ ]]; then
    FSC_COMMIT="${BASH_REMATCH[1]}"
fi

# --- commits ----------------------------------------------------------------

sections="breaking features fixes performance docs cibuild deps other"
for s in $sections; do : >"$TMP/$s"; done
: >"$TMP/seen"

# skip_subject reports whether a commit is a release commit, a notes commit or a revert of one.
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

# section_of prints the section of a PR title.
section_of() {
    local title="$1"
    if [[ "$title" =~ $BREAKING_TITLE_RE ]]; then
        echo breaking
        return
    fi
    case "$title" in
        feat:* | feat\(*) echo features ;;
        fix:* | fix\(*) echo fixes ;;
        perf:* | perf\(*) echo performance ;;
        docs:* | docs\(*) echo docs ;;
        ci:* | ci\(* | build:* | build\(*) echo cibuild ;;
        chore\(deps\)* | Bump*) echo deps ;;
        *) echo other ;;
    esac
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
    view="$(gh pr view "$pr" --repo "$REPO" --json title,author,url)" || die "gh pr view $pr failed"
    title="$(jq -r '.title // empty' <<<"$view")" || die "cannot parse PR #$pr"
    author="$(jq -r '.author.login // empty' <<<"$view")" || die "cannot parse PR #$pr"
    url="$(jq -r '.url // empty' <<<"$view")" || die "cannot parse PR #$pr"
    [[ -n "$title" && -n "$author" && -n "$url" ]] || die "PR #$pr lacks a title, author or URL"
    title="${title#\[${BRANCH}\] }"
    section="$(section_of "$title")"
    echo "- ${title} ([#${pr}](${url})) @${author}" >>"$TMP/$section"
done <"$TMP/commits"

# --- API changes ------------------------------------------------------------

env -u MODULES -u TAGS BASE="$PREV" HEAD=HEAD FORMAT=json bash "$SCRIPTS_DIR/api-report.sh" >"$TMP/api.json" ||
    die "api-report.sh BASE=$PREV failed"
jq -e 'type == "array"' "$TMP/api.json" >/dev/null 2>&1 || die "api-report.sh did not print a JSON array"

jq -r '.[] | select(.kind == "incompatible" and (.filtered | not)) | "- `\(.package)`: \(.message)"' "$TMP/api.json" >"$TMP/api-breaking" ||
    die "cannot parse the api-report.sh output"
cat "$TMP/breaking" >>"$TMP/api-breaking"
mv "$TMP/api-breaking" "$TMP/breaking"

ROOT_MODULE="$(GOWORK=off go list -mod=readonly -m -f '{{.Path}}')" || die "go list -m failed"

# shellcheck disable=SC2016 # jq program, not shell expansion
MODULE_JQ='
def lines($xs): $xs | sort_by(.package) | map("- `\(.package)`: \(.message)") | join("\n");
[.[] | select(.module == $m)] as $c
| ($c | map(select(.filtered | not))) as $u
| ($u | map(select(.kind == "incompatible"))) as $i
| ($u | map(select(.kind == "compatible"))) as $k
| ($c | map(select(.filtered))) as $f
| [
    (if any($u[]; .kind == "new-module") then "New module." else empty end),
    ($u[] | select(.kind == "path-changed") | "**MODULE PATH CHANGED**: \(.message)"),
    (if ($i | length) > 0 then "#### Incompatible\n\n" + lines($i) else empty end),
    (if ($k | length) > 0 then "#### Compatible\n\n" + lines($k) else empty end),
    (if ($f | length) > 0 then "<details>\n<summary>Mocks and test helpers</summary>\n\n" + lines($f) + "\n\n</details>" else empty end)
  ]
| join("\n\n")'

{
    { echo "$ROOT_MODULE"; jq -r '.[].module' "$TMP/api.json"; } | sort -u >"$TMP/modules"
    while IFS= read -r m; do
        [[ -n "$m" ]] || continue
        echo "### ${m}"
        echo
        body="$(jq -r --arg m "$m" "$MODULE_JQ" "$TMP/api.json")" || die "cannot parse the api-report.sh output"
        if [[ -n "$body" ]]; then
            echo "$body"
            echo
        fi
    done <"$TMP/modules"
} >"$TMP/api"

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
    if [[ -n "$FSC_COMMIT" ]]; then
        echo "FSC commit: ${FSC_COMMIT} (TODO: reason)"
    fi
    echo "Go: ${GO_VERSION}"
    echo
    section "Breaking changes" "$TMP/breaking"
    section "Features" "$TMP/features"
    section "Fixes" "$TMP/fixes"
    section "Performance" "$TMP/performance"
    section "Docs" "$TMP/docs"
    section "CI/Build" "$TMP/cibuild"
    section "Dependencies" "$TMP/deps"
    section "Other" "$TMP/other"
    printf '## API changes per module\n\n'
    cat "$TMP/api"
} >"$TMP/note"

if [[ "$DRY" == 1 ]]; then
    echo "=== ${NOTES} ==="
    cat "$TMP/note"
    info "DRY=1: wrote nothing"
    exit 0
fi

mkdir -p "$(dirname "$NOTES")" || die "cannot create $(dirname "$NOTES")"
cp "$TMP/note" "$NOTES" || die "cannot write $NOTES"
info "wrote $NOTES"
