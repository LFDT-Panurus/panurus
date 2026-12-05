#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Releases VERSION of every Panurus module in Phases 0 to 4, as
# docs/development/release-scripts.md section 1 specifies. Rerun it after any stop:
# it detects the state and continues.
#
# Usage: VERSION=vM.N.P[-rc.K] [DRY=1] [YES=1] ci/scripts/release.sh
#
# Exit codes: 0 success or planned stop, 1 failed check or declined prompt, 2 usage error,
# 130 interrupt.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

readonly ROOT=$RELEASE_ROOT
readonly REPO=$RELEASE_REPO
# gh repo-scoped commands target REPO, whatever the git remotes are.
export GH_REPO=$REPO
readonly SEMVER_RE=$RELEASE_VERSION_RE
# POLL_INTERVAL: seconds between proxy polls. POLL_TIMEOUT: seconds to wait for the proxy
# to serve every module. DISPATCH_TIMEOUT: seconds to wait for a dispatched run to appear.
# The environment can override them; parse_inputs checks them.
POLL_INTERVAL=${POLL_INTERVAL:-30} POLL_TIMEOUT=${POLL_TIMEOUT:-2100} DISPATCH_TIMEOUT=${DISPATCH_TIMEOUT:-120}

PHASE=0
WORK=""
WORKTREES=()
CACHES=()
LOCAL_TAGS=()

# die prints each line of its message as an error of the current phase and exits 1.
die() {
    local line
    while IFS= read -r line; do
        echo "release.sh: phase $PHASE: $line" >&2
    done <<<"$*"
    exit 1
}

usage() {
    echo "release.sh: phase 0: usage error: $*" >&2
    echo "release.sh: phase 0: usage: VERSION=vM.N.P[-rc.K] [DRY=1] [YES=1] ci/scripts/release.sh" >&2
    exit 2
}

say() { echo "release.sh: $*"; }

# ask asks before a remote write. Any answer but y or yes, or end of input, exits 1.
ask() {
    say "$1 [y/N]"
    if [[ $YES == 1 ]]; then
        say "YES=1: yes"
        return 0
    fi
    local ans=""
    read -r ans || ans=""
    case $ans in
    y | yes) return 0 ;;
    esac
    die "declined: $1"
}

# rw runs a remote write. It refuses in DRY mode.
rw() {
    [[ $DRY != 1 ]] || die "internal error: remote write in DRY mode: $*"
    "$@"
}

cleanup() {
    local rc=$? x stale=0
    set +e
    for x in ${WORKTREES[@]+"${WORKTREES[@]}"}; do
        git worktree remove --force "$x" >/dev/null 2>&1 || stale=1
    done
    # Prune only after a failed removal: a prune also drops other stale worktrees of the repository.
    [[ $stale == 0 ]] || git worktree prune >/dev/null 2>&1
    # The local toolchain, outside any module, so that go clean never downloads a toolchain.
    for x in ${CACHES[@]+"${CACHES[@]}"}; do
        (cd "$WORK" && GOTOOLCHAIN=local GOMODCACHE="$x" go clean -modcache) >/dev/null 2>&1
    done
    for x in ${LOCAL_TAGS[@]+"${LOCAL_TAGS[@]}"}; do
        git tag -d "$x" >/dev/null 2>&1 && say "deleted local tag $x"
    done
    if [[ -n $WORK ]]; then
        # Module cache files are read-only; rm -rf needs them writable if go clean failed.
        chmod -R u+w "$WORK" >/dev/null 2>&1
        rm -rf "$WORK" || echo "release.sh: cannot remove $WORK; remove it by hand" >&2
    fi
    exit "$rc"
}

# newcache creates a throwaway GOMODCACHE and sets CACHE.
newcache() {
    CACHE=$(mktemp -d "$WORK/modcache.XXXXXX") || die "mktemp failed"
    CACHES+=("$CACHE")
}

# lc runs a command in the local-clone environment (section 1.1) of clone $1 with GOMODCACHE $2.
# The insteadOf rule makes the go command fetch Panurus modules from the file:// clone, not
# from GitHub. GIT_ALLOW_PROTOCOL permits that file:// fetch. GONOPROXY and GONOSUMDB cover
# only Panurus, so the proxy and sumdb still serve and check every other module. The
# throwaway GOMODCACHE keeps the clone's modules out of the user's cache.
lc() {
    local clone=$1 cache=$2
    shift 2
    env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$clone.insteadOf" GIT_CONFIG_VALUE_0="https://$ROOT" \
        GIT_ALLOW_PROTOCOL=file:https GOPROXY="$RELEASE_PROXY" GONOPROXY="$ROOT" GONOSUMDB="$ROOT" \
        GOMODCACHE="$cache" "$@"
}

# pub runs a command with only GOPROXY=$RELEASE_PROXY and GOMODCACHE $1.
pub() {
    local cache=$1
    shift
    env GOPROXY="$RELEASE_PROXY" GOMODCACHE="$cache" "$@"
}

modpath() { release_modpath "$1" "$MAJ"; }
tagname() { if [[ $1 == . ]]; then printf '%s' "$VERSION"; else printf '%s/%s' "$1" "$VERSION"; fi; }
is_tool() { release_is_tool "$1"; }
is_library() { release_is_library "$1"; }

# semkey prints a sort key of a version; keys compare as strings in semver order.
# git's version sort is not used: it ranks vM.N.0-rc.K above vM.N.0.
semkey() {
    [[ $1 =~ $SEMVER_RE ]] || return 1
    local f=1 k=0
    if [[ -n ${BASH_REMATCH[4]} ]]; then f=0 k=${BASH_REMATCH[5]}; fi
    printf '%09d.%09d.%09d.%d.%09d' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}" "$f" "$k"
}

