#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Checks the prerequisites of docs/development/release-guide.md, section
# "Before you start", and prints one line per item:
#   OK      the item is met;
#   NOT OK  the item is not met, with the fix;
#   CHECK   the script cannot verify the item; check it by hand.
# The script is read-only: it changes nothing locally or on GitHub.
# Exit codes: 0 when no item is NOT OK, 1 otherwise, 2 on a usage error.

set -euo pipefail

readonly REPO="LFDT-Panurus/panurus"
readonly RULESETS=("Release branches" "Release-branch creation" "Tag creation" "Tag immutability")
readonly LABELS=("release" "breaking-change")

if [[ $# -gt 0 ]]; then
    echo "usage: $0" >&2
    exit 2
fi

FAILED=0
ok() { printf 'OK      %s\n' "$1"; }
notok() {
    printf 'NOT OK  %s: %s\n' "$1" "$2"
    FAILED=1
}
manual() { printf 'CHECK   %s\n' "$1"; }

top=$(git rev-parse --show-toplevel 2>/dev/null) || {
    echo "release-preflight.sh: not inside a git repository" >&2
    exit 2
}
cd "$top"
scripts=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

echo "Releaser's machine:"

missing=()
for t in git go jq gh apidiff govulncheck; do
    command -v "$t" >/dev/null 2>&1 || missing+=("$t")
done
if [[ ${#missing[@]} -eq 0 ]]; then
    ok "tools on PATH: git, go, jq, gh, apidiff, govulncheck"
else
    notok "tools on PATH" "missing ${missing[*]}; install git, go, jq and gh, then run make install-tools"
fi

have_gh=0
if ! command -v gh >/dev/null 2>&1; then
    notok "gh login" "gh is not on PATH"
elif ! st=$(gh auth status --hostname github.com 2>&1); then
    notok "gh login" "gh is not logged in to github.com; run gh auth login"
else
    have_gh=1
    ok "gh logged in to github.com"
    lacking=()
    for s in repo workflow project; do
        grep -qF "'$s'" <<<"$st" || lacking+=("$s")
    done
    if [[ ${#lacking[@]} -eq 0 ]]; then
        ok "gh scopes: repo, workflow, project"
    else
        scopes=$(
            IFS=,
            echo "${lacking[*]}"
        )
        notok "gh scopes" "missing ${lacking[*]}; run gh auth refresh -s $scopes"
    fi
fi

if [[ $have_gh == 1 ]]; then
    if role=$(gh api "repos/$REPO" --jq '.permissions | if .admin then "Admin" elif .maintain then "Maintain" else "none" end' 2>/dev/null); then
        if [[ $role == Admin || $role == Maintain ]]; then
            ok "repository role: $role"
        else
            notok "repository role" "you lack the Maintain or Admin role on $REPO"
        fi
    else
        notok "repository role" "gh api repos/$REPO failed"
    fi
fi

if url=$(git remote get-url origin 2>/dev/null); then
    if [[ $url =~ [:/]LFDT-Panurus/panurus(\.git)?$ ]]; then
        ok "origin is $REPO"
    else
        notok "origin" "origin is $url, not $REPO"
    fi
else
    notok "origin" "the repository has no remote origin"
fi

if command -v go >/dev/null 2>&1; then
    set_vars=()
    for name in GOFLAGS GOPRIVATE GONOPROXY GONOSUMDB GOINSECURE; do
        v=$(go env "$name" 2>/dev/null) || v="?"
        [[ -z $v ]] || set_vars+=("$name=$v")
    done
    if [[ ${#set_vars[@]} -eq 0 ]]; then
        ok "go env: GOFLAGS, GOPRIVATE, GONOPROXY, GONOSUMDB and GOINSECURE unset"
    else
        notok "go env" "set: ${set_vars[*]}; unset them in the shell and with go env -u"
    fi
fi

manual "a second maintainer is available to approve the release PR"

echo
echo "First-release setup:"

if out=$("$scripts/check-gomod.sh" 2>&1); then
    ok "make check-gomod passes"
else
    notok "make check-gomod" "it reports problems; run make check-gomod"
fi

# make -n prints the recipes of checks and its prerequisites without running them.
if make -n checks 2>/dev/null | grep -q 'check-gomod'; then
    ok "make checks runs check-gomod"
else
    notok "make checks" "it does not run check-gomod"
fi

if [[ $have_gh == 1 ]]; then
    if active=$(gh api "repos/$REPO/rulesets" --jq '.[] | select(.enforcement == "active") | .name' 2>/dev/null); then
        for rs in "${RULESETS[@]}"; do
            if grep -qxF "$rs" <<<"$active"; then
                ok "ruleset '$rs' is active (its rules are not checked)"
            else
                notok "ruleset '$rs'" "missing or not active (release-process.md, section 12.1)"
            fi
        done
    else
        notok "rulesets" "gh api repos/$REPO/rulesets failed"
    fi

    for l in "${LABELS[@]}"; do
        if gh api "repos/$REPO/labels/$l" --jq .name >/dev/null 2>&1; then
            ok "label '$l' exists"
        else
            notok "label '$l'" "missing; run gh label create $l"
        fi
    done

    if gh api "repos/$REPO/environments/release" --jq .name >/dev/null 2>&1; then
        ok "environment 'release' exists (its branch policy is not checked)"
    else
        notok "environment 'release'" "missing (release-process.md, section 12.2)"
    fi

    if del=$(gh api "repos/$REPO" --jq .delete_branch_on_merge 2>/dev/null) && [[ $del == true ]]; then
        ok "head branches are deleted after a merge"
    else
        notok "head branch deletion" "enable 'Automatically delete head branches' in the repository settings"
    fi
fi

manual "immutable releases are enabled (repository settings)"
manual "the retract blocks of release-process.md, section 8.5, are on main"
manual "the CI workflows of release-process.md, section 12.3, are on main"
manual "make release VERSION=<first version> DRY=1 reaches \"Phases 0 and 1 passed\""

echo
if [[ $FAILED == 0 ]]; then
    echo "All checked items are OK. Check the CHECK items by hand."
else
    echo "Some items are NOT OK. Fix them and rerun make release-preflight."
fi
exit "$FAILED"
