#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Reports the state of the release of VERSION, as docs/development/release-scripts.md,
# section 2.1, specifies. It prints one line per item:
#   OK      the item is as the release needs it;
#   NOT OK  the item blocks the release, with the fix;
#   INFO    a fact;
#   ERROR   a git, gh or go query failed.
# The last two lines give the state of release-scripts.md section 1.6 and the next action.
# It changes nothing on origin or GitHub, and no local branch, tag or file. It fetches
# release-M.N into origin/release-M.N, and the tag and PR refs into FETCH_HEAD.
#
# Usage: VERSION=vM.N.P[-rc.K] ci/scripts/release-status.sh
#
# Exit codes: 0 when the report is complete, 1 when a query failed, 2 on a usage error.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

readonly ROOT=$RELEASE_ROOT
readonly REPO=$RELEASE_REPO
export GH_REPO=$REPO
readonly SEMVER_RE=$RELEASE_VERSION_RE

usage() {
    echo "release-status.sh: usage error: $1" >&2
    echo "release-status.sh: usage: VERSION=vM.N.P[-rc.K] ci/scripts/release-status.sh" >&2
    exit 2
}

[[ $# -eq 0 ]] || usage "release-status.sh takes no arguments; set VERSION in the environment"
VERSION=${VERSION-}
[[ $VERSION =~ $SEMVER_RE ]] || usage "VERSION must match vM.N.P or vM.N.0-rc.K without leading zeros, got '$VERSION'"
MAJ=${BASH_REMATCH[1]} MIN=${BASH_REMATCH[2]} PAT=${BASH_REMATCH[3]} RCK=${BASH_REMATCH[5]}
[[ -z $RCK || $PAT == 0 ]] || usage "an RC is vM.N.0-rc.K, got $VERSION"
IS_RC=0
[[ -z $RCK ]] || IS_RC=1
LINE=$MAJ.$MIN
BRANCH=release-$LINE
MILESTONE=v$MAJ.$MIN.$PAT
RELEASE_PROXY=${RELEASE_PROXY:-https://proxy.golang.org}
RELEASE_SUMDB=${RELEASE_SUMDB:-sum.golang.org}
[[ $RELEASE_PROXY == https://proxy.golang.org ]] ||
    echo "release-status.sh: WARNING: RELEASE_PROXY is '$RELEASE_PROXY', not https://proxy.golang.org; only the script tests set it" >&2

for t in git go jq gh; do
    command -v "$t" >/dev/null 2>&1 || {
        echo "release-status.sh: required tool $t is not on PATH" >&2
        echo "STATE   unknown: a query failed"
        echo "NEXT    install $t, then rerun make release-status VERSION=$VERSION"
        exit 1
    }
done
top=$(git rev-parse --show-toplevel 2>/dev/null) || usage "not inside a git repository"
cd "$top"
WORK=$(mktemp -d "${TMPDIR:-/tmp}/release-status.XXXXXX")
# Module cache files are read-only; rm -rf needs them writable.
trap 'chmod -R u+w "$WORK" 2>/dev/null; rm -rf "$WORK"' EXIT

FAILED=0
ok() { printf 'OK      %s\n' "$1"; }
notok() { printf 'NOT OK  %s\n' "$1"; }
info() { printf 'INFO    %s\n' "$1"; }
fail() {
    printf 'ERROR   %s: %s\n' "$1" "$(head -n 1 "$WORK/err" 2>/dev/null)"
    FAILED=1
}
# unknown ends the report when a failed query leaves the state unknown.
unknown() {
    echo
    echo "STATE   unknown: a query failed"
    echo "NEXT    fix the ERROR above, then rerun make release-status VERSION=$VERSION"
    exit 1
}

modpath() { release_modpath "$1" "$MAJ"; }
tagname() { if [[ $1 == . ]]; then printf '%s' "$VERSION"; else printf '%s/%s' "$1" "$VERSION"; fi; }

# semkey prints a sort key of a version; keys compare as strings in semver order (as in release.sh).
semkey() {
    [[ $1 =~ $SEMVER_RE ]] || return 1
    local f=1 k=0
    if [[ -n ${BASH_REMATCH[4]} ]]; then f=0 k=${BASH_REMATCH[5]}; fi
    printf '%09d.%09d.%09d.%d.%09d' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}" "$f" "$k"
}

# load_modules reads GO_MODULES from the Makefile at commit $1 into MODS.
load_modules() {
    local mk
    mk=$(git show "$1:Makefile" 2>"$WORK/err") || return 1
    if ! release_parse_go_modules "$mk"; then
        case $RELEASE_ERR in
        none) echo "no GO_MODULES := line" ;;
        many) echo "more than one GO_MODULES := line" ;;
        duplicate*) echo "duplicate GO_MODULES entry '${RELEASE_ERR#duplicate }'" ;;
        *) echo "invalid GO_MODULES entry '${RELEASE_ERR#invalid }'" ;;
        esac >"$WORK/err"
        return 1
    fi
    MODS=("${RELEASE_MODULES[@]}")
}