# load_modules reads GO_MODULES from the Makefile at commit $1 into MODS.
load_modules() {
    local mk
    mk=$(git show "$1:Makefile" 2>/dev/null) || die "no Makefile at $1"
    if ! release_parse_go_modules "$mk"; then
        case $RELEASE_ERR in
        none) die "no GO_MODULES := line in the Makefile at $1" ;;
        many) die "more than one GO_MODULES := line in the Makefile at $1" ;;
        duplicate*) die "duplicate GO_MODULES entry '${RELEASE_ERR#duplicate }' in the Makefile at $1" ;;
        *) die "invalid GO_MODULES entry '${RELEASE_ERR#invalid }' in the Makefile at $1" ;;
        esac
    fi
    MODS=("${RELEASE_MODULES[@]}")
}

# panurus_requires sets REQS to the Panurus module paths that go.mod file $1 requires.
panurus_requires() {
    REQS=$(go mod edit -json "$1" | jq -r --arg r "$ROOT" \
        '.Require[]? | select(.Path == $r or (.Path | startswith($r + "/"))) | .Path') ||
        die "cannot read the requires of $1"
}

# bump_requires sets every Panurus require of go.mod file $1 to VERSION.
bump_requires() {
    local p
    panurus_requires "$1"
    for p in $REQS; do
        go mod edit -require="$p@$VERSION" "$1" || die "go mod edit -require $p@$VERSION failed in $1"
    done
}

# load_origin_tags sets ORIGIN_TAGS to "<commit> <tag>" lines of origin's tags.
load_origin_tags() {
    local out
    out=$(git ls-remote --tags origin) || die "git ls-remote --tags origin failed"
    ORIGIN_TAGS=$(awk '{ n = $2; sub(/^refs\/tags\//, "", n)
        if (n ~ /\^\{\}$/) { sub(/\^\{\}$/, "", n); peeled[n] = $1 } else { plain[n] = $1 } }
        END { for (n in plain) print ((n in peeled) ? peeled[n] : plain[n]), n }' <<<"$out")
}

origin_tag_commit() { awk -v n="$1" '$2 == n { print $1 }' <<<"$ORIGIN_TAGS"; }

# is_release_commit reports whether commit $1 is a release commit (D, L, C, R)
# or a revert of one.
is_release_commit() {
    local subj body sha
    subj=$(git log -1 --format=%s "$1") || die "cannot read commit $1"
    [[ $subj =~ $RELEASE_SUBJECT_RE ]] && return 0
    body=$(git log -1 --format=%B "$1") || die "cannot read commit $1"
    for sha in $(sed -n 's/.*This reverts commit \([0-9a-f]\{40\}\).*/\1/p' <<<"$body"); do
        subj=$(git log -1 --format=%s "$sha" 2>/dev/null) || continue
        [[ $subj =~ $RELEASE_SUBJECT_RE ]] && return 0
    done
    return 1
}

# current_commit runs release_current_commit; it dies when git log fails.
current_commit() { release_current_commit "$@" || die "git log $1 failed"; }

# ---------------------------------------------------------------- inputs

