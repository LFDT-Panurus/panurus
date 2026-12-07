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

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
# shellcheck source=lib/release-common.sh
source "$here/lib/release-common.sh"

readonly REPO="$RELEASE_REPO"
readonly RULESETS=("${RELEASE_RULESETS[@]}")
readonly LABELS=("$RELEASE_LABEL" "$RELEASE_BREAKING_LABEL")
readonly ENVIRONMENT="$RELEASE_ENVIRONMENT"
# The release tooling that must be on main before the first release.
readonly TOOLING=(ci/scripts/release.sh ci/scripts/changelog.sh ci/scripts/api-report.sh ci/scripts/gomod-requires-check.sh
    ci/scripts/lib/release-common.sh .github/workflows/release.yml .github/workflows/apidiff.yml .goreleaser.yaml
    ci/scripts/license-check.sh ci/scripts/lib/license-check.jq ci/scripts/sbom-generate.sh ci/scripts/module-graph-check.sh
    docs/development/license-policy.json)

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
    if [[ $url =~ $RELEASE_ORIGIN_RE ]]; then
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

# release.sh signs the tags with git tag -s.
if [[ -z $(git config --get user.signingkey) ]]; then
    notok "tag signing key" "git config user.signingkey is unset; set it, and gpg.format=ssh for an SSH key (release-guide.md, section 1)"
else
    fmt=$(git config --get gpg.format) || fmt=openpgp
    ok "tag signing key: user.signingkey set, gpg.format $fmt"
    # Sign a throwaway tag in a temp repo with the same settings: a bad key, a missing key file or a
    # passphrase without an agent fails here, not in Phase 3 of the release.
    probe=$(mktemp -d)
    trap 'rm -rf "$probe"' EXIT
    key=$(git config --get user.signingkey)
    allowed=$(git config --get gpg.ssh.allowedSignersFile) || allowed=""
    tmo=()
    if command -v timeout >/dev/null 2>&1; then
        tmo=(timeout 30)
    elif command -v gtimeout >/dev/null 2>&1; then
        tmo=(gtimeout 30)
    fi
    probe_env=(GIT_TERMINAL_PROMPT=0 GIT_AUTHOR_NAME=probe GIT_AUTHOR_EMAIL=probe@example.com
        GIT_COMMITTER_NAME=probe GIT_COMMITTER_EMAIL=probe@example.com)
    probe_cfg=(-c "gpg.format=$fmt" -c "user.signingkey=$key" -c commit.gpgsign=false -c tag.gpgsign=false)
    [[ -z $allowed ]] || probe_cfg+=(-c "gpg.ssh.allowedSignersFile=$allowed")
    if err=$(cd "$probe" && git init -q . &&
        env "${probe_env[@]}" git "${probe_cfg[@]}" commit -q --allow-empty -m probe &&
        env "${probe_env[@]}" ${tmo[@]+"${tmo[@]}"} git "${probe_cfg[@]}" tag -s -m probe preflight-probe </dev/null 2>&1); then
        ok "tag signing probe: git tag -s signed a throwaway tag"
        # The key must be in docs/development/allowed_signers, or no one can verify its tags.
        if [[ $fmt == ssh ]]; then
            signers="$top/docs/development/allowed_signers"
            if [[ ! -f $signers ]]; then
                notok "tag signer" "docs/development/allowed_signers is missing"
            elif (cd "$probe" && env "${probe_env[@]}" git -c "gpg.ssh.allowedSignersFile=$signers" tag -v preflight-probe) >/dev/null 2>&1; then
                ok "tag signer: the signing key is in docs/development/allowed_signers"
            else
                notok "tag signer" "your signing key is not in docs/development/allowed_signers; add it by PR (verifying-releases.md, section 2)"
            fi
        fi
    else
        notok "tag signing probe" "git tag -s failed with the configured key: ${err//$'\n'/ }"
    fi
    if [[ $fmt == ssh ]]; then
        if [[ -n $(git config --get gpg.ssh.allowedSignersFile) ]]; then
            ok "gpg.ssh.allowedSignersFile is set"
        else
            manual "gpg.ssh.allowedSignersFile is unset; git tag -v needs it to verify an SSH-signed tag (docs/development/verifying-releases.md)"
        fi
    fi
fi

manual "a second maintainer is available to approve the release PR"