current_commit() { release_current_commit "$@"; }

# lc and pub run the go command in the environments of release.sh: lc resolves Panurus
# modules from the bare clone $1, pub only from RELEASE_PROXY. GOENV=off ignores go env -w.
lc() {
    local clone=$1
    shift
    env GOENV=off GOWORK=off GOFLAGS= GOTOOLCHAIN=local GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$clone.insteadOf" \
        GIT_CONFIG_VALUE_0="https://$ROOT" GIT_ALLOW_PROTOCOL=file:https GOPROXY="$RELEASE_PROXY" \
        GONOPROXY="$ROOT" GONOSUMDB="$ROOT" GOSUMDB="$RELEASE_SUMDB" GOMODCACHE="$WORK/cache-c" "$@"
}
pub() {
    env GOENV=off GOWORK=off GOFLAGS= GOTOOLCHAIN=local GOPROXY="$RELEASE_PROXY" GOSUMDB="$RELEASE_SUMDB" \
        GOMODCACHE="$WORK/cache-p" "$@"
}

body_sha() { tr -d '\r' <<<"$PR_BODY" | sed -n "s/^$1: \\([0-9a-f]\\{40\\}\\)\$/\\1/p" | sed -n 1p; }
short() { printf '%s' "${1:0:12}"; }

# ---------------------------------------------------------------- the line

echo "release-status.sh: $VERSION, line $LINE, branch $BRANCH"
echo
echo "Line $LINE:"
url=$(git remote get-url origin 2>/dev/null) || url=""
if [[ $url =~ $RELEASE_ORIGIN_RE ]]; then
    ok "origin is $REPO"
else
    notok "origin is '${url:-none}', not $REPO; the report reads origin"
fi
refs=$(git ls-remote --heads --tags origin 2>"$WORK/err") || {
    fail "git ls-remote origin failed"
    unknown
}
ORIGIN_TAGS=$(awk '$2 ~ /^refs\/tags\// { n = $2; sub(/^refs\/tags\//, "", n)
    if (n ~ /\^\{\}$/) { sub(/\^\{\}$/, "", n); peeled[n] = $1 } else { plain[n] = $1 } }
    END { for (n in plain) print ((n in peeled) ? peeled[n] : plain[n]), n }' <<<"$refs")
