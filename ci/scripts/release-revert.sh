#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Prepares the revert of the merged release commits of VERSION (release-guide.md, section 7).
# It finds on origin/release-M.N the commits D, L (if present), C and R of VERSION by the
# subjects that release.sh gives them, creates the local branch revert-VERSION from
# origin/release-M.N, and reverts R, C, L and D in that order with git revert -s. It prints
# the commands that push the branch and open the revert PR. It never pushes. With DRY=1 it
# prints the commits and changes nothing.
#
# Usage: VERSION=vM.N.P[-rc.K] [DRY=1] ci/scripts/release-revert.sh
#
# Exit codes: 0 on success, 1 on a refusal or a failed command, 2 on a usage error.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

usage() {
    echo "release-revert.sh: usage error: $1" >&2
    echo "release-revert.sh: usage: VERSION=vM.N.P[-rc.K] [DRY=1] ci/scripts/release-revert.sh" >&2
    exit 2
}
die() {
    echo "release-revert.sh: $1" >&2
    exit 1
}
say() { echo "release-revert.sh: $1"; }

[[ $# -eq 0 ]] || usage "release-revert.sh takes no arguments; set VERSION and DRY in the environment"
DRY=${DRY-}
[[ -z $DRY || $DRY == 1 ]] || usage "DRY must be 1 or unset, got '$DRY'"
VERSION=${VERSION-}
[[ $VERSION =~ $RELEASE_VERSION_RE ]] || usage "VERSION must match vM.N.P or vM.N.0-rc.K without leading zeros, got '$VERSION'"
MAJ=${BASH_REMATCH[1]} MIN=${BASH_REMATCH[2]} PAT=${BASH_REMATCH[3]} RCK=${BASH_REMATCH[5]}
[[ -z $RCK || $PAT == 0 ]] || usage "an RC is vM.N.0-rc.K, got $VERSION"
LINE=$MAJ.$MIN
BRANCH=release-$LINE
REVERT=revert-$VERSION
MILESTONE=v$MAJ.$MIN.$PAT
TITLE="[$BRANCH] revert: chore(release): $VERSION"

command -v git >/dev/null 2>&1 || die "required tool git is not on PATH"
top=$(git rev-parse --show-toplevel 2>/dev/null) || usage "not inside a git repository"
cd "$top"

url=$(git remote get-url origin 2>/dev/null) || url=""
[[ $url =~ $RELEASE_ORIGIN_RE ]] || die "origin is '${url:-none}', not $RELEASE_REPO"
[[ -z $(git status --porcelain) ]] || die "the working tree is not clean; commit or remove the changes first"
! git rev-parse -q --verify "refs/heads/$REVERT" >/dev/null || die "the branch $REVERT exists; delete it with git branch -D $REVERT first"
refs=$(git ls-remote --heads --tags origin) || die "git ls-remote origin failed"
[[ -n $(awk -v r="refs/heads/$BRANCH" '$2 == r' <<<"$refs") ]] || die "origin has no $BRANCH"
tags=$(awk -v v="$VERSION" '$2 ~ /^refs\/tags\// { n = $2; sub(/\^\{\}$/, "", n); t = n; sub(/.*\//, "", t)
    if (t == v) print substr(n, 11) }' <<<"$refs" | sort -u | tr '\n' ' ')
[[ -z $tags ]] || die "origin has the tags ${tags% } of $VERSION; a tagged version is not reverted: release a next version (release-guide.md, section 7)"
git fetch -q --no-tags origin "+refs/heads/$BRANCH:refs/remotes/origin/$BRANCH" || die "git fetch origin $BRANCH failed"

# find_commit sets the variable $1 to the commit on origin/$BRANCH with subject $2 that no later
# commit reverts. It dies when $3 is "required" and there is none.
find_commit() {
    release_current_commit "origin/$BRANCH" "$2" || die "git log origin/$BRANCH failed"
    if [[ -z $CUR && $3 == required ]]; then
        if [[ -n $NEWEST ]]; then
            die "commit $1 '$2' on origin/$BRANCH is already reverted"
        fi
        die "no commit $1 '$2' on origin/$BRANCH; is the release PR of $VERSION merged?"
    fi
    printf -v "$1" '%s' "$CUR"
}
find_commit D "docs(release): $VERSION notes" required
find_commit L "chore(release): $VERSION: bump library requires" optional
find_commit C "chore(release): $VERSION" required
find_commit R "chore(release): $VERSION: restore replaces" required

# The commits are reverted newest first: R, C, L, D. release.sh commits them in the order D, L, C, R.
order=(R C)
[[ -z $L ]] || order+=(L)
order+=(D)
newer=""
for x in "${order[@]}"; do
    if [[ -n $newer ]]; then
        git merge-base --is-ancestor "${!x}" "${!newer}" || die "commit $x is not older than commit $newer on origin/$BRANCH"
    fi
    newer=$x
done

say "$VERSION, line $LINE: the commits to revert on origin/$BRANCH, newest first:"
shas=()
for x in "${order[@]}"; do
    shas+=("${!x}")
    say "  $x ${!x} $(git log -1 --format=%s "${!x}")"
done

if [[ $DRY == 1 ]]; then
    say "DRY=1: next: create $REVERT from origin/$BRANCH and run git revert -s --no-edit ${shas[*]}"
    exit 0
fi

git switch -q --no-track -c "$REVERT" "origin/$BRANCH" || die "git switch -c $REVERT origin/$BRANCH failed"
if ! git revert -s --no-edit "${shas[@]}"; then
    die "git revert failed on $REVERT; resolve the conflict and run git revert --continue, or run git revert --abort, git switch - and git branch -D $REVERT"
fi
say "$REVERT reverts $VERSION; it is not pushed. Next:"
say "  git push -u origin $REVERT"
say "  gh pr create --repo $RELEASE_REPO --base $BRANCH --head $REVERT --title '$TITLE' --body 'Reverts the release commits of $VERSION.' --assignee @me --label $RELEASE_LABEL --milestone $MILESTONE --project $RELEASE_PROJECT"
say "After the merge, make release-status VERSION=$VERSION reports the reverted state."