echo
echo "Dependency licenses:"

# Gate of OSPS-VM-05.02: the licenses of every dependency must meet the policy. The scan needs the
# network, cyclonedx-gomod and about two minutes. sbom-generate.sh never writes to the checkout.
# SBOM_DIR=<dir> reuses SBOMs, for example the bom.yml artifact, and skips the scan.
sboms=${SBOM_DIR:-}
if [[ -z $sboms ]]; then
    if ! command -v cyclonedx-gomod >/dev/null 2>&1; then
        notok "license policy" "cyclonedx-gomod is not on PATH; run go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@$(cat "$scripts/cyclonedx-gomod.version")"
    else
        sboms=$(mktemp -d)
        if ! "$scripts/sbom-generate.sh" "$sboms" >"$sboms/generate.log" 2>&1; then
            notok "license policy" "ci/scripts/sbom-generate.sh failed; see $sboms/generate.log"
            sboms=
        else
            tmp_sboms=$sboms
        fi
    fi
fi
if [[ -n $sboms ]]; then
    if report=$("$scripts/license-check.sh" "$sboms" 2>&1); then
        ok "license policy: $(tail -n 1 <<<"$report")"
    else
        notok "license policy" "make license-policy-check fails (docs/development/license-policy.md):"
        grep '^FAIL' <<<"$report" | sed 's/^/        /' || true
    fi
    [[ -z ${tmp_sboms:-} ]] || rm -rf "$tmp_sboms"
fi

echo
echo "First-release setup:"

if "$scripts/gomod-requires-check.sh" >/dev/null 2>&1; then
    ok "make gomod-requires-check passes"
else
    notok "make gomod-requires-check" "it reports problems; run make gomod-requires-check"
fi