origin_tag_commit() { awk -v n="$1" '$2 == n { print $1 }' <<<"$ORIGIN_TAGS"; }
BASE=$(awk -v r="refs/heads/$BRANCH" '$2 == r { print $1 }' <<<"$refs")
RELHEAD=$(awk -v r="refs/heads/rel/$VERSION" '$2 == r { print $1 }' <<<"$refs")
if [[ -n $BASE ]]; then
    git fetch -q --no-tags origin "+refs/heads/$BRANCH:refs/remotes/origin/$BRANCH" 2>"$WORK/err" || {
        fail "git fetch origin $BRANCH failed"
        unknown
    }
    ok "origin has $BRANCH at $(short "$BASE")"
    # release.sh sets GOTOOLCHAIN from the go line of the root go.mod.
    goline=$(git show "origin/$BRANCH:go.mod" 2>/dev/null | awk '!f && $1 == "go" { print $2; f = 1 }')
    if [[ $goline =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        ok "the go line of go.mod on $BRANCH is $goline"
    else
        notok "the go line '$goline' of go.mod on $BRANCH needs three parts, such as 1.27.3, for GOTOOLCHAIN"
    fi
else
    notok "origin has no $BRANCH; cut it (release-guide.md, section 3)"
fi

# The highest used version of the line and the next ones, as check_version of release.sh.
best="" hi=""
for n in $(awk '{ print $2 }' <<<"$ORIGIN_TAGS"); do
    v=${n##*/}
    [[ $v =~ ^v$MAJ\.$MIN\.[0-9]+(-rc\.[0-9]+)?$ ]] || continue
    k=$(semkey "$v") || continue
    if [[ $k > $best ]]; then best=$k hi=$v; fi
done
if [[ -z $hi ]]; then
    NEXTV="v$LINE.0-rc.1 v$LINE.0"
elif [[ $hi =~ ^v[0-9]+\.[0-9]+\.([0-9]+)-rc\.([0-9]+)$ ]]; then
    NEXTV="v$LINE.${BASH_REMATCH[1]}-rc.$((BASH_REMATCH[2] + 1)) v$LINE.${BASH_REMATCH[1]}"
else
    NEXTV="v$LINE.$((${hi##*.} + 1))"
fi
info "highest used version of line $LINE on origin: ${hi:-none}; next: $NEXTV"

# ---------------------------------------------------------------- checks on main

echo
echo "Checks on main:"
for wf in "$RELEASE_FUZZ_WORKFLOW" "$RELEASE_CODEQL_WORKFLOW"; do
    if ! wr=$(gh run list --workflow "$wf" --branch main --limit 1 --json status,conclusion,url 2>"$WORK/err"); then
        fail "gh run list --workflow $wf failed"
        continue
    fi
    wst=$(jq -r '.[0].status // ""' <<<"$wr") wc=$(jq -r '.[0].conclusion // ""' <<<"$wr") wurl=$(jq -r '.[0].url // ""' <<<"$wr")
    if [[ -z $wst ]]; then
        info "no $wf run on main"
    elif [[ $wst != completed ]]; then
        info "the latest $wf run on main is $wst: $wurl"
    elif [[ $wc == success ]]; then
        ok "the latest $wf run on main succeeded: $wurl"
    else
        notok "the latest $wf run on main concluded $wc: $wurl"
    fi
done

# ---------------------------------------------------------------- the release PR

echo
echo "Release PR:"
if [[ -n $RELHEAD ]]; then info "rel/$VERSION is on origin at $(short "$RELHEAD")"; fi
PR="" PR_STATE="" PR_OK=1 REVERTED=0
if out=$(gh pr list --base "$BRANCH" --head "rel/$VERSION" --state all \
    --json number,title,state,headRefOid,body --limit 1000 2>"$WORK/err"); then
    PR=$(jq -c --arg t "chore(release): $VERSION" '[.[] | select(.title == $t)] | sort_by(.number) | last // empty' <<<"$out")
else
    fail "gh pr list of release PRs failed"
fi
if [[ -z $PR ]]; then
    info "no release PR 'chore(release): $VERSION' into $BRANCH"
else
    PR_NUM=$(jq -r .number <<<"$PR") PR_BODY=$(jq -r '.body // ""' <<<"$PR")
    PR_STATE=$(jq -r .state <<<"$PR") PR_HEAD=$(jq -r .headRefOid <<<"$PR")
    info "release PR #$PR_NUM is $PR_STATE: https://github.com/$REPO/pull/$PR_NUM"
    bd=$(body_sha D) bc=$(body_sha C) br=$(body_sha R)
    if [[ $PR_STATE == OPEN || $PR_STATE == MERGED ]]; then
        if ! git fetch -q --no-tags origin "refs/pull/$PR_NUM/head" 2>"$WORK/err"; then
            fail "git fetch origin refs/pull/$PR_NUM/head failed"
            PR_OK=0
        elif [[ -z $br || $(git rev-parse FETCH_HEAD) != "$br" ]]; then
            notok "the head of PR #$PR_NUM is not the R line of its body"
            PR_OK=0
        else
            ok "the head of PR #$PR_NUM is the R line of its body"
        fi
    fi
    if [[ $PR_STATE == OPEN ]]; then
        if [[ -n $bd && -n $BASE && $(git rev-parse -q --verify "$bd^" 2>/dev/null) == "$BASE" ]]; then
            ok "the base of PR #$PR_NUM (the parent of D) is origin/$BRANCH"
        else
            notok "the base of PR #$PR_NUM (the parent of D) is not origin/$BRANCH"
            PR_OK=0
        fi
    elif [[ $PR_STATE == MERGED && -n $BASE ]]; then
        current_commit "origin/$BRANCH" "chore(release): $VERSION" || fail "git log origin/$BRANCH failed"
        if [[ -n $NEWEST && $CUR != "$NEWEST" ]]; then
            REVERTED=1
            info "$VERSION is reverted on $BRANCH"
        else
            mc=$CUR
            current_commit "origin/$BRANCH" "chore(release): $VERSION: restore replaces" || fail "git log origin/$BRANCH failed"
            mr=$CUR
            for name in C R; do
                if [[ $name == C ]]; then merged=$mc reviewed=$bc; else merged=$mr reviewed=$br; fi
                if [[ -z $reviewed || -z $merged ]]; then
                    notok "no merged $name on origin/$BRANCH, or no $name line in the PR body"
                    PR_OK=0
                elif [[ $(git rev-parse -q --verify "$merged^{tree}") == "$(git rev-parse -q --verify "$reviewed^{tree}" 2>/dev/null)" ]]; then
                    ok "the merged $name $(short "$merged") has the tree of the reviewed $name"
                else
                    notok "the merged $name $(short "$merged") has another tree than the reviewed $name; revert the release (release-guide.md, section 7)"
                    PR_OK=0
                fi
            done
        fi
    fi
fi

# ---------------------------------------------------------------- the tag set

echo
echo "Tags:"
names=$(awk -v v="$VERSION" '{ t = $2; sub(/.*\//, "", t) } t == v { print $2 }' <<<"$ORIGIN_TAGS")
ROOTC=$(origin_tag_commit "$VERSION")
src=HEAD
[[ -z $BASE ]] || src=$BASE
if [[ -n $ROOTC ]]; then
    git fetch -q --no-tags origin "refs/tags/$VERSION" 2>"$WORK/err" || {
        fail "git fetch origin refs/tags/$VERSION failed"
        unknown
    }
    src=$ROOTC
fi
load_modules "$src" || {
    fail "GO_MODULES of the Makefile at $src"
    unknown
}
WHOLE=1 tagset=" " stale=""
for d in "${MODS[@]}"; do
    t=$(tagname "$d")
    tagset="$tagset$t "
    o=$(origin_tag_commit "$t")
    l=$(git rev-parse -q --verify "refs/tags/$t^{commit}" 2>/dev/null || true)
    [[ -n $o && $o == "$ROOTC" ]] || WHOLE=0
    if [[ -n $o && -n $l && $o != "$l" ]]; then
        notok "tag $t: local at $(short "$l"), origin at $(short "$o"); run git tag -d $t && git fetch --tags origin"
    elif [[ -n $o ]]; then
        ok "tag $t: on origin at $(short "$o")"
    elif [[ -n $l ]]; then
        notok "tag $t: local at $(short "$l"), not on origin"
        stale="$stale $t"
    else
        info "tag $t: not on origin"
    fi
done
[[ -z $stale ]] || notok "local tags not on origin block the tag push; run git tag -d$stale"
for n in $names; do
    [[ $tagset == *" $n "* ]] && continue
    notok "tag $n on origin is outside the tag set of GO_MODULES"
    WHOLE=0
done
if [[ -z $names ]]; then
    WHOLE=0
    info "no $VERSION tag on origin"
elif [[ $WHOLE == 1 ]]; then
    ok "the whole tag set is on origin on $(short "$ROOTC")"
else
    notok "some $VERSION tags are on origin, but not the whole tag set on one commit; $VERSION is burned (release-guide.md, section 7)"
fi

# ---------------------------------------------------------------- proxy, Release and release.yml

# The proxy is queried only once origin has the whole tag set: before the tag push it can
# cache 'not found' for up to 30 minutes.
BURNED=0 REL=none DRAFT_OK=1 RUN_FAILED=0
if [[ $WHOLE == 1 ]]; then
    echo
    echo "Proxy $RELEASE_PROXY:"
    clone=$WORK/clone-c.git
    if ! { git init -q --bare "$clone" && git push -q "$clone" "$ROOTC:refs/heads/main"; } 2>"$WORK/err"; then
        fail "cannot create a bare clone of $ROOTC"
    else
        for d in "${MODS[@]}"; do git -C "$clone" tag "$(tagname "$d")" "$ROOTC"; done
        for d in "${MODS[@]}"; do
            p=$(modpath "$d")
            if ! j=$(cd "$WORK" && lc "$clone" go mod download -json "$p@$VERSION" 2>"$WORK/err"); then
                echo "$j" >"$WORK/err"
                fail "go mod download $p@$VERSION from a clone of $(short "$ROOTC") failed"
                continue
            fi
            exp=$(jq -r '(.Sum // "") + " " + (.GoModSum // "")' <<<"$j")
            if out=$(cd "$WORK" && pub go mod download -json "$p@$VERSION" 2>"$WORK/err"); then
                got=$(jq -r '(.Sum // "") + " " + (.GoModSum // "")' <<<"$out")
                if [[ $got == "$exp" ]]; then
                    ok "the proxy serves $p@$VERSION with the hashes of $(short "$ROOTC")"
                else
                    notok "the proxy serves $p@$VERSION with hashes '$got', $(short "$ROOTC") gives '$exp'; $VERSION is burned (release-guide.md, section 7)"
                    BURNED=1
                fi
            elif grep -qF 'SECURITY ERROR' <<<"$out$(cat "$WORK/err")"; then
                notok "SECURITY ERROR for $p@$VERSION; $VERSION is burned (release-guide.md, section 7)"
                BURNED=1
            else
                info "the proxy does not serve $p@$VERSION yet"
            fi
        done
    fi

    echo
    echo "GitHub Release:"
    if rel=$(gh release view "$VERSION" --json isDraft,isPrerelease,url,assets 2>"$WORK/err"); then
        REL=published
        [[ $(jq -r .isDraft <<<"$rel") != true ]] || REL=draft
        info "$REL Release: $(jq -r .url <<<"$rel")"
        pre=$(jq -r .isPrerelease <<<"$rel")
        want=false
        [[ $IS_RC == 0 ]] || want=true
        if [[ $pre == "$want" ]]; then
            ok "the pre-release flag is $pre"
        else
            notok "the pre-release flag is $pre, want $want; run gh release edit $VERSION --prerelease=$want"
        fi
        if jq -e '[.assets[]?.name] | index("checksums.txt")' <<<"$rel" >/dev/null; then
            ok "$(jq -r '.assets | length' <<<"$rel") assets, checksums.txt among them (their hashes are not checked)"
        else
            notok "the Release has no checksums.txt asset"
            [[ $REL != draft ]] || DRAFT_OK=0
        fi
    elif grep -qi 'not found' "$WORK/err"; then
        info "no GitHub Release for $VERSION"
    else
        fail "gh release view $VERSION failed"
    fi

    echo
    echo "release.yml:"
    if runs=$(gh run list --workflow release.yml --branch main --json databaseId,status,conclusion,displayTitle,url \
        --limit 100 2>"$WORK/err"); then
        run=$(jq -c --arg t "release $VERSION" '[.[] | select(.displayTitle == $t)] | sort_by(.databaseId) | last // empty' <<<"$runs")
        if [[ -z $run ]]; then
            info "no release.yml run titled 'release $VERSION'"
        else
            rid=$(jq -r .databaseId <<<"$run") rst=$(jq -r .status <<<"$run")
            rc=$(jq -r '.conclusion // ""' <<<"$run") rurl=$(jq -r '.url // ""' <<<"$run")
            if [[ $rst != completed ]]; then
                info "release.yml run $rid is $rst: $rurl"
            elif [[ $rc == success ]]; then
                ok "release.yml run $rid succeeded: $rurl"
            else
                notok "release.yml run $rid concluded $rc: $rurl"
                RUN_FAILED=1
            fi
        fi
    else
        fail "gh run list --workflow release.yml failed"
    fi
fi

# ---------------------------------------------------------------- the state (section 1.6)

if [[ -n $names ]]; then
    if [[ $WHOLE == 0 ]]; then
        STATE="Some $VERSION tags on origin, but not the whole tag set on one commit"
    elif [[ $REL == none ]]; then
        STATE="The whole tag set on origin, no GitHub Release"
    elif [[ $REL == draft ]]; then
        STATE="Draft Release exists"
    else
        STATE="Release published"
    fi
elif [[ $PR_STATE == MERGED && $REVERTED == 1 ]]; then
    STATE="Release PR merged, $VERSION reverted"
elif [[ $PR_STATE == MERGED ]]; then
    STATE="Release PR merged, no tags"
elif [[ $PR_STATE == OPEN && $PR_OK == 1 ]]; then
    STATE="Release PR open, base and head unchanged"
elif [[ $PR_STATE == OPEN ]]; then
    STATE="Release PR open, base or head changed"
else
    STATE="No release PR, or it was closed unmerged"
fi
[[ $FAILED == 0 ]] || unknown

echo
echo "Next step:"
MS=""
if ms=$(gh api "repos/$REPO/milestones?state=all&per_page=100" --jq '.[] | .title + " " + .state' 2>"$WORK/err"); then
    MS=$(awk -v t="$MILESTONE" '$1 == t { print $2; exit }' <<<"$ms")
else
    fail "gh api repos/$REPO/milestones failed"
    unknown
fi
NOTES=docs/releases/$VERSION.md
burned_next="$VERSION is burned: release one of $NEXTV instead, with new notes (release-guide.md, section 7)"
case $STATE in
"No release PR"* | *reverted)
    nexts=()
    case " $NEXTV " in
    *" $VERSION "*) ok "$VERSION is a next version of line $LINE" ;;
    *)
        notok "$VERSION is not a next version of line $LINE; use one of: $NEXTV"
        nexts+=("use VERSION=one of $NEXTV")
        ;;
    esac
    [[ -n $BASE ]] || nexts+=("cut $BRANCH (release-guide.md, section 3)")
    if titles=$(gh pr list --base "$BRANCH" --state open --json title --limit 1000 --jq '.[].title' 2>"$WORK/err"); then
        other=$(grep -E '^chore\(release\): ' <<<"$titles" | grep -vxF "chore(release): $VERSION" | sed -n 1p || true)
        if [[ -z $other ]]; then
            ok "no open release PR for another version into $BRANCH"
        else
            notok "an open release PR for another version exists: $other"
            nexts+=("merge or close the PR '$other'")
        fi
    else
        fail "gh pr list of open $BRANCH PRs failed"
        unknown
    fi
    if [[ $MS == open ]]; then
        ok "milestone $MILESTONE is open"
    else
        notok "milestone $MILESTONE is ${MS:-missing}; it must be open"
        nexts+=("create or reopen milestone $MILESTONE")
    fi
    cur=$(git symbolic-ref -q --short HEAD || true)
    st=$(git status --porcelain --untracked-files=all)
    if [[ -n $BASE && $cur == "$BRANCH" && $(git rev-parse HEAD) == "$BASE" && (-z $st || $st == "?? $NOTES") ]]; then
        ok "the checkout is $BRANCH at origin/$BRANCH, clean but for the notes"
    else
        notok "the checkout is '${cur:-detached HEAD}' at $(short "$(git rev-parse HEAD)"), not a clean $BRANCH at origin/$BRANCH"
        nexts+=("git fetch origin && git switch -C $BRANCH origin/$BRANCH, with no other change")
    fi
    if [[ -n $BASE ]] && git cat-file -e "origin/$BRANCH:$NOTES" 2>/dev/null; then
        notok "$NOTES is already on $BRANCH"
        nexts+=("revert the release (release-guide.md, section 7)")
    elif [[ -f $NOTES ]]; then
        ok "$NOTES is present"
    else
        notok "$NOTES is missing"
        nexts+=("make changelog VERSION=$VERSION, then edit $NOTES")
    fi
    nexts+=("make release VERSION=$VERSION")
    NEXT=${nexts[0]}
    for x in "${nexts[@]:1}"; do NEXT="$NEXT; then $x"; done
    ;;