parse_inputs() {
    [[ $# -eq 0 ]] || usage "release.sh takes no arguments; set VERSION, DRY and YES in the environment"
    local f v
    for f in DRY YES; do
        v=${!f-}
        [[ -z $v || $v == 1 ]] || usage "$f must be 1 or unset, got '$v'"
    done
    DRY=${DRY-} YES=${YES-}
    VERSION=${VERSION-}
    for f in POLL_INTERVAL POLL_TIMEOUT DISPATCH_TIMEOUT; do
        [[ ${!f} =~ ^[1-9][0-9]*$ ]] || usage "$f must be a positive number of seconds, got '${!f}'"
    done
    [[ $VERSION =~ $SEMVER_RE ]] || usage "VERSION must match ^v[0-9]+\\.[0-9]+\\.[0-9]+(-rc\\.[0-9]+)?\$ without leading zeros, got '$VERSION'"
    MAJ=${BASH_REMATCH[1]} MIN=${BASH_REMATCH[2]} PAT=${BASH_REMATCH[3]} RCK=${BASH_REMATCH[5]}
    if [[ -n $RCK && $PAT != 0 ]]; then usage "an RC is vM.N.0-rc.K, got $VERSION"; fi
    IS_RC=0 IS_PATCH=0
    [[ -z $RCK ]] || IS_RC=1
    [[ $PAT == 0 ]] || IS_PATCH=1
    LINE=$MAJ.$MIN
    BRANCH=release-$LINE
    MILESTONE=v$MAJ.$MIN.$PAT
    RELEASE_PROXY=${RELEASE_PROXY:-https://proxy.golang.org}
    RELEASE_SUMDB=${RELEASE_SUMDB:-sum.golang.org}
    [[ $RELEASE_PROXY == https://proxy.golang.org ]] ||
        echo "release.sh: WARNING: RELEASE_PROXY is '$RELEASE_PROXY', not https://proxy.golang.org; only the script tests set it" >&2
    [[ $RELEASE_SUMDB == sum.golang.org ]] ||
        echo "release.sh: WARNING: RELEASE_SUMDB is '$RELEASE_SUMDB', not sum.golang.org; only the script tests set it" >&2
}

# pin_toolchain exports GOTOOLCHAIN=go<go line of the root go.mod at ref $1>.
pin_toolchain() {
    local goline
    goline=$(git show "$1:go.mod" | awk '!f && $1 == "go" { print $2; f = 1 }') ||
        die "cannot read go.mod on $1"
    [[ $goline =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
        die "the go line '$goline' of the root go.mod on $1 needs three parts, such as 1.27.3, for GOTOOLCHAIN"
    export GOTOOLCHAIN="go$goline"
}

# ---------------------------------------------------------------- phase 0, every run

every_run_checks() {
    PHASE=0
    local t st s name v url
    for t in git go jq gh; do
        command -v "$t" >/dev/null 2>&1 || die "required tool $t is not on PATH"
    done
    st=$(gh auth status --hostname github.com 2>&1) || die "gh is not logged in to github.com: $st"
    for s in repo workflow project; do
        grep -qF "'$s'" <<<"$st" || die "the gh token lacks the $s scope; run gh auth refresh -s $s"
    done
    top=$(git rev-parse --show-toplevel) || die "not inside a git repository"
    cd "$top" || die "cannot cd to $top"
    url=$(git remote get-url origin) || die "the repository has no remote origin"
    [[ $url =~ $RELEASE_ORIGIN_RE ]] ||
        die "origin is $url, not $REPO; release.sh pushes and reads tags on origin"
    git fetch -q --prune --tags origin || die "git fetch --prune --tags origin failed"
    [[ $DRY == 1 || -n $(git config --get user.signingkey) ]] ||
        die "git config user.signingkey is unset; release.sh signs the tags (release-guide.md, section 1)"
    for name in GOFLAGS GOPRIVATE GONOPROXY GONOSUMDB GOINSECURE; do
        v=$(go env "$name") || die "go env $name failed"
        [[ -z $v ]] || die "$name is set to '$v'; unset it in the environment and in go env -w"
    done
    git rev-parse -q --verify "origin/$BRANCH^{commit}" >/dev/null || die "origin has no branch $BRANCH"
    export GOWORK=off GOSUMDB="$RELEASE_SUMDB"
    pin_toolchain "origin/$BRANCH"
}

# ---------------------------------------------------------------- phase 0, fresh start

# check_version never asks the go command about VERSION: before the tag push, the proxy
# would cache 'not found' for up to 30 minutes. It reads origin's tags instead.
check_version() {
    local n v k best="" hi="" expected
    for n in $(awk '{ print $2 }' <<<"$ORIGIN_TAGS"); do
        v=${n##*/}
        [[ $v =~ ^v$MAJ\.$MIN\.[0-9]+(-rc\.[0-9]+)?$ ]] || continue
        k=$(semkey "$v") || continue
        if [[ $k > $best ]]; then best=$k hi=$v; fi
    done
    if [[ -z $hi ]]; then
        expected="v$LINE.0-rc.1 v$LINE.0"
    elif [[ $hi =~ ^v[0-9]+\.[0-9]+\.([0-9]+)-rc\.([0-9]+)$ ]]; then
        expected="v$LINE.${BASH_REMATCH[1]}-rc.$((BASH_REMATCH[2] + 1)) v$LINE.${BASH_REMATCH[1]}"
    else
        expected="v$LINE.$((${hi##*.} + 1))"
    fi
    case " $expected " in
    *" $VERSION "*) ;;
    *) die "$VERSION is not the next version of line $LINE (highest used: ${hi:-none}); expected one of: $expected" ;;
    esac
    HIGHEST=$hi
}

check_no_go_change_since_rc() {
    [[ $IS_RC == 0 && $IS_PATCH == 0 && $HIGHEST == *-rc.* ]] || return 0
    git rev-parse -q --verify "refs/tags/$HIGHEST^{commit}" >/dev/null || die "tag $HIGHEST is not in the local clone"
    local list c d bad="" spec=('*.go' go.mod go.sum '*/go.mod' '*/go.sum')
    for d in "${RELEASE_UNRELEASED_MODULES[@]}"; do spec+=(":(exclude)$d/"); done
    list=$(git log --format=%H "$HIGHEST..HEAD" -- "${spec[@]}") ||
        die "git log $HIGHEST..HEAD failed"
    for c in $list; do
        is_release_commit "$c" || bad="$bad $c"
    done
    [[ -z $bad ]] || die "Go code changed since $HIGHEST (commits:$bad); release v$LINE.0-rc.$((${HIGHEST##*.} + 1)) instead"
}

check_modules() {
    local tree mods f d found want got
    tree=$(git ls-tree -r --name-only HEAD) || die "git ls-tree HEAD failed"
    mods=$(grep -E '(^|/)go\.mod$' <<<"$tree" || true)
    for f in $mods; do
        d=$(dirname "$f")
        ! release_is_unreleased "$d" || continue
        found=0
        for want in "${MODS[@]}"; do [[ $want != "$d" ]] || found=1; done
        [[ $found == 1 ]] || die "$f is outside GO_MODULES of the Makefile"
    done
    for d in "${MODS[@]}"; do
        f=go.mod
        [[ $d == . ]] || f=$d/go.mod
        got=$(git show "HEAD:$f" 2>/dev/null | awk '!m && $1 == "module" { gsub(/"/, "", $2); print $2; m = 1 }') ||
            die "GO_MODULES lists $d, but HEAD has no $f"
        [[ $got == "$(modpath "$d")" ]] || die "$f declares module '$got', want $(modpath "$d")"
    done
}

check_gitattributes() {
    local f line attrs
    f=$(git ls-tree -r --name-only HEAD) || die "git ls-tree HEAD failed"
    f=$(grep -E '(^|/)\.gitattributes$' <<<"$f" || true)
    for line in $f; do
        attrs=$(git show "HEAD:$line") || die "cannot read $line"
        if grep -qE 'export-(ignore|subst)' <<<"$attrs"; then
            die "$line uses export-ignore or export-subst, which change the module zip hash"
        fi
    done
}

# check_goreleaser_config refuses before any write when release.yml on main cannot read the
# .goreleaser.yaml of HEAD (release-process.md, section 13.3).
check_goreleaser_config() {
    local want got
    want=$(git show origin/main:.github/workflows/release.yml 2>/dev/null |
        sed -n -E "s/^[[:space:]]*GORELEASER_CONFIG_VERSION:[[:space:]]*[\"']?([0-9]+)[\"']?[[:space:]]*(#.*)?\$/\1/p") ||
        die "origin/main has no .github/workflows/release.yml"
    [[ -n $want ]] || die "release.yml on origin/main sets no GORELEASER_CONFIG_VERSION"
    got=$(git show HEAD:.goreleaser.yaml 2>/dev/null |
        sed -n -E "s/^version:[[:space:]]*[\"']?([0-9]+)[\"']?[[:space:]]*(#.*)?\$/\1/p") ||
        die "HEAD has no .goreleaser.yaml"
    [[ $got == "$want" ]] ||
        die ".goreleaser.yaml of $BRANCH has version '${got:-none}', but release.yml on main needs version $want; backport the .goreleaser.yaml change to $BRANCH"
}

check_milestone() {
    local titles
    titles=$(gh api "repos/$REPO/milestones?state=open&per_page=100" --jq '.[].title') ||
        die "gh api repos/$REPO/milestones failed"
    grep -qxF "$MILESTONE" <<<"$titles" ||
        die "milestone $MILESTONE is missing or closed; create it with gh api repos/$REPO/milestones -f title=$MILESTONE"
}

# check_notes runs last, so that a dry run reports every other refusal first.
check_notes() {
    ! git cat-file -e "HEAD:docs/releases/$VERSION.md" 2>/dev/null ||
        die "docs/releases/$VERSION.md is already on $BRANCH"
    [[ -f docs/releases/$VERSION.md ]] ||
        die "docs/releases/$VERSION.md is missing; run make changelog VERSION=$VERSION and leave it uncommitted"
    local n
    n=$(wc -c <"docs/releases/$VERSION.md") || die "cannot read docs/releases/$VERSION.md"
    n=${n//[[:space:]]/}
    ((n <= RELEASE_NOTES_MAX_BYTES)) ||
        die "docs/releases/$VERSION.md has $n bytes; a GitHub Release body takes at most $RELEASE_NOTES_MAX_BYTES; shorten it"
}

# check_fsc_support warns when the root go.mod requires an FSC minor that FSC no longer supports.
# It does not refuse: a patch of an older line keeps its FSC minor.
check_fsc_support() {
    local fsc rc=0
    fsc=$(go list -mod=readonly -m -f '{{.Version}}' "$RELEASE_FSC_PATH") || die "go list -m $RELEASE_FSC_PATH failed"
    release_fsc_check "$fsc" || rc=$?
    case $rc in
    0) ;;
    1) echo "release.sh: WARNING: $BRANCH requires FSC $fsc, which FSC no longer supports (FSC supports $RELEASE_FSC_SUPPORTED); line $LINE gets no FSC fixes. Bump FSC on $BRANCH first, or accept this" >&2 ;;
    *) echo "release.sh: WARNING: cannot check whether FSC supports $fsc" >&2 ;;
    esac
}

fresh_start_checks() {
    PHASE=0
    local cur st head base titles t
    cur=$(git symbolic-ref -q --short HEAD || true)
    [[ $cur == "$BRANCH" ]] || die "the checkout is on '${cur:-detached HEAD}'; $VERSION is released from $BRANCH"
    st=$(git status --porcelain --untracked-files=all) || die "git status failed"
    [[ -z $st || $st == "?? docs/releases/$VERSION.md" ]] ||
        die "the working tree is not clean; only an uncommitted docs/releases/$VERSION.md may be present"
    head=$(git rev-parse HEAD) || die "git rev-parse HEAD failed"
    base=$(git rev-parse "origin/$BRANCH") || die "git rev-parse origin/$BRANCH failed"
    [[ $head == "$base" ]] || die "HEAD $head is not origin/$BRANCH $base; run git reset --hard origin/$BRANCH"
    load_modules HEAD
    check_modules
    check_version
    check_no_go_change_since_rc
    # --limit 1000: gh pr list returns only 30 PRs by default.
    titles=$(gh pr list --base "$BRANCH" --state open --json title --limit 1000 --jq '.[].title') ||
        die "gh pr list of open $BRANCH PRs failed"
    while IFS= read -r t; do
        if [[ $t == "chore(release): "* && $t != "chore(release): $VERSION" ]]; then
            die "an open release PR for another version exists: $t"
        fi
    done <<<"$titles"
    check_gitattributes
    check_goreleaser_config
    check_milestone
    check_fsc_support
    check_notes
}

# ---------------------------------------------------------------- phase 1

commit_all() { # dir subject
    git -C "$1" add -A && git -C "$1" commit -q -s --allow-empty -m "$2" || die "git commit '$2' failed"
}

phase1() {
    PHASE=1
    local wt=$WORK/wt base d f st reps r path line allowed="" clone j
    base=$(git rev-parse "origin/$BRANCH") || die "git rev-parse origin/$BRANCH failed"
    # Detached: the run creates no local branch, so it cannot clobber one.
    git worktree add -q --detach "$wt" "$base" || die "cannot create a worktree"
    WORKTREES+=("$wt")

    # D: the docs commit, with the release notes.
    mkdir -p "$wt/docs/releases" && cp "docs/releases/$VERSION.md" "$wt/docs/releases/" ||
        die "cannot copy docs/releases/$VERSION.md to the worktree"
    commit_all "$wt" "docs(release): $VERSION notes"
    D=$(git -C "$wt" rev-parse HEAD)

    # L: library submodules require their siblings at VERSION and keep their replaces.
    for d in "${MODS[@]}"; do
        is_library "$d" || continue
        bump_requires "$wt/$d/go.mod"
        (cd "$wt/$d" && go mod tidy && go build -o /dev/null ./...) || die "L: go mod tidy or go build failed in $d"
    done
    st=$(git -C "$wt" status --porcelain) || die "git status failed"
    L=""
    if [[ -n $st ]]; then
        commit_all "$wt" "chore(release): $VERSION: bump library requires"
        L=$(git -C "$wt" rev-parse HEAD)
    fi
    local lbase
    lbase=$(git -C "$wt" rev-parse HEAD)

    # C: tools drop every replace and require their siblings at VERSION, tidied against a clone of L.
    # C changes only cmd/* modules, and a module zip excludes nested modules,
    # so a clone of L gives the same library zips as C.
    clone=$WORK/clone-l.git
    git init -q --bare "$clone" && git -C "$wt" push -q "$clone" "$lbase:refs/heads/main" || die "cannot create the bare clone of L"
    for d in "${MODS[@]}"; do
        is_tool "$d" && continue
        git -C "$clone" tag "$(tagname "$d")" "$lbase" || die "cannot tag the bare clone"
    done
    newcache
    local mgc
    mgc=$(cd "$here" && pwd)/module-graph-check.sh || die "cannot find module-graph-check.sh"
    for d in "${MODS[@]}"; do
        is_tool "$d" || continue
        allowed="$allowed $d/go.mod $d/go.sum"
        f=$wt/$d/go.mod
        reps=$(go mod edit -json "$f" | jq -r '.Replace[]? | .Old.Path + (if .Old.Version then "@" + .Old.Version else "" end)') ||
            die "cannot read the replaces of $d/go.mod"
        for r in $reps; do
            go mod edit -dropreplace="$r" "$f" || die "go mod edit -dropreplace $r failed in $d"
        done
        bump_requires "$f"
        (cd "$wt/$d" && lc "$clone" "$CACHE" go mod tidy) || die "C: go mod tidy failed in $d"
    done
    st=$(git -C "$wt" status --porcelain --untracked-files=all) || die "git status failed"
    while IFS= read -r line; do
        [[ -n $line ]] || continue
        path=${line:3}
        case " $allowed " in
        *" $path "*) ;;
        *) die "C: $path changed; only cmd/*/go.mod and go.sum may change" ;;
        esac
    done <<<"$st"
    for d in "${MODS[@]}"; do
        is_tool "$d" || continue
        f=$wt/$d/go.mod
        j=$(go mod edit -json "$f") || die "cannot read $d/go.mod"
        [[ $(jq '.Replace // [] | length' <<<"$j") == 0 ]] || die "C: $d/go.mod still has a replace"
        [[ $(jq --arg r "$ROOT" --arg v "$VERSION" '[.Require[]? | select(.Path == $r or (.Path | startswith($r + "/")))
            | select(.Version != $v)] | length' <<<"$j") == 0 ]] || die "C: $d/go.mod has a Panurus require not at $VERSION"
        (cd "$wt/$d" && lc "$clone" "$CACHE" env GOFLAGS=-mod=readonly go build -o /dev/null ./... &&
            lc "$clone" "$CACHE" go mod verify) || die "C: go build -mod=readonly or go mod verify failed in $d"
        # go build loads only the needed modules. The tag must also resolve the full graph, as go list -m all
        # does in bom.yml. C has no replace, so a dependency that needs one makes this fail.
        lc "$clone" "$CACHE" "$mgc" "$wt/$d" || die "C: the module graph of $d does not resolve without replaces"
    done
    rm -rf "$clone"
    commit_all "$wt" "chore(release): $VERSION"
    C=$(git -C "$wt" rev-parse HEAD)

    # R: tools restore the replaces of L; requires stay at VERSION.
    for d in "${MODS[@]}"; do
        is_tool "$d" || continue
        git -C "$wt" show "$lbase:$d/go.mod" >"$WORK/l.mod" || die "cannot read $d/go.mod at L"
        reps=$(go mod edit -json "$WORK/l.mod" | jq -r '.Replace[]? |
            (.Old.Path + (if .Old.Version then "@" + .Old.Version else "" end)) + "=" +
            (.New.Path + (if .New.Version then "@" + .New.Version else "" end))') || die "cannot read the replaces of $d/go.mod at L"
        for r in $reps; do
            go mod edit -replace="$r" "$wt/$d/go.mod" || die "go mod edit -replace $r failed in $d"
        done
        (cd "$wt/$d" && go mod tidy && go build -o /dev/null ./...) || die "R: go mod tidy or go build failed in $d"
    done
    commit_all "$wt" "chore(release): $VERSION: restore replaces"
    R=$(git -C "$wt" rev-parse HEAD)

    # CI resolves the module graph of R with the proxy, where the siblings at VERSION exist only
    # after the tag push. go build loads only the needed modules, so check the full graph here.
    newcache
    (cd "$wt" && pub "$CACHE" "$mgc") ||
        die "R: the module graph does not resolve with $RELEASE_PROXY; give each module a local replace for every Panurus module in its graph (make gomod-requires-check)"

    if [[ $DRY == 1 ]]; then
        local c
        for c in $D $L $C $R; do
            say "DRY=1: commit $(git -C "$wt" log -1 --format=%s "$c")"
            git -C "$wt" --no-pager show --no-color --format='%H%n%n%B' "$c" || die "git show $c failed"
        done
    fi
}

# ---------------------------------------------------------------- phase 2

# pf prints a phase 2 error without exiting.
pf() { echo "release.sh: phase 2: $*" >&2; }

# set_pr_status sets the Status of the project item of the PR at URL $1 to RELEASE_PROJECT_STATUS.
# gh pr create --project adds the item but cannot set its Status. It returns 1 on failure.
set_pr_status() {
    local url=$1 owner=${REPO%%/*} projects pid pnum fields fid oid item
    projects=$(gh project list --owner "$owner" --format json) || { pf "gh project list failed"; return 1; }
    pid=$(jq -r --arg t "$RELEASE_PROJECT" '[.projects[] | select(.title == $t)][0].id // empty' <<<"$projects") || { pf "cannot parse the projects of $owner"; return 1; }
    pnum=$(jq -r --arg t "$RELEASE_PROJECT" '[.projects[] | select(.title == $t)][0].number // empty' <<<"$projects") || { pf "cannot parse the projects of $owner"; return 1; }
    [[ -n $pid && $pnum =~ ^[0-9]+$ ]] || { pf "project $RELEASE_PROJECT of $owner not found"; return 1; }
    fields=$(gh project field-list "$pnum" --owner "$owner" --format json) || { pf "gh project field-list failed"; return 1; }
    fid=$(jq -r '[.fields[] | select(.name == "Status")][0].id // empty' <<<"$fields") || { pf "cannot parse the fields of project $pnum"; return 1; }
    oid=$(jq -r --arg s "$RELEASE_PROJECT_STATUS" '[.fields[] | select(.name == "Status")][0].options[]? | select(.name == $s) | .id' <<<"$fields") ||
        { pf "cannot parse the fields of project $pnum"; return 1; }
    [[ -n $fid && -n $oid ]] || { pf "project $RELEASE_PROJECT has no Status '$RELEASE_PROJECT_STATUS'"; return 1; }
    item=$(rw gh project item-add "$pnum" --owner "$owner" --url "$url" --format json --jq .id) || { pf "gh project item-add failed"; return 1; }
    [[ -n $item ]] || { pf "gh project item-add printed no item id"; return 1; }
    rw gh project item-edit --id "$item" --project-id "$pid" --field-id "$fid" --single-select-option-id "$oid" >/dev/null ||
        { pf "gh project item-edit failed"; return 1; }
}

phase2() {
    PHASE=2
    local heads open body url
    heads=$(git ls-remote --heads origin "refs/heads/rel/$VERSION") || die "git ls-remote origin failed"
    if [[ -n $heads ]]; then
        open=$(gh pr list --head "rel/$VERSION" --state open --json number --limit 1000 --jq length) || die "gh pr list failed"
        [[ $open == 0 ]] || die "rel/$VERSION on origin has an open PR"
        ask "delete the branch rel/$VERSION on origin, which has no open PR"
        rw git push -q origin --delete "rel/$VERSION" || die "cannot delete rel/$VERSION on origin"
    fi
    ask "push rel/$VERSION to origin and open the PR 'chore(release): $VERSION' into $BRANCH"
    rw git push -q origin "$R:refs/heads/rel/$VERSION" || die "git push rel/$VERSION failed"
    body="Release $VERSION, built by ci/scripts/release.sh."$'\n\n'"D: $D"$'\n'
    [[ -z $L ]] || body="${body}L: $L"$'\n'
    body="${body}C: $C"$'\n'"R: $R"$'\n'
    url=$(rw gh pr create --base "$BRANCH" --head "rel/$VERSION" --title "chore(release): $VERSION" --body "$body" \
        --assignee @me --label "$RELEASE_LABEL" --milestone "$MILESTONE" --project "$RELEASE_PROJECT") || die "gh pr create failed"
    say "release PR: $url"
    set_pr_status "$url" || die "the release PR is open, but its Status is not $RELEASE_PROJECT_STATUS; set it by hand"
    say "release PR Status: $RELEASE_PROJECT_STATUS"
    say "get a second maintainer's approval, rebase-merge it, then rerun make release VERSION=$VERSION"
}

# ---------------------------------------------------------------- phase 3

# body_sha prints the SHA of line "$1: <sha>" of the release PR body.
body_sha() { tr -d '\r' <<<"$PR_BODY" | sed -n "s/^$1: \\([0-9a-f]\\{40\\}\\)\$/\\1/p" | sed -n 1p; }

phase3() {
    PHASE=3
    local rc rr head mc mr t1 t2 d t refs=() tags=""
    rc=$(body_sha C) rr=$(body_sha R)
    [[ -n $rc && -n $rr ]] || die "the body of PR #$PR_NUM lacks the C: and R: lines"
    git fetch -q origin "refs/pull/$PR_NUM/head" || die "git fetch origin refs/pull/$PR_NUM/head failed"
    head=$(git rev-parse FETCH_HEAD) || die "git rev-parse FETCH_HEAD failed"
    [[ $head == "$rr" ]] || die "refs/pull/$PR_NUM/head is $head, not the reviewed R $rr; revert the release (release-guide.md, section 7)"
    git merge-base --is-ancestor "$rc" "$rr" || die "the reviewed C $rc is not an ancestor of R $rr; revert the release (release-guide.md, section 7)"
    current_commit "origin/$BRANCH" "chore(release): $VERSION"
    mc=$CUR
    current_commit "origin/$BRANCH" "chore(release): $VERSION: restore replaces"
    mr=$CUR
    [[ -n $mc && -n $mr ]] || die "origin/$BRANCH has no current C and R of $VERSION"
    t1=$(git rev-parse "$mc^{tree}") && t2=$(git rev-parse "$rc^{tree}") || die "cannot read the trees of C"
    [[ $t1 == "$t2" ]] || die "the merged C $mc has another tree than the reviewed C $rc; revert the release (release-guide.md, section 7)"
    t1=$(git rev-parse "$mr^{tree}") && t2=$(git rev-parse "$rr^{tree}") || die "cannot read the trees of R"
    [[ $t1 == "$t2" ]] || die "the merged R $mr has another tree than the reviewed R $rr; revert the release (release-guide.md, section 7)"
    load_modules "$mc"
    load_origin_tags
    for d in "${MODS[@]}"; do
        t=$(tagname "$d")
        ! git rev-parse -q --verify "refs/tags/$t" >/dev/null || die "tag $t exists locally; delete it with git tag -d $t"
        [[ -z $(origin_tag_commit "$t") ]] || die "tag $t exists on origin"
        tags="$tags $t"
        refs+=("refs/tags/$t")
    done
    if [[ $DRY == 1 ]]; then
        say "DRY=1: the trees match and no tag exists; next: tag$tags on $mc, push the tags, poll the proxy, run the smoke test and Phase 4, which dispatches release.yml and bom.yml"
        exit 0
    fi
    for t in $tags; do
        git tag -s "$t" -m "$t" "$mc" || die "git tag -s $t failed; check user.signingkey and gpg.format"
        LOCAL_TAGS+=("$t")
    done
    say "tag set:$tags"
    say "commit C: $mc"
    say "origin: $(git remote get-url origin)"
    say "the tag push cannot be undone"
    ask "push the tag set to origin"
    rw git push -q --atomic origin "${refs[@]}" || die "the tag push failed; the local tags are deleted"
    LOCAL_TAGS=()
    phase3_verify "$mc"
    phase4
}

# phase3_verify polls the proxy for every module at VERSION, compares the hashes with
# those of a clone of C, and runs the smoke test.
phase3_verify() {
    PHASE=3
    local c=$1 clone d i p j out deadline wt pkgs pkg bin smoke expected=() pending
    load_modules "$c"
    clone=$WORK/clone-c.git
    git init -q --bare "$clone" && git push -q "$clone" "$c:refs/heads/main" || die "cannot create the bare clone of C"
    for d in "${MODS[@]}"; do
        git -C "$clone" tag "$(tagname "$d")" "$c" || die "cannot tag the bare clone"
    done
    newcache
    for d in "${MODS[@]}"; do
        p=$(modpath "$d")
        j=$(cd "$WORK" && lc "$clone" "$CACHE" go mod download -json "$p@$VERSION") ||
            die "go mod download $p@$VERSION from the clone failed: $j"
        expected+=("$(jq -r '(.Sum // "") + " " + (.GoModSum // "")' <<<"$j")")
    done
    rm -rf "$clone"
    newcache
    local pollcache=$CACHE
    deadline=$(($(date +%s) + POLL_TIMEOUT))
    while :; do
        pending=""
        i=0
        for d in "${MODS[@]}"; do
            p=$(modpath "$d")
            if out=$(cd "$WORK" && pub "$pollcache" go mod download -json "$p@$VERSION" 2>"$WORK/poll.err"); then
                j=$(jq -r '(.Sum // "") + " " + (.GoModSum // "")' <<<"$out")
                [[ $j == "${expected[$i]}" ]] ||
                    die "the proxy serves $p@$VERSION with hashes '$j', C gives '${expected[$i]}'; $VERSION is burned (release-guide.md, section 7)"
            elif grep -qF 'SECURITY ERROR' <<<"$out$(cat "$WORK/poll.err")"; then
                die "SECURITY ERROR for $p@$VERSION; $VERSION is burned (release-guide.md, section 7)"$'\n'"$out"
            else
                pending="$pending $p"
            fi
            i=$((i + 1))
        done
        [[ -n $pending ]] || break
        [[ $(date +%s) -lt $deadline ]] || die "timed out waiting for the proxy:$pending; rerun make release VERSION=$VERSION"
        say "waiting for the proxy:$pending"
        sleep "$POLL_INTERVAL"
    done
    say "the proxy serves every module at $VERSION with the hashes of C"

    wt=$WORK/wt-c
    git worktree add -q --detach "$wt" "$c" || die "cannot create a worktree at C"
    WORKTREES+=("$wt")
    smoke=$(mktemp -d "$WORK/smoke.XXXXXX") || die "mktemp failed"
    for d in "${MODS[@]}"; do
        is_tool "$d" || continue
        pkgs=$(cd "$wt/$d" && pub "$pollcache" go list -f '{{if eq .Name "main"}}{{.ImportPath}}{{end}}' ./... 2>"$WORK/list.err") ||
            die "smoke test: go list failed in $d:"$'\n'"$(cat "$WORK/list.err")"
        for pkg in $pkgs; do
            bin=$(mktemp -d "$WORK/gobin.XXXXXX") || die "mktemp failed"
            out=$(cd "$smoke" && pub "$pollcache" env GOBIN="$bin" go install "$pkg@$VERSION" 2>&1) ||
                die "smoke test: go install $pkg@$VERSION failed:"$'\n'"$out"
            say "smoke test: go install $pkg@$VERSION ok"
        done
    done
}

# ---------------------------------------------------------------- phase 4

# run_ids prints, as a JSON array, the databaseIds of the release.yml runs of VERSION that
# match the jq filter $1. Every run is on main; the title (run-name of release.yml) excludes
# dry runs and other versions. The other arguments go to gh run list.
run_ids() {
    local filter=$1 runs
    shift
    runs=$(gh run list --workflow release.yml --branch main "$@" --json databaseId,status,displayTitle) ||
        die "gh run list failed"
    jq -c --arg t "release $VERSION" "[.[] | select(.displayTitle == \$t and ($filter)) | .databaseId]" <<<"$runs" ||
        die "cannot parse gh run list output"
}

phase4() {
    PHASE=4
    local id before list deadline url
    # Every status but completed is active: queued, in_progress, requested, waiting and pending.
    list=$(run_ids '.status != "completed"') || exit 1
    id=$(jq -r 'first // empty' <<<"$list") || die "cannot parse gh run list output"
    if [[ -z $id ]]; then
        before=$(run_ids true --event workflow_dispatch) || exit 1
        ask "dispatch release.yml on main and bom.yml on $VERSION for $VERSION"
        rw gh workflow run release.yml --ref main -f "version=$VERSION" || die "gh workflow run release.yml failed"
        # The atomic push of the tag set sends no push event, so bom.yml does not run on its own.
        # Its BOMs are workflow artifacts, not release assets: a failure only warns.
        rw gh workflow run bom.yml --ref "$VERSION" ||
            echo "release.sh: phase $PHASE: warning: gh workflow run bom.yml failed; run it by hand: gh workflow run bom.yml --ref $VERSION" >&2
        deadline=$(($(date +%s) + DISPATCH_TIMEOUT))
        while [[ -z $id ]]; do
            [[ $(date +%s) -lt $deadline ]] || die "the dispatched release.yml run did not appear within $DISPATCH_TIMEOUT seconds"
            sleep 5
            list=$(run_ids true --event workflow_dispatch) || exit 1
            id=$(jq -r --argjson b "$before" '. - $b | max // empty' <<<"$list") || die "cannot parse gh run list output"
        done
    fi
    say "watching release.yml run $id"
    if ! gh run watch "$id" --exit-status; then
        url=$(gh run view "$id" --json url --jq .url 2>/dev/null || echo "run $id")
        die "release.yml failed: $url; delete the draft Release if one exists, then rerun"
    fi
    url=$(gh release view "$VERSION" --json url --jq .url) || die "cannot read the draft Release of $VERSION"
    say "draft Release: $url"
    publish_reminder
}

publish_reminder() {
    local ms=""
    [[ $IS_RC == 1 ]] || ms=", close milestone $MILESTONE, create v$LINE.$((PAT + 1))"
    say "review and publish the draft Release of $VERSION$ms, and post in $RELEASE_CHANNEL (release-guide.md, section 4)"
}

# ---------------------------------------------------------------- state detection (section 1.6)

fresh_start() {
    say "state: start at Phase 0"
    fresh_start_checks
    phase1
    if [[ $DRY == 1 ]]; then
        say "DRY=1: Phases 0 and 1 passed; next: Phase 2 pushes rel/$VERSION and opens the release PR"
        exit 0
    fi
    phase2
    exit 0
}

main() {
    parse_inputs "$@"
    every_run_checks
    WORK=$(mktemp -d "${TMPDIR:-/tmp}/release.XXXXXX") || die "mktemp failed"
    WORK=$(cd "$WORK" && pwd -P)
    trap cleanup EXIT
    trap 'exit 130' INT TERM HUP

    local names rootc d n tagset="" whole=1 out err state pr first
    load_origin_tags
    names=$(awk -v v="$VERSION" '{ t = $2; sub(/.*\//, "", t) } t == v { print $2 }' <<<"$ORIGIN_TAGS")
    if [[ -n $names ]]; then
        rootc=$(origin_tag_commit "$VERSION")
        if [[ -z $rootc ]]; then
            whole=0
        else
            load_modules "$rootc"
            for d in "${MODS[@]}"; do
                tagset="$tagset $(tagname "$d") "
                [[ $(origin_tag_commit "$(tagname "$d")") == "$rootc" ]] || whole=0
            done
            # A vX tag outside the tag set, such as one of a renamed module.
            for n in $names; do
                [[ $tagset == *" $n "* ]] || whole=0
            done
        fi
        [[ $whole == 1 ]] || die "some $VERSION tags are on origin, but not the whole tag set on one commit; $VERSION is burned (release-guide.md, section 7)"
        if out=$(gh release view "$VERSION" --json isDraft --jq .isDraft 2>"$WORK/gh.err"); then
            state=$out
        elif grep -qi 'not found' "$WORK/gh.err"; then
            state=none
        else
            err=$(cat "$WORK/gh.err")
            die "gh release view $VERSION failed: $err"
        fi
        case $state in
        none)
            say "state: the tag set is on origin, no Release"
            if [[ $DRY == 1 ]]; then
                say "DRY=1: next: the Phase 3 proxy poll, hash comparison and smoke test on $rootc, then Phase 4, which dispatches release.yml and bom.yml"
                exit 0
            fi
            phase3_verify "$rootc"
            phase4
            ;;
        true)
            say "state: draft Release exists"
            publish_reminder
            ;;
        false) say "$VERSION complete" ;;
        *) die "unexpected isDraft '$state' from gh release view $VERSION" ;;
        esac
        exit 0
    fi

    out=$(gh pr list --base "$BRANCH" --head "rel/$VERSION" --state all \
        --json number,title,state,headRefOid,body,mergedAt --limit 1000) || die "gh pr list of release PRs failed"
    pr=$(jq -c --arg t "chore(release): $VERSION" '[.[] | select(.title == $t)] | sort_by(.number) | last // empty' <<<"$out") ||
        die "cannot parse gh pr list output"
    [[ -n $pr ]] || fresh_start
    PR_NUM=$(jq -r .number <<<"$pr") PR_BODY=$(jq -r '.body // ""' <<<"$pr")
    state=$(jq -r .state <<<"$pr") PR_HEAD=$(jq -r .headRefOid <<<"$pr")
    case $state in
    MERGED)
        # Only a merged release PR can be reverted: an open PR after a revert is a redo.
        current_commit "origin/$BRANCH" "chore(release): $VERSION"
        if [[ -n $NEWEST && $CUR != "$NEWEST" ]]; then
            say "state: $VERSION is reverted"
            fresh_start
        fi
        say "state: release PR #$PR_NUM merged, no tags"
        phase3
        exit 0
        ;;
    OPEN)
        first=$(body_sha D)
        if [[ -n $first && $PR_HEAD == "$(body_sha R)" ]] &&
            [[ $(git rev-parse -q --verify "$first^" 2>/dev/null) == "$(git rev-parse "origin/$BRANCH")" ]]; then
            say "state: release PR open and current"
            say "release PR: https://github.com/$REPO/pull/$PR_NUM"
            exit 0
        fi
        die "release PR #$PR_NUM is stale: its base or head changed; close it with gh pr close $PR_NUM --delete-branch, then follow release-guide.md, section 7"
        ;;
    *) fresh_start ;;
    esac
}

main "$@"