if git rev-parse --verify -q origin/main >/dev/null; then
    absent=()
    for f in "${TOOLING[@]}"; do
        git cat-file -e "origin/main:$f" 2>/dev/null || absent+=("$f")
    done
    if [[ ${#absent[@]} -eq 0 ]]; then
        ok "release tooling on origin/main: release.yml, apidiff.yml, .goreleaser.yaml and the ci/scripts"
    else
        notok "release tooling on origin/main" "missing ${absent[*]}"
    fi
    # A text check of tests.yml; release-process.md, section 12.3, gives the full rules.
    if wf=$(git show origin/main:.github/workflows/tests.yml 2>/dev/null); then
        lacking=()
        grep -q 'release-\*' <<<"$wf" || lacking+=("a release-* trigger")
        grep -q '^  tests-ok:' <<<"$wf" || lacking+=("a tests-ok job")
        grep -q 'make checks-fast' <<<"$wf" || lacking+=("make checks-fast")
        if [[ ${#lacking[@]} -eq 0 ]]; then
            ok "CI workflows: tests.yml on origin/main runs on release-*, has a tests-ok job and runs make checks-fast"
        else
            notok "CI workflows" "tests.yml on origin/main lacks: $(IFS=,; echo "${lacking[*]}") (release-process.md, section 12.3)"
        fi
    else
        notok "CI workflows" "origin/main has no .github/workflows/tests.yml"
    fi
else
    notok "release tooling on origin/main" "no origin/main; run git fetch origin"
fi

# make -n prints the recipes of checks and its prerequisites without running them.
# Capture first: grep -q in a pipe can stop make with SIGPIPE, and pipefail reports a failure.
if recipes=$(make -n checks 2>/dev/null) && grep -q 'gomod-requires-check' <<<"$recipes"; then
    ok "make checks runs gomod-requires-check"
else
    notok "make checks" "it does not run gomod-requires-check"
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

    # A backport label for each release-M.N branch on origin.
    backports=()
    if heads=$(git ls-remote --heads origin 'refs/heads/release-*' 2>/dev/null); then
        while read -r _ ref; do
            b=${ref#refs/heads/}
            [[ ! $b =~ ^release-[0-9]+\.[0-9]+$ ]] || backports+=("$RELEASE_BACKPORT_LABEL_PREFIX$b")
        done <<<"$heads"
    else
        notok "backport labels" "git ls-remote --heads origin failed"
    fi
    for l in "${LABELS[@]}" ${backports[@]+"${backports[@]}"}; do
        # The label name is a path segment: encode its slash.
        if gh api "repos/$REPO/labels/${l//\//%2F}" --jq .name >/dev/null 2>&1; then
            ok "label '$l' exists"
        else
            notok "label '$l'" "missing; run gh label create $l"
        fi
    done

    if ! policy=$(gh api "repos/$REPO/environments/$ENVIRONMENT" --jq '.deployment_branch_policy.custom_branch_policies // false' 2>/dev/null); then
        notok "environment '$ENVIRONMENT'" "missing (release-process.md, section 12.2)"
    elif [[ $policy == true ]] &&
        branches=$(gh api "repos/$REPO/environments/$ENVIRONMENT/deployment-branch-policies" --jq '[.branch_policies[] | "\(.type // "branch"):\(.name)"] | join(",")' 2>/dev/null) &&
        [[ $branches == "branch:main" ]]; then
        ok "environment '$ENVIRONMENT' allows only the main branch"
    else
        notok "environment '$ENVIRONMENT'" "it must allow only the main branch (release-process.md, section 12.2)"
    fi

    # rules/branches/main lists the active rules of every ruleset that targets main.
    if main_rules=$(gh api "repos/$REPO/rules/branches/main" --jq '([.[] | select(.type == "pull_request") | .parameters.allowed_merge_methods // [] | join(",")] | first // "") + " " + ([.[] | select(.type == "required_status_checks") | .parameters.required_status_checks[].context] | join(","))' 2>/dev/null); then
        merge=${main_rules%% *}
        checks=${main_rules#* }
        if [[ $merge == squash && ,$checks, == *,tests-ok,* && ,$checks, == *,apidiff,* ]]; then
            ok "main ruleset: squash merges only, required checks tests-ok and apidiff"
        else
            notok "main ruleset" "main must allow only squash merges and require tests-ok and apidiff (release-process.md, section 12.1)"
        fi
    else
        notok "main ruleset" "gh api repos/$REPO/rules/branches/main failed"
    fi

    # The GitHub IDs of the Active Maintainers table: the second column, [id][id].
    if [[ -f MAINTAINERS.md ]]; then
        ids=$(awk '/^## /{on = ($0 == "## Active Maintainers")} on && /^\|/ {split($0, c, "|"); if (match(c[3], /\[[^]]+\]/)) print substr(c[3], RSTART + 1, RLENGTH - 2)}' MAINTAINERS.md)
        weak=()
        for id in $ids; do
            r=$(gh api "repos/$REPO/collaborators/$id/permission" --jq .role_name 2>/dev/null) || r="?"
            [[ $r == maintain || $r == admin ]] || weak+=("$id($r)")
        done
        if [[ -z $ids ]]; then
            notok "MAINTAINERS.md members" "no GitHub ID found in the Active Maintainers table"
        elif [[ ${#weak[@]} -eq 0 ]]; then
            ok "MAINTAINERS.md members hold the Maintain or Admin role"
        else
            notok "MAINTAINERS.md members" "without the Maintain role: ${weak[*]} (release-process.md, section 12.1)"
        fi
    else
        notok "MAINTAINERS.md members" "no MAINTAINERS.md"
    fi

    # Only an organization owner can read this field; others get null.
    if [[ $(gh api "orgs/${REPO%%/*}" --jq '.two_factor_requirement_enabled' 2>/dev/null) == true ]]; then
        ok "the organization requires 2FA"
    else
        manual "every account with the Maintain or Admin role uses 2FA (organization setting; readable by owners only)"
    fi

    if del=$(gh api "repos/$REPO" --jq .delete_branch_on_merge 2>/dev/null) && [[ $del == true ]]; then
        ok "head branches are deleted after a merge"
    else
        notok "head branch deletion" "enable 'Automatically delete head branches' in the repository settings"
    fi
fi

manual "immutable releases are enabled (repository settings)"
manual "the retract blocks of release-process.md, section 8.5, are on main"
manual "$RELEASE_CODEQL_WORKFLOW runs on release-*, and the ruleset '${RULESETS[0]}' requires its Analyze check (release-process.md, section 12.3)"
manual "make release VERSION=<first version> DRY=1 reaches \"Phases 0 and 1 passed\""

echo
if [[ $FAILED == 0 ]]; then
    echo "All checked items are OK. Check the CHECK items by hand."
else
    echo "Some items are NOT OK. Fix them and rerun make release-preflight."
fi
exit "$FAILED"