"Release PR merged, no tags")
    if [[ $PR_OK == 1 ]]; then
        NEXT="make release VERSION=$VERSION: it pushes the tag set"
    else
        NEXT="make release-revert VERSION=$VERSION, then push and open the printed PR (release-guide.md, section 7)"
    fi
    if [[ -n $stale ]]; then NEXT="git tag -d$stale; then $NEXT"; fi
    ;;
"Release PR open, base and head unchanged")
    NEXT="a second maintainer approves PR #$PR_NUM; rebase-merge it, then make release VERSION=$VERSION"
    ;;
"Release PR open, base or head changed")
    NEXT="gh pr close $PR_NUM --delete-branch, then regenerate the notes and make release VERSION=$VERSION (release-guide.md, section 7)"
    ;;
"Some "*) NEXT=$burned_next ;;
"The whole tag set"*)
    if [[ $BURNED == 1 ]]; then
        NEXT=$burned_next
    elif [[ $RUN_FAILED == 1 ]]; then
        NEXT="fix release.yml on main if needed, then make release VERSION=$VERSION (release-guide.md, section 7)"
    else
        NEXT="make release VERSION=$VERSION: it checks the proxy, runs the smoke test and dispatches release.yml"
    fi
    ;;
"Draft Release exists")
    if [[ $BURNED == 1 ]]; then
        NEXT=$burned_next
    elif [[ $DRAFT_OK == 0 || $RUN_FAILED == 1 ]]; then
        NEXT="gh release delete $VERSION --yes, then make release VERSION=$VERSION (release-guide.md, section 7)"
    else
        NEXT="review and publish the draft Release (release-guide.md, section 4, step 6)"
    fi
    ;;
"Release published")
    NEXT="none: $VERSION is complete"
    if [[ $IS_RC == 0 ]]; then
        if [[ $MS == open ]]; then
            notok "milestone $MILESTONE is open; close it (release-guide.md, section 4, step 6)"
            NEXT="close milestone $MILESTONE and create v$LINE.$((PAT + 1)) (release-guide.md, section 4, step 6)"
        else
            ok "milestone $MILESTONE is ${MS:-missing}, not open"
        fi
    fi
    ;;
esac
if [[ $STATE != "No release PR"* && $STATE != *reverted && -f $NOTES ]] && ! git ls-files --error-unmatch -- "$NOTES" >/dev/null 2>&1 &&
    git cat-file -e "origin/$BRANCH:$NOTES" 2>/dev/null; then
    info "a local copy of $NOTES blocks git switch; delete it"
fi

echo
echo "STATE   $STATE"
echo "NEXT    $NEXT"
