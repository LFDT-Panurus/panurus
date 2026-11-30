#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Reports the backports of line LINE. A merged main PR labelled backport/release-M.N is
# backported when origin/release-M.N contains its squash commit, or names it in a
# "(cherry picked from commit <sha>)" line. It prints one line per item:
#   OK      the PR is backported;
#   NOT OK  the PR is not backported, or an open PR into release-M.N waits, with the fix;
#   ERROR   a git or gh query failed.
# It changes nothing on origin or GitHub, and no local branch, tag or file. It fetches
# release-M.N into origin/release-M.N.
#
# Usage: LINE=M.N ci/scripts/backport-status.sh
#
# Exit codes: 0 when every labelled PR is backported and no PR into release-M.N is open,
# 1 when one is not or a query failed, 2 on a usage error.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

export GH_REPO=$RELEASE_REPO

usage() {
    echo "backport-status.sh: usage error: $1" >&2
    echo "backport-status.sh: usage: LINE=M.N ci/scripts/backport-status.sh" >&2
    exit 2
}

[[ $# -eq 0 ]] || usage "backport-status.sh takes no arguments; set LINE in the environment"
LINE=${LINE-}
[[ $LINE =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || usage "LINE must match M.N without leading zeros, got '$LINE'"
BRANCH=release-$LINE
LABEL=${RELEASE_BACKPORT_LABEL_PREFIX}$BRANCH

for t in git gh jq; do
    command -v "$t" >/dev/null 2>&1 || {
        echo "ERROR   required tool $t is not on PATH"
        exit 1
    }
done
top=$(git rev-parse --show-toplevel 2>/dev/null) || usage "not inside a git repository"
cd "$top"
ERR=$(mktemp "${TMPDIR:-/tmp}/backport-status.XXXXXX")
trap 'rm -f "$ERR"' EXIT

FAILED=0
ok() { printf 'OK      %s\n' "$1"; }
notok() {
    printf 'NOT OK  %s\n' "$1"
    FAILED=1
}
fail() {
    printf 'ERROR   %s: %s\n' "$1" "$(head -n 1 "$ERR" 2>/dev/null)"
    FAILED=1
}
short() { printf '%s' "${1:0:12}"; }

echo "backport-status.sh: line $LINE, branch $BRANCH, label $LABEL"
echo
url=$(git remote get-url origin 2>/dev/null) || url=""
if [[ $url =~ $RELEASE_ORIGIN_RE ]]; then
    ok "origin is $RELEASE_REPO"
else
    notok "origin is '${url:-none}', not $RELEASE_REPO; the report reads origin"
fi
if ! heads=$(git ls-remote --heads origin "refs/heads/$BRANCH" 2>"$ERR"); then
    fail "git ls-remote origin failed"
    exit 1
fi
if [[ -z $heads ]]; then
    notok "origin has no $BRANCH; cut it (release-guide.md, section 3)"
    exit 1
fi
git fetch -q --no-tags origin "+refs/heads/$BRANCH:refs/remotes/origin/$BRANCH" 2>"$ERR" || {
    fail "git fetch origin $BRANCH failed"
    exit 1
}
if ! picked=$(git log --format=%B "origin/$BRANCH" 2>"$ERR"); then
    fail "git log origin/$BRANCH failed"
    exit 1
fi
picked=$(sed -n 's/^(cherry picked from commit \([0-9a-f]\{40\}\))$/\1/p' <<<"$picked" | sort -u)

echo
echo "Merged main PRs labelled $LABEL:"
if prs=$(gh pr list --base main --state merged --label "$LABEL" --json number,title,mergeCommit --limit 1000 2>"$ERR"); then
    n=0
    while IFS=$'\x1f' read -r num sha title; do
        [[ -n $num ]] || continue
        n=$((n + 1))
        if [[ ! $sha =~ ^[0-9a-f]{40}$ ]]; then
            notok "#$num $title: no squash commit; check the PR"
        elif grep -qxF "$sha" <<<"$picked"; then
            ok "#$num $title: cherry-picked from $(short "$sha")"
        elif git merge-base --is-ancestor "$sha" "origin/$BRANCH" 2>/dev/null; then
            ok "#$num $title: $(short "$sha") is on $BRANCH"
        else
            notok "#$num $title: $(short "$sha") is not on $BRANCH; open a PR into $BRANCH with git cherry-pick -x $sha, or remove the label"
        fi
    done < <(jq -r '.[] | [(.number | tostring), (.mergeCommit.oid // ""), (.title | gsub("[\n\u001f]"; " "))] | join("\u001f")' <<<"$prs")
    [[ $n -gt 0 ]] || ok "no merged PR is labelled $LABEL"
else
    fail "gh pr list of the PRs labelled $LABEL failed"
fi

echo
echo "Open PRs into $BRANCH:"
if open=$(gh pr list --base "$BRANCH" --state open --json number,title,url --limit 1000 2>"$ERR"); then
    n=0
    while IFS=$'\x1f' read -r num title purl; do
        [[ -n $num ]] || continue
        n=$((n + 1))
        notok "#$num $title is open: $purl; merge or close it"
    done < <(jq -r '.[] | [(.number | tostring), (.title | gsub("[\n\u001f]"; " ")), .url] | join("\u001f")' <<<"$open")
    [[ $n -gt 0 ]] || ok "no open PR into $BRANCH"
else
    fail "gh pr list of the open PRs into $BRANCH failed"
fi

exit "$FAILED"
