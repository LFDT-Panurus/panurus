# Release Process

## 1. Overview

Panurus develops on `main` and releases from one long-lived branch per minor, `release-0.N`. Each release tags all 11 Go modules with one version, on one commit. `ci/scripts/release.sh` runs every release.

| Area | Rule |
|---|---|
| Branches | `main` holds the next minor. `release-0.N` holds one minor line. |
| Tags | Signed and permanent. Only release managers create them. All 11 sit on the release commit C ([The release commits L, C and R](#34-the-release-commits-l-c-and-r)). |
| Versions | Panurus picks its own numbers. Each release records the FSC (fabric-smart-client) version it needs. |
| Backports | Fix on `main` first. Cherry-pick to the branch. Merge by rebase. |
| API checks | Patch releases and `release-*` PRs must not break the API, except in `integration`. On `main`, a break in the [stable tier](#94-the-stable-tier) needs `breaking-change-approved`. |
| Support | The latest minor. If a minor ships 6 or more weeks after the previous one, the previous minor also gets security fixes ([Support window](#66-support-window-and-end-of-life)). |

Some scripts, files and CI jobs that this process uses do not exist yet. [Setup before the first release](#135-setup-before-the-first-release) lists them.

For generic Go versioning practice, see [Best Practices for Versioning Go Projects](versioning.md).

## Table of Contents

- [1. Overview](#1-overview)
- [2. Roles](#2-roles)
- [3. Branches, tags and versions](#3-branches-tags-and-versions)
- [4. Contributor workflow](#4-contributor-workflow)
- [5. Backports](#5-backports)
- [6. Release cycle](#6-release-cycle)
- [7. Special cases](#7-special-cases)
- [8. Modules and tags reference](#8-modules-and-tags-reference)
- [9. API compatibility](#9-api-compatibility)
- [10. Changelog and release notes](#10-changelog-and-release-notes)
- [11. Release artifacts and signing](#11-release-artifacts-and-signing)
- [12. Versioned documentation](#12-versioned-documentation)
- [13. Required configuration](#13-required-configuration)
- [14. Versioning towards v1.0](#14-versioning-towards-v10)

## 2. Roles

**Release managers** run the process. The role has these properties:

- There are at least two release managers.
- Each one is listed in [`MAINTAINERS.md`](../../MAINTAINERS.md).
- Each one is a member of the `panurus-release-managers` GitHub team.
- Each one holds an SSH signing key listed in `.github/allowed_signers`.

Only release managers create `release-*` branches and `v*` tags. Nobody moves or deletes a tag, release managers included.

Release managers:

- cut the release branch at feature freeze;
- write the release notes ([Changelog and release notes](#10-changelog-and-release-notes));
- run release candidates, releases, patch releases and security releases;
- decide when a release candidate ships;
- publish the GitHub Release;
- end the support of old lines.

**Maintainers** review and approve PRs, including release PRs and backports. A maintainer adds the backport label to a fix that a supported line needs.

**Backporters** copy a labelled fix to a release branch. A backporter is usually the original author, but any contributor may do it.

**Contributors** open PRs against `main`, as described in [Contributor workflow](#4-contributor-workflow).

## 3. Branches, tags and versions

### 3.1 Branches

- **`main`** is always the next minor. All work lands there first, fixes included.
- **`release-0.N`**: release managers cut it from `main` at feature freeze.
    - It changes only through PRs: backports and release PRs.
    - It is never deleted. At end of life it is frozen.

RCs, the `.0` release and all patch releases of a line are tagged on its branch, one after the other.

Each release adds the commits L (optional, omitted here), C (tagged) and R. See [The release commits L, C and R](#34-the-release-commits-l-c-and-r).

```mermaid
gitGraph
    commit id: "feat A"
    commit id: "feat B"
    branch "release-0.28"
    checkout "release-0.28"
    commit id: "rc.1 C" tag: "v0.28.0-rc.1 (all 11)"
    commit id: "rc.1 R"
    checkout main
    commit id: "feat C (v0.29 work)"
    commit id: "fix X"
    checkout "release-0.28"
    cherry-pick id: "fix X"
    commit id: "rc.2 C" tag: "v0.28.0-rc.2 (all 11)"
    commit id: "rc.2 R"
    commit id: ".0 C" tag: "v0.28.0 (all 11)"
    commit id: ".0 R"
    checkout main
    commit id: "fix Y"
    commit id: "feat D"
    checkout "release-0.28"
    cherry-pick id: "fix Y"
    commit id: ".1 C" tag: "v0.28.1 (all 11)"
    commit id: ".1 R"
```

Fix X changes Go code after rc.1, so rc.2 ships before `v0.28.0` ([Release candidates](#63-release-candidates)).

### 3.2 Version numbers

In this document, `vX` is the version being released, for example `v0.28.1` or `v0.29.0-rc.2`.

Versions follow [Semantic Versioning](versioning.md#2-adhere-to-semantic-versioning-semver). All release tags live on release branches.

| Release | Tag | Branch |
|---|---|---|
| Release candidate (RC) | `v0.N.0-rc.K` | `release-0.N` |
| Minor | `v0.N.0` | `release-0.N` |
| Patch | `v0.N.P` | `release-0.N` |
| Security | `v0.N.P` on each supported line | each supported `release-0.N` |

- The dot before `K` in `-rc.K` makes RC tags sort by number.
- Panurus picks its own version numbers, independent of FSC.
- Each release states the FSC version it requires and was tested with, in its release notes and in `docs/releases/compatibility.md`.
- For consumers, that FSC version is a minimum: Go uses the highest version that any module requires. Go does not keep Panurus modules in step, so upgrade all Panurus modules together.
- The root module stays v0. A future core module, under its own path prefix, is the first to reach `v1.0.0`. See [Versioning towards v1.0](#14-versioning-towards-v10).

### 3.3 Tags

Every release tags all 11 modules with the same version, even modules with no changes. This is "lockstep" tagging.

- A tag name is the module directory plus `/vX`, for example `integration/v0.28.0`. The root tag is `vX`.
- All 11 tags sit on the release commit C.
- Tags are annotated and signed with SSH keys. See [Signing and verifying tags](#82-signing-and-verifying-tags).
- Tags are permanent. Never move or delete one. The Go module proxy and checksum database keep a published version forever. A later release retracts a bad version instead. See [Retracting versions](#86-retracting-versions).

### 3.4 The release commits L, C and R

Development needs the local `replace` lines. Go ignores `replace` lines in a dependency, so the libraries keep theirs. `go install <tool>@vX` rejects them in the module it installs, so every `cmd/*` module drops them at C. Each release uses three commits:

- **L** bumps the sibling requires of the library submodules (today `integration`, `evm` and `hashicorp`) to `vX`. They keep their local replaces. `release.sh` omits L only when it would change nothing.
- **C** is the release commit. Every `cmd/*` module drops every `replace`, FSC ones included, and requires its Panurus siblings at `vX`. All 11 tags go on C.
- **R** restores the `replace` lines from L. Requires stay at `vX`.

One PR lands L, C and R together in one rebase-merge, so no other commit can fall between them.

C's `cmd/*/go.sum` must list the hashes of library versions that are tagged on C itself. A module zip excludes subdirectories that have their own `go.mod`, so these hashes do not depend on `cmd/*` files. `release.sh` tags a local clone first, computes the hashes from it, and writes them into `cmd/*/go.sum` at C.

CI checks the rules on both sides:

- Branch CI checks that the `replace` lines are present, that no placeholder require exists, and that no `toolchain` line exists.
- `release.sh` and `release.yml` check that no `cmd/*` module has a `replace` at C.
- PR CI builds R. `release.sh` builds C against the local clone. The Phase 3 smoke test and `release.yml` rebuild C against proxy.golang.org.

## 4. Contributor workflow

### 4.1 Day-to-day development

- Open PRs against `main`, fixes included. PRs into `main` are squash-merged.
- Use a Conventional Commit PR title, for example `fix(ttx): reject empty owner`. Don't use `!` to mark a breaking change. The apidiff PR check ([Gates](#92-gates)) detects breaking changes and labels the PR.
- Keep the local `replace` lines in every `go.mod`.
- Never commit a `go.work` file. A workspace breaks FSC's node builder, which the integration tests use.
- Requires between Panurus modules point at the last published release. Phase 5 of each final release on the newest line bumps them on `main`. Never require `v0.0.0`, a placeholder (a fake version such as `v0.0.0-00010101000000-000000000000`), or an unpublished version. A tagged `go.mod` reaches consumers as is, and they cannot resolve a placeholder. Exception: the release commits L, C and R require the version that their own PR tags.
- For a fix that a supported line needs, add a `### Backport` section to the PR description. Name the line and say why the next minor is too late ([What can be backported](#51-what-can-be-backported)). A maintainer then adds `backport/release-0.N`.
- Never run `/update-fsc` ([`update-fsc.md`](update-fsc.md)) against a release branch. [Patch releases](#64-patch-releases) say how to bump FSC there.

### 4.2 Changing a module that other modules use

A change in the root module may break a submodule. You don't need a tag or a version bump. Fix both in the same PR.

The submodule's local `replace` builds it against your working tree. For example, `x/token/services/network/evm/go.mod` contains:

```
replace github.com/LFDT-Panurus/panurus => ../../../../..
```

The flow on `main`:

1. Change the root module.
2. In the same PR, fix every affected submodule.
3. CI runs `go vet` in every module of `GO_MODULES` (the module list in the `Makefile`). A broken submodule fails the PR.
4. Merge. No tag, no `go.mod` version bump.

## 5. Backports

A backport copies a fix from `main` to a release branch, by hand. FSC automates this with Mergify. Panurus does not, because Mergify titles PRs `(backport #N)` and commits conflict markers.

### 5.1 What can be backported

**Allowed:**

- security fixes;
- regressions;
- crash or data-loss bugs;
- required dependency or security bumps;
- CI, test and docs fixes, only when a release needs them.

**Not allowed:** features and incompatible API changes.

The previous supported line ([Support window](#66-support-window-and-end-of-life)) takes security fixes only.

### 5.2 Rules

- The fix merges on `main` first. Exception: a fix for code that no longer exists on `main` goes straight to the release branch. The PR says why. Such a PR has no label and no `(#PR)` suffix. Title it `[release-0.N] <type>(<scope>): <summary>`. An FSC bump on a line is such a PR too ([Patch releases](#64-patch-releases)): `main` moves to a newer FSC, so there is no `main` PR to backport.
- The label `backport/release-0.N` requests a backport. There is no "done" label. A backport is done when the title of a merged backport PR on `release-0.N` contains `#<original PR>` as a whole token: the next character is not a digit, so `#12` does not match `#123`.
- Title: `[release-0.N] <original PR title> (#<original PR>)`. Keep the Conventional Commit type; the changelog script reads it.
- Cherry-pick the original PR's squash commit with `-x` (records the original commit) and `-s` (adds your sign-off for DCO). The original author and sign-off stay. When one backport combines several merged PRs, cherry-pick each and list every PR in the title, for example `[release-0.N] fix(ttx): reject empty owner (#A, #B)`.
- `release-*` PRs merge by **rebase only**. A squash merge drops the `-x` line and the sign-off.

### 5.3 Steps

1. A maintainer adds `backport/release-0.N` to the merged PR on `main`.
2. The backporter creates the branch and cherry-picks the squash commit:

    ```bash
    git fetch origin
    git checkout -b backport-<PR>-release-0.N origin/release-0.N
    sha=$(gh pr view <PR> --json mergeCommit -q .mergeCommit.oid)
    title=$(gh pr view <PR> --json title -q .title)
    git cherry-pick -x -s "$sha"
    ```

    For a combined backport, cherry-pick each squash commit in merge order. List every PR in the title, as [Rules](#52-rules) says.

3. On conflict, resolve the files, then run `git add <files>` and `git cherry-pick --continue`. This keeps `-x` and the sign-off. Say in the PR description that you resolved a conflict, so reviewers check the resolution.
4. Push the branch to your fork and open the PR:

    ```bash
    git push -u <your-fork> backport-<PR>-release-0.N
    gh pr create --base release-0.N --head <your-user>:backport-<PR>-release-0.N \
      --title "[release-0.N] $title (#<PR>)" \
      --body "Backport of #<PR>. Refs #<issue>"
    ```

5. CI runs the required checks ([Rulesets](#131-rulesets)).
6. A maintainer reviews and rebase-merges the PR.

Phase 0 of every release fails while a labelled PR has no merged backport.

## 6. Release cycle

```mermaid
flowchart LR
    A["Cut release-0.N<br/>(feature freeze)"] --> B["v0.N.0-rc.1 ... rc.K"]
    B --> C["v0.N.0<br/>latest docs alias moves"]
    C --> D["v0.N.1, v0.N.2 ...<br/>backports (see 5.1)"]
    D --> E["v0.(N+1).0 ships"]
    E -- "cadence < 6 weeks" --> G["End of life:<br/>branch frozen, docs outdated banner"]
    E -- "cadence ≥ 6 weeks" --> F["Security fixes only<br/>until v0.(N+2).0 ships"]
    F --> G
```

### 6.1 Cutting a release branch

At feature freeze, the release manager opens the new line:

1. Decide which unmerged feature branches wait. They merge into `main` after the cut.
2. Check that `main` pins FSC to a final tag of a minor that FSC still supports. FSC ships patches only from its `release-X.Y` branches. A line on an FSC pseudo-version or an unsupported FSC minor gets FSC fixes only through an FSC minor bump. If the check fails, first bump `main` to the latest FSC final tag.
3. Create `release-0.N` from the tip of `main`: `git push origin origin/main:refs/heads/release-0.N`. Only release managers can create it ([Rulesets](#131-rulesets)).
4. Check that the Release branches ruleset applies: `gh api repos/LFDT-Panurus/panurus/rules/branches/release-0.N --jq '.[] | {type, parameters}'`. It must list every rule of the Release branches ruleset in [Rulesets](#131-rulesets). Merge nothing into the branch before that.
5. Create the label `backport/release-0.N`.
6. Create milestones named by version, for example `v0.N.0` and `v0.N.1`.
7. Add a `target-branch: release-0.N` entry to `.github/dependabot.yml`, for github-actions only.
8. Add the branch to the scheduled govulncheck job ([CI workflows](#133-ci-workflows)).
9. Open a PR on `main` that adds the next upgrade guide, `docs/upgrade/v0.N-to-v0.(N+1).md`, and links it from `docs/README.md` and `mkdocs.yml` ([Changelog and release notes](#10-changelog-and-release-notes)).

Keep the time between a cut and its `.0` short, because every fix in that window needs a backport.

### 6.2 Releasing a version

First merge the release notes PR on `release-0.N` ([Changelog and release notes](#10-changelog-and-release-notes)). Then the release manager runs `ci/scripts/release.sh` on `release-0.N`:

```bash
make release VERSION=v0.N.P
```

- `DRY=1` runs Phases 0 and 1 locally only. It does not sign, push or open a PR.
- `SECURITY=1` skips the nightly-results check of Phase 0, and nothing else ([Security releases](#65-security-releases)).
- `release.sh` asks before each write outside the checkout: the branch push and PR (Phase 2), the tag push (Phase 3), the workflow dispatch (Phase 4) and the PR on `main` (Phase 5). Any answer but `y` or `yes`, or no input, stops it. Before the tag push it lists the 11 tags, C's SHA and the URL of `origin`, and says that this cannot be undone.
- `YES=1` answers every question with yes. Use it only in tests.
- Agents run `make release` or `ci/scripts/release.sh` only with `DRY=1`. [`AGENTS.md`](../../AGENTS.md) states the same rule.

The script runs six phases, 0 to 5:

```
Phase 0  preflight:
         - branch is release-0.N and matches VERSION
         - working tree clean; HEAD == origin/release-0.N
         - VERSION is the next version of the line: v0.N.0-rc.1 or v0.N.0 first;
           rc.(K+1) or v0.N.0 after rc.K; v0.N.(P+1) after the highest final
           v0.N.P. RC tags are not final: git's default version sort ranks
           v0.N.0-rc.K above v0.N.0
         - vX does not exist yet, checked with `git ls-remote --tags` (never with
           the go command: an early lookup makes the proxy cache "not found"
           for up to 30 min)
         - no open PR into release-0.N titled "chore(release): …" for another
           version (`gh pr list --base release-0.N --state open --json title`);
           an open one for vX itself means a resume
         - environment: GOWORK=off; GOFLAGS, GOPRIVATE, GONOPROXY, GONOSUMDB empty;
           GOTOOLCHAIN pinned to the go directive's version
         - every go.mod in `git ls-tree -r --name-only HEAD`, except tools/go.mod,
           is in GO_MODULES; each module path read from its `module` line
         - no .gitattributes with export-ignore or export-subst (they change the zip hash)
         - .github/workflows/release.yml and .github/allowed_signers equal the
           copies on origin/main (`git diff --quiet origin/main HEAD -- <both>`);
           otherwise stop and backport them
         - docs/releases/vX.md exists; it and the compatibility.md row name the
           FSC version that the root go.mod requires
         - RCs and v0.N.0: docs/upgrade/v0.(N-1)-to-v0.N.md exists
         - patches: SECURITY.md on origin/main (`git show origin/main:SECURITY.md`)
           lists 0.N.x as `Yes` or `Security fixes only`
         - FSC pinned to a tagged version or a documented commit
         - api-gate passes (patch releases)
         - patches: no PR merged on the line since PREV has type feat in its
           title, after the [release-0.N] prefix; L, C, R and the notes
           commit are skipped
         - no pending backports (merged main PR labelled backport/release-0.N,
           and no merged backport PR on the branch whose title contains its #PR
           as a whole token)
         - the required nightlies are green (see "Nightlies" below;
           skipped with SECURITY=1)
Phase 1  build the release commits locally:
         L  (when needed) library submodules: go mod edit -require <sibling>@vX;
            KEEP their local replaces; GOWORK=off go mod tidy && go build ./...
         C  per cmd/*: drop every replace (including FSC ones);
            go mod edit -require <sibling>@vX
            tidy against a local bare clone of the working tree, tagged vX
            (GOPROXY=direct, GONOSUMDB=<Panurus path>, url.insteadOf, throwaway GOMODCACHE)
            assert: only cmd/*/go.{mod,sum} changed since L
            assert: no replace and no placeholder require in any cmd/* go.mod
            assert: `GOFLAGS=-mod=readonly go build ./... && go mod verify` passes in every cmd/*
            assert: the h1: and /go.mod h1: lines in every cmd/*/go.sum equal what
                    `go mod download -json <sibling>@vX` reports from the local clone
         R  restore the replaces from L's go.mod files; requires stay at vX;
            tidy and build pass
Phase 2  open one PR into release-0.N with commits L, C, R
         ("chore(release): vX"), then exit
         CI runs on R; one approval; rebase-merge
         ("require branches to be up to date" is on)
         after the merge, rerun `make release VERSION=vX`
Phase 3  tag:
         - find the merged C; require tree(merged C) == tree(reviewed C), and the same for R
         - refuse if any of the 11 tags exists locally or on origin
           (`git ls-remote --tags`); create none
         - sign the 11 tags on merged C (`git tag -s`, SSH)
         - list the 11 tags, C's SHA and origin's URL; ask before the push
         - `git push --atomic origin <the 11 tags>`  (never --tags);
           if the push fails or the answer is no, delete the 11 local tags
         - poll with only GOPROXY=https://proxy.golang.org until `go mod download -json`
           succeeds for every module at vX; compare each .Sum with the precomputed value
           and with sum.golang.org/lookup; time out after 35 min
         - smoke test from outside the repo:
           GOWORK=off GOBIN=$(mktemp -d) go install …/cmd/<tool>@vX   (every tool)
Phase 4  gh workflow run release.yml --ref vX -f version=vX
         → builds from C, creates the draft Release
         → the release manager reviews and publishes it (see 11.1)
Phase 5  only for a final (not -rc) vX that is the highest version released:
         open a PR on main bumping internal requires to vX
```

**Resuming.** Rerun `make release VERSION=vX` after the release PR merges, and after any interruption. The script detects how far it got from the branch, the tags and the remote state. It continues from there. On a resume, it skips the checks of phases that already finished, for example the tag-existence checks once the tags are pushed.

Terms used above:

- `GOTOOLCHAIN` pinning makes tidy and the hash checks use exactly the Go version of the `go` directive.
- `url.insteadOf` points the module path at the local clone. A throwaway `GOMODCACHE` keeps the real module cache clean.
- `GONOSUMDB=github.com/LFDT-Panurus/panurus` applies to the local-clone steps only. Without it, `go mod download` asks sum.golang.org for the unpublished `vX`. That lookup fails and is the early lookup that Phase 0 warns about. FSC and other dependencies are still checked against the checksum database.
- `h1:` is the module hash that `go.sum` records. The `/go.mod h1:` line is the hash of the `go.mod` file alone.
- Tree equality means the merged commit has the same files as the reviewed one.
- `.Sum` is the hash that the proxy reports for the module zip.
- `git push --atomic` pushes the exact tag list in one push. `git push --tags` would push every local tag.

**Nightlies.** Phase 0 checks these scheduled jobs:

- For RCs and for `v0.N.0`: fuzz and CodeQL green on `main` at or after the cut commit, and govulncheck green on `release-0.N`.
- For a patch on the latest line: fuzz, CodeQL and govulncheck green on `release-0.N`.
- For a patch on an older supported line: govulncheck green on that line.

**On failure:**

- **Before the tag push**, nothing is permanent. `release.sh` stops. Fix the cause and run it again. If the push failed or you answered no, `release.sh` already deleted the local tags. If the run was interrupted after signing and before the push, delete them with `git tag -d <the 11 tags>`. In both cases, check with `git ls-remote --tags origin` that none reached origin.
- **The merged tree differs from the reviewed tree.** This happens when someone used "Update branch" or rebased the release PR after review. `release.sh` refuses to tag. Rerun it. It starts again at Phase 1 on the new tip.
- **All 11 tags cannot sit on one commit.** `release.sh` stops. The release manager escalates to the maintainers.
- **Abandoned or redone after the merge, before the tags.** R requires the Panurus siblings at `vX`, which is not published, and a rerun would tag the merged C.
    - Revert R, C, L (if present) and then the release notes commit with `git revert -s`, in one PR into `release-0.N` titled `[release-0.N] revert: chore(release): vX`. Rebase-merge it.
    - `release.sh` then treats `vX` as not started. The next run, with the same or a new VERSION, starts from Phase 0 and needs a new release notes PR.
    - `changelog.sh` skips the reverted commits and their reverts.
- **After the tag push**, never retag.
    - **Phase 3 times out**, with no hash mismatch. Rerun `release.sh`. It resumes the Phase 3 checks.
    - **The `release.yml` run fails.** Delete the draft GitHub Release, if one exists. Dispatch the workflow again: `gh workflow run release.yml --ref vX -f version=vX`.
    - **The proxy serves content that differs from C**, such as a hash mismatch. Only this burns `vX`. Release the next version of the line for every module: `rc.(K+1)` for an RC, `v0.N.(P+1)` otherwise. [Retract](#86-retracting-versions) `vX` if it is unusable.

**After `v0.N.0`**, the release manager:

1. switches the release-branch run of scheduled fuzz and CodeQL from `release-0.(N-1)` to `release-0.N`. `main` keeps its run ([CI workflows](#133-ci-workflows));
2. opens a PR on `main` that adds the row `| 0.N.x | Yes |` to the supported-versions table in `SECURITY.md`. A supported line reads `Yes` or `Security fixes only`, so Phase 0 of a patch can match it;
3. applies [Support window and end of life](#66-support-window-and-end-of-life) to the older lines.

### 6.3 Release candidates

An RC is a full release with a version like `v0.N.0-rc.K`:

```bash
make release VERSION=v0.N.0-rc.K
```

- An RC runs Phases 0 to 4. It skips Phase 5, the follow-up PR on `main`.
- GitHub marks RCs as pre-releases. `go get …@latest` skips them once a module has a final release.
- The `latest` docs alias moves only at `v0.N.0`.
- After `rc.K`, any Go code change merged on the branch requires `rc.(K+1)` before `v0.N.0`. Docs-only changes do not. The release commits L, C and R do not count.

The release manager decides when an RC is ready to ship. `v0.N.0` is then a new run on the branch, with its own L, C and R: `make release VERSION=v0.N.0`. Its notes, `docs/releases/v0.N.0.md`, say which RC it follows and what changed since.

### 6.4 Patch releases

A patch release is the same run with `VERSION=v0.N.P`. It adds these rules:

- No incompatible API change, except in `integration`. Phase 0 runs the API gate ([Gates](#92-gates)).
- No `feat` PR. Phase 0 refuses a patch when a PR merged on the line since `PREV` has type `feat` ([What can be backported](#51-what-can-be-backported)). Fix a mistyped title on the backport PR, then rerun.
- A patch on an older line skips Phase 5, because the follow-up PR would downgrade `main`. Its GitHub Release is never marked "latest".
- Raise the `go` directive only for a security fix. See [Go version policy](#85-go-version-policy).
- Bump a dependency minor version only for a security fix or an FSC fix. The release notes say so.
- Bump FSC only through a `[release-0.N] chore(deps): …` PR straight into `release-0.N` ([Rules](#52-rules)). Prefer a patch tag of the line's FSC minor. Otherwise pin a commit and record it as [Version numbers](#32-version-numbers) says.
- To get an FSC fix onto a line, fix it on FSC `main` and request a backport to FSC's `release-X.Y`, as FSC's [workflow](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/dev/workflow.md) says. Name the waiting Panurus line in the request. FSC can backport only once its `release-X.Y` exists. After FSC tags the patch, bump it with the PR above.
- An FSC fix that breaks the Panurus exported API is not allowed in a patch release. It ships in the next minor.

### 6.5 Security releases

Security fixes are made in private. All supported lines are released on the same day.

1. Prepare the fix in the private security fork of a GitHub security advisory.
2. Run the full test suite privately. The private fork has no CI and no rules.
3. Prepare each supported line's backport and release notes.
4. Merge the fix into `main` through a normal PR.
5. Merge it into each supported `release-0.N` through a normal backport PR, with the backport title and `cherry-pick -x` ([Backports](#5-backports)).
6. Merge each line's release notes PR ([Changelog and release notes](#10-changelog-and-release-notes)) into its `release-0.N`.
7. Run `make release VERSION=v0.N.P SECURITY=1` on each supported line right away. `SECURITY=1` skips only the nightly-results check of Phase 0. Every other check stays. The fix is public from the merge until the tags are out, so keep this window short.
8. Publish the advisory with each line's fixed version. This feeds the Go vulnerability database.

A security fix may require a dependency or Go version bump. In v0, a fix may exist only on a newer minor. Users then upgrade to that minor, which may break the API. Patch releases themselves still pass the API gate. [`SECURITY.md`](../../SECURITY.md) describes how to report a vulnerability and lists the supported lines.

### 6.6 Support window and end of life

The number of supported lines depends on the release cadence. When `v0.(N+1).0` ships, compare its date with the date of `v0.N.0`. That gap is the cadence.

| Release cadence | Supported lines | `release-0.N` ends when |
|---|---|---|
| Under 6 weeks | Latest only | `v0.(N+1).0` ships |
| 6 weeks or slower | Latest, plus previous for security only | `v0.(N+2).0` ships |

- [`SECURITY.md`](../../SECURITY.md) lists the supported lines.
- A longer window comes only with a v1 core module ([Versioning towards v1.0](#14-versioning-towards-v10)).
- FSC supports only its latest two minors ([FSC releasing](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/dev/releasing.md)), and ships about one minor a week. When a line's FSC minor leaves that window, an FSC fix needs a newer FSC minor. [Patch releases](#64-patch-releases) apply: if the bump breaks the Panurus API, the fix ships in the next Panurus minor.

At end of life, the release manager:

1. updates the supported-versions table in `SECURITY.md`;
2. removes the branch's Dependabot entry;
3. removes the branch from the nightly jobs;
4. freezes the branch: adds it to the "Frozen release branches" ruleset ([Rulesets](#131-rulesets)). The branch is never deleted.
5. deletes the label `backport/release-0.N`: `gh label delete backport/release-0.N --yes`. The backport PR titles keep the record.

## 7. Special cases

Failures during a release are in [Releasing a version](#62-releasing-a-version), under "On failure".

| Situation | What to do |
|---|---|
| Someone fetched `vX` with the go command before it existed | The proxy may cache "not found" for 30 minutes. Wait. Phase 3 polls for up to 35 minutes. If it times out, rerun `release.sh`. |
| A nightly finds a bug on a release branch | The nightly opens an issue that names the branch. Fix on `main`, then backport. |
| A backport needs an API change | The API gate blocks incompatible changes. Wait for the next minor, or add API without breaking. |
| A new module appears | Add it to `GO_MODULES`. Tag it at the lockstep version. Mark it "new" in the changelog. A library goes into L. A `cmd` module goes into C, gets a `.goreleaser.yaml` build and a line in [Installing the tools](#83-installing-the-tools-with-go-install). Update the module count in this document. |
| A module is removed or renamed | The `go.mod` path check in `release.sh` catches it. Update `GO_MODULES`, the [module table and diagram](#81-modules-and-tag-names) and the module count in this document. Document its old tags in the release notes. |

## 8. Modules and tags reference

### 8.1 Modules and tag names

The repository has 11 tagged modules. The prefix of each tag matches the module directory exactly.

| Module | Tag |
|---|---|
| Root | `v0.N.P` |
| `integration` | `integration/v0.N.P` |
| `x/token/services/network/evm` | `x/token/services/network/evm/v0.N.P` |
| `token/services/storage/db/kvs/hashicorp` | `token/services/storage/db/kvs/hashicorp/v0.N.P` |
| `cmd/artifactgen`, `cmd/node`, `cmd/profiler`, `cmd/skicleanup`, `cmd/token_validation_service`, `cmd/tokendiag`, `cmd/tokengen` | `cmd/<tool>/v0.N.P` |

- `tools/` is never tagged.
- `release.sh` tags the explicit `GO_MODULES` list from the `Makefile`. It fails on any `go.mod` outside that list, except `tools/go.mod`.
- `release.sh` reads the module list from the git tree of the commit it works on: HEAD in Phases 0 and 1, the merged C in Phase 3. It never walks the filesystem, so nested worktrees such as `.claude/worktrees` and untracked files take no part.

At C, modules require each other as shown. Arrows show direct requires at `vX`. Libraries keep their local replaces at C. `cmd/*` modules have none. `cmd/profiler` requires no Panurus module.

```mermaid
flowchart BT
    subgraph C["C: all 11 tags"]
        ROOT["root<br/>vX"]
        EVM["x/token/services/network/evm<br/>evm/vX"]
        HC["token/services/storage/db/kvs/hashicorp<br/>hashicorp/vX"]
        INT["integration<br/>integration/vX"]
        TG["cmd/tokengen"]
        TD["cmd/tokendiag"]
        SK["cmd/skicleanup"]
        AG["cmd/artifactgen"]
        ND["cmd/node"]
        TVS["cmd/token_validation_service"]
        PR["cmd/profiler"]
    end
    EVM --> ROOT
    HC --> ROOT
    INT --> ROOT
    INT --> EVM
    TG --> ROOT
    TG --> INT
    TD --> ROOT
    SK --> ROOT
    TVS --> ROOT
    AG --> ROOT
    AG --> INT
    ND --> INT
```

### 8.2 Signing and verifying tags

- Release managers sign tags with `git tag -s`, using SSH keys only.
- Keys live in the committed file `.github/allowed_signers`. Git reads it through `gpg.ssh.allowedSignersFile`. Each entry has `namespaces="git"` and `valid-after`. The `valid-after` and `valid-before` options limit the dates a key is trusted.
- Each key is also registered as a GitHub signing key, so GitHub shows "Verified".
- Change `allowed_signers` by PR on `main`, and backport the change to every supported `release-*` branch. `release.yml` reads the branch's own copy.
- To rotate a key, add `valid-before` to the old entry. Never delete a key, so old tags still verify.
- If a key is compromised, add `valid-before`. Run `git verify-tag` on every tag the key signed after the compromise date. List any suspect tag in the next release notes.

A GitHub ruleset cannot require signed tags. So `release.sh` verifies the tags before the push. `release.yml` verifies them again after a forced fetch, because `actions/checkout` can turn an annotated tag into a lightweight one:

```bash
git fetch --force --tags
git -c gpg.ssh.allowedSignersFile=.github/allowed_signers verify-tag vX
```

### 8.3 Installing the tools with go install

Every tool installs from its tag:

```bash
go install github.com/LFDT-Panurus/panurus/cmd/tokengen@vX
go install github.com/LFDT-Panurus/panurus/cmd/tokendiag@vX
go install github.com/LFDT-Panurus/panurus/cmd/skicleanup@vX
go install github.com/LFDT-Panurus/panurus/cmd/artifactgen@vX
go install github.com/LFDT-Panurus/panurus/cmd/node@vX
go install github.com/LFDT-Panurus/panurus/cmd/token_validation_service/server@vX
go install github.com/LFDT-Panurus/panurus/cmd/token_validation_service/client@vX
go install github.com/LFDT-Panurus/panurus/cmd/profiler/autoinstrument@vX
go install github.com/LFDT-Panurus/panurus/cmd/profiler/injecttracer@vX
```

- `cmd/profiler` and `cmd/token_validation_service` have two commands each.
- The default builds need no CGO. Only `-tags pkcs11` needs CGO.

### 8.4 Version reporting

Every tool has a `version` command. It reports the module version that Go records in the binary, or VCS data for a local build. Builds do not set the version with `-ldflags -X`. A tool that links FSC also reports the FSC version from the same build info. FSC's `pkg/utils/buildinfo` (`buildinfo.Get().FSCVersion`) extracts it.

### 8.5 Go version policy

- The minimum Go version is the `go` directive of the root `go.mod` (today 1.27.3).
- A patch release never raises the `go` directive, except for a security fix. A fixed dependency may force the raise. The release notes say so.
- `go.mod` files have no `toolchain` lines. CI rejects them.
- `release.sh` pins `GOTOOLCHAIN` to the `go` directive's version for tidy and the hash checks. `release.yml` builds the binaries with the latest patch release of the Go minor named in the `go` directive. Standard library fixes reach binaries through the Go version that builds them.
- Users with an older Go get the required version automatically under the default `GOTOOLCHAIN=auto`.

### 8.6 Retracting versions

A `retract` directive in `go.mod` marks a published version as unusable. The go command then skips it. Go reads retractions only from the highest version of a module.

- Add the `retract` block on `main` and backport it to the latest release line. Release it in that line's next version. Keep it in every later version.
- A retraction added only on an older line has no effect once a newer minor exists.
- `@latest`, upgrade queries, pkg.go.dev and dependency bots skip retracted versions.

The root `go.mod` retracts the tags with the old module path. The hashicorp `go.mod` retracts the tags with a wrong module path. Add these blocks once and keep them in every later version:

```
// root go.mod: old module path
retract [v0.1.0, v0.13.0]

// token/services/storage/db/kvs/hashicorp/go.mod: wrong module path
retract [v0.14.2, v0.27.0]
```

Release managers may also retract unusable old tags of other submodules. List every retraction by hand in the changelog.

## 9. API compatibility

### 9.1 Tools

- **apidiff** lists the API changes between two versions of a module. It works on every module, and on any git worktree as a base. apidiff only reports. `ci/scripts/api-report.sh` (`make api-gate`) fails when it reports an incompatible change.
- **gorelease** also checks a planned version number. It needs a published base tag. In v0 it is advisory only. Always pass `-version`.

apidiff is the gate. Commit messages and PR titles are not a breaking-change signal. Both tools come from `golang.org/x/exp`, which has no tags. So `tools/` pins them at a pseudo-version. Re-check their output after each bump.

### 9.2 Gates

| Context | Gate |
|---|---|
| PR into `main` | apidiff per changed module, head against merge-base. Sticky comment and automatic `breaking-change` label. Never fails, except for the stable tier. |
| PR into `main` on the stable tier | apidiff on `token`, `token/token`, `token/driver`. Fails until a code owner applies `breaking-change-approved` ([The stable tier](#94-the-stable-tier)). |
| PR into `release-*` | apidiff against the latest `v0.N.*` tag. Before the first tag of the line, the base is the cut commit (the merge-base with `main`). Fails on any incompatible change. |
| Patch release (Phase 0) | `make api-gate BASE=v0.N.(P-1) VERSION=v0.N.P` in every module except `integration` reports zero incompatible changes. gorelease runs on the root for diagnostics. A dependency minor bump gives a warning. |
| Minor release | Report only, into the changelog. |

`integration` is report-only in every gate. It is test infrastructure, and real breaks fail the `cmd/*` builds.

The `release-*` gate has no approval path. `.apidiff-allow` applies only to `main`.

The required `tests-ok` check includes the apidiff job. See [CI workflows](#133-ci-workflows).

### 9.3 Filters and blind spots

| Problem | Handling |
|---|---|
| Mocks, fakes, `testutils` and `integration` `Test*` helpers | The script filters them with `(^\|/)(mocks?\|fakes?\|testutils)(\.\|/\|:\|$)` plus the `Test*` pattern. Reports collapse them in a `<details>` block. |
| A module path rename shows no changes | The script compares `go.mod` `module` lines and prints **MODULE PATH CHANGED**. |
| A package moved to another module shows "removed" | Add a reviewed `.apidiff-allow` entry for the move. |
| A new method on an interface that consumers never implement | A reviewed `.apidiff-allow` entry. Never for the stable tier. |
| apidiff sees one build configuration per run | A second pass runs with `-tags=pkcs11` and CGO, on `GOOS=linux`. |
| Tightened generic constraints are not reported | Review them by hand. |
| A new module has no base | Skip apidiff. List the module as "new". |
| Retracted versions | List them by hand in the changelog. |

### 9.4 The stable tier

From v0.29, three packages form the stable tier. Panurus gives them a written stability promise.

| Item | Rule |
|---|---|
| Stable tier | API: `token`, `token/token`. SPI (interfaces that drivers implement): `token/driver`. |
| Other packages | Experimental. Each package doc has a `Stability:` line. `…/mock` packages are excluded. |

**The promise:**

- Patches never break the tier. The release-branch API gate enforces it.
- A minor removes or changes a tier name only after a `// Deprecated:` notice that names the replacement. The notice stays for at least one minor **and** 90 days.
- The SPI may add interface methods in a minor. The release notes list them.
- A break caused by FSC cannot be deprecated first. The release notes list it under "Breaking changes".

**The gate on PRs into `main`:**

- An apidiff break in a tier package fails the required `tests-ok` check.
- A tier code owner may apply `breaking-change-approved` only if the break followed the promise or comes from FSC. The check then passes.
- `.apidiff-allow` does not apply to the tier.
- Reviewers check tightened generic constraints by hand, because apidiff misses them.

## 10. Changelog and release notes

`ci/scripts/changelog.sh` writes `docs/releases/vX.md`. That file is the full release note and the GitHub Release body. `CHANGELOG.md` is an index of links to these files.

Before each release, the release manager:

1. runs `make changelog VERSION=vX` on `release-0.N`;
2. opens a PR into `release-0.N` titled `[release-0.N] docs(release): vX notes`. It adds `docs/releases/vX.md`, the `CHANGELOG.md` link and the `docs/releases/compatibility.md` row;
3. makes the manual edits in that PR: the RC it follows (for `v0.N.0`) and the retractions. For an RC or `v0.N.0`, the release manager also confirms that the upgrade guide (below) is complete;
4. merges it before running the release. Phase 0 fails if `docs/releases/vX.md` is missing, or if it names another FSC version than the root `go.mod`.

The script combines two sources.

1. **Commits** from `git log --format=%s PREV..NEW`.
    - It skips the release commits L, C and R, the release notes commit, and the reverts of an abandoned release ([On failure](#62-releasing-a-version)).
    - It maps each commit to its PR with `gh api repos/LFDT-Panurus/panurus/commits/{sha}/pulls`. It does not rely on a `(#N)` suffix, because commits from rebase merges have none.
    - It gets the PR title, author and link from `gh pr view`.
    - It strips the `[release-0.N]` prefix of backport titles.
    - It groups the commits by the Conventional Commit type of their PR title:

    | Section | Commits |
    |---|---|
    | Breaking | from apidiff, cross-referenced to the PRs |
    | Features | `feat` |
    | Fixes | `fix` |
    | Performance | `perf` |
    | Docs | `docs` |
    | CI/Build | `ci`, `build` |
    | Dependencies | `chore(deps)`, `Bump*` |
    | Other | anything that doesn't match |

2. **API changes per module:** the gorelease verdict for the root, the apidiff incompatible and compatible lists by package, and the collapsed mock and test block.

Every release note also states:

- the FSC version that the release requires and was tested with;
- the minimum Go version;
- breaking changes caused by FSC;
- any dependency minor bump or `go` directive raise in a patch, and why;
- retracted versions.

`changelog.sh` writes the FSC version and the `go` directive from the root `go.mod`, into the note and the `compatibility.md` row. It runs `GOWORK=off go list -m -f '{{.Version}}' github.com/hyperledger-labs/fabric-smart-client` and `GOWORK=off go list -m -f '{{.GoVersion}}'` with the default `-mod=readonly`.

**Upgrade guides.** Each minor has an upgrade guide, `docs/upgrade/v0.(N-1)-to-v0.N.md`. It starts on `main` right after the cut of `release-0.(N-1)` ([Cutting a release branch](#61-cutting-a-release-branch)).

- A PR on `main` that gets the `breaking-change` label adds a section: what broke and what to do.
- Breaks in `integration` and in mocks need no section.
- A `go` directive raise and an FSC minor bump get a section too. The reviewer adds it if the author did not, `bump-fsc` PRs included.
- The guide ends with a checklist.
- A guide change that merges on `main` after the cut is backported to `release-0.N` like a docs fix.
- The release notes of each RC and of `v0.N.0` link the guide.

`PREV` is the previous release. It is never an RC:

- For an RC or `v0.N.0`, the last final release.
- For a patch, the previous tag on the same line: `git describe --tags --abbrev=0 --match 'v0.N.*'`.

`release.yml` uses `docs/releases/vX.md` as the Release body. If `release.yml` cannot run, create the Release by hand from that file. On an older line, pass `gh release create --latest=false`.

The Make targets:

```bash
make api-report [BASE=v0.27.0] [HEAD=HEAD] [MODULES=…] [TAGS=pkcs11] [FORMAT=md|json]
make api-gate   BASE=v0.28.1 VERSION=v0.28.2      # exits 1 on any filtered incompatible change
make changelog  VERSION=v0.28.0 [PREV=v0.27.0]    # writes docs/releases/v0.28.0.md
make release    VERSION=v0.28.0 [DRY=1] [SECURITY=1]   # runs ci/scripts/release.sh
```

`ci/scripts/api-report.sh` implements `api-report` and `api-gate`. It caches the base export data, keyed on the base commit SHA.

## 11. Release artifacts and signing

### 11.1 The release workflow

`.github/workflows/release.yml` builds the binaries and creates the GitHub Release. Phase 4 starts it on the root tag:

```bash
gh workflow run release.yml --ref vX -f version=vX
```

- A dispatch on the tag runs C's own `release.yml` and `allowed_signers`, not a branch tip.
- `workflow_dispatch` requires the workflow on `main`. Keep `release.yml` on `main` and on every release branch. Backport its changes.
- GitHub creates no push event when more than 3 tags are pushed at once. So the workflow has no push trigger, and Phase 4 always starts it by hand.

The workflow runs these steps:

1. **Check the input and environment.** See [Release workflow settings](#134-release-workflow-settings).
2. **Verify the tags.** All 11 tags point at C (`GITHUB_SHA`). `git verify-tag` passes after a forced re-fetch.
3. **Verify the modules.** No `cmd/*` `go.mod` has a `replace`. Each builds against proxy.golang.org with `-mod=readonly`. `go mod verify` passes.
4. **Build with goreleaser** (free edition).
    - One `.goreleaser.yaml`, with a per-build `dir:` for each of the 7 `cmd` modules.
    - `GORELEASER_CURRENT_TAG=vX` and `GORELEASER_PREVIOUS_TAG` are set explicitly. Without them, goreleaser may pick a submodule tag.
    - `release.target_commitish: release-0.N`, `prerelease: auto` (so RCs become pre-releases), `make_latest: false` on older lines, `--release-notes docs/releases/vX.md`.
    - Run goreleaser without `--skip=validate`. All tags sit on one commit, so its validate step passes.
    - `dist/` is gitignored.
5. **Produce the supply-chain files:**
    - `checksums.txt`;
    - a Syft SBOM (software bill of materials) per archive;
    - a keyless cosign signature, `checksums.txt.sigstore.json`;
    - build provenance from `actions/attest-build-provenance`, also uploaded as `*.intoto.jsonl`.
6. **Create a draft Release** with every asset.
7. **Move the docs alias**, only for `v0.N.0` of the newest line: `mike deploy --push --update-aliases 0.N latest`. This pushes to `gh-pages`.

Each version has one GitHub Release, on the root tag. Panurus publishes no Docker images.

The release manager reviews the draft: assets, notes, and the pre-release and latest flags. Publish it soon. Until then, any user with write access can publish a different Release for the tag. Once published, immutable releases lock the Release and its root tag.

After publishing, the release manager posts the Release link in `#panurus` on the [LFDT Discord](https://discord.gg/hyperledger). For a security release, post after the advisory is published ([Security releases](#65-security-releases), step 8). `release.sh` prints this reminder at the end of Phase 4.

The `latest` alias moves at draft time, before you publish. The move is idempotent, so a second dispatch of `release.yml` is harmless.

### 11.2 Verifying artifacts

The signing certificate records the workflow `…/release.yml@refs/tags/vX`, the ref `refs/tags/vX` and C's SHA. Always pass the full identity and ref. `--signer-workflow` alone also accepts runs from other branches.

```bash
gh attestation verify <file> -R LFDT-Panurus/panurus \
  --cert-identity https://github.com/LFDT-Panurus/panurus/.github/workflows/release.yml@refs/tags/vX \
  --source-ref refs/tags/vX --deny-self-hosted-runners
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity https://github.com/LFDT-Panurus/panurus/.github/workflows/release.yml@refs/tags/vX \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
```

## 12. Versioned documentation

The docs site is built with MkDocs and versioned with `mike`. `mike` writes each version to the `gh-pages` branch.

| Source | Docs version |
|---|---|
| `main` | `/dev/` |
| `release-0.N` | `/0.N/` |
| The newest line, after its `v0.N.0` | `/latest/`, the default |

- `docs.yml` deploys on pushes to `main` and `release-*`. The deploys share the `pages` concurrency group.
- `release.yml` moves the `latest` alias, because `docs.yml` has no tag trigger. If `release.yml` cannot run, the release manager moves the alias by hand:

    ```bash
    mike deploy --push --update-aliases 0.N latest
    mike set-default --push latest
    ```

- `mkdocs.yml` sets `extra.version.provider: mike`.
- `overrides/main.html` defines the MkDocs Material `outdated` block. The theme shows this banner on every version except `latest`, `/dev/` included. An end-of-life line needs no action: the banner shows once `latest` moves past it.
- "Edit this page" links point at the branch that built the docs version, through the `content.action.edit` setting.
- Docs fixes are backported like code. A push to `release-0.N` redeploys `/0.N/`.
- Redirect stubs keep the old `/docs/*.html` URLs working.
- `mike` is hash-pinned in `requirements.txt`. Recompile with `uv pip compile --generate-hashes`, constrained by the current pins.

## 13. Required configuration

The process depends on these GitHub and CI settings. `release-*` branches get at least the protection of `main`. [Setup before the first release](#135-setup-before-the-first-release) lists what does not exist yet.

### 13.1 Rulesets

| Ruleset | Target | Rules | Bypass |
|---|---|---|---|
| Release branches | `refs/heads/release-*` | No deletion or force-push. PRs with 1 approval, **rebase only**, branch up to date (`strict_required_status_checks_policy: true`). Required checks `DCO`, `tests-ok` and `CodeQL`, pinned by `integration_id`. Linear history. Code-owner review. | None |
| Release-branch creation | `refs/heads/release-*` | Restrict creation. | `panurus-release-managers` |
| Tag creation | `refs/tags/v*`, `refs/tags/**/v*` | Restrict creation. | `panurus-release-managers` |
| Tag immutability | `refs/tags/v*`, `refs/tags/**/v*` | Restrict update and deletion. Block non-fast-forward. | None |
| Frozen release branches | each end-of-life `release-0.N` | Lock branch. | None |

- Tags need two rulesets, because a bypass actor bypasses every rule of its ruleset.
- "Branch up to date" means a release PR cannot merge onto a moved branch without an update. An update changes the tree, and `release.sh` then refuses to tag.
- A `main` ruleset requires squash merges and the `tests-ok` check.
- `release-*` has no "require signed commits" rule. A rebase merge rewrites the committer, and GitHub can't sign those commits. Signed tags cover the release.

### 13.2 Teams, owners and labels

- Team `panurus-release-managers` ([Roles](#2-roles)).
- `CODEOWNERS` covers `.github/**` and the stable tier. Code-owner review on `release-*` protects `allowed_signers` and `release.yml`.
- Labels:
    - `breaking-change`, set by the apidiff PR check;
    - `breaking-change-approved`, applied by a stable-tier code owner;
    - `backport/release-0.N`, created at each cut and deleted at end of life.
- Immutable releases are enabled.

### 13.3 CI workflows

- **`tests.yml`**
    - Unit and integration tests run on pushes and PRs to `main` and `release-*`.
    - On `release-*`, tests use the FSC version pinned in `go.mod`. The `fsc-version` input is empty by default.
    - Checks that `replace` lines are present, that no placeholder require exists, and that no `toolchain` line exists.
    - A required `tests-ok` job aggregates all jobs, the apidiff job included (`needs:` every job, `if: always()`). It fails unless every job succeeded or was skipped on purpose.
    - Runs `buf breaking` on release branches, against the `checks.mk` default below.
- **`nightly-fsc.yml` and the `bump-fsc` action** run on `main` only. A release branch is never bumped to FSC `main`.
- **`checks.mk`** defaults `BUF_BREAKING_AGAINST`, on `release-0.N`, to the latest final `v0.N.*` tag. Before the line's first final tag, the base is the cut commit (the merge-base with `main`). CI needs `fetch-depth: 0` or fetched tags for this.
- **`Makefile`**: `update-all-deps-latest` refuses to run on `release-*`.
- **CodeQL, `md_links` and `protect-integration-test-types`** run on `release-*`.
- **Scheduled CodeQL and fuzz** run on `main` and on the latest release branch. They switch to a new line at its `v0.N.0` ([After `v0.N.0`](#62-releasing-a-version)). Until then, they cover the new line through `main`. Fuzz uses a shorter `fuzztime` on the release branch, and puts the branch in its issue title and cache key.
- **Scheduled govulncheck** runs on every supported `release-*` branch.
- **Dependabot** updates github-actions on each supported release branch. Go modules stay out of its scope.

Phase 0 checks these jobs as described in [Releasing a version](#62-releasing-a-version).

### 13.4 Release workflow settings

`release.yml` has these settings:

- A `release` environment with a deployment policy for the tag pattern `v0.*`. Environment patterns don't match `/`, so the submodule tags are excluded.
- Required reviewers on the environment are optional. The environment gates no secret. The tag rulesets and the signer identity are the real controls.
- The input `version` must match `^v0\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$` and `GITHUB_REF`. It is passed via `env:`, never as `${{ inputs.version }}` in `run:`.
- `concurrency:` per version. The job fails if the Release already exists.
- `permissions: {}`. Only the publish job gets `contents: write`, `id-token: write` and `attestations: write`. It also moves the docs alias.
- `cache: false`, because other runs can write caches.
- goreleaser, syft and cosign are pinned and checksum-verified.

### 13.5 Setup before the first release

These items do not exist yet. The rollout adds them.

- **Scripts and Make targets:** `ci/scripts/release.sh`, `ci/scripts/changelog.sh`, `ci/scripts/api-report.sh`, and the targets `release`, `api-report`, `api-gate` and `changelog`. `make release` replaces `make tag-release` and `ci/scripts/tag-release.sh`, which are removed.
- **Script tests:** Go tests for `release.sh`, `changelog.sh` and `api-report.sh`, in a test-only package of the root module under `ci/scripts/`, so `make unit-tests` runs them on every PR.
    - Each test runs a script against a bare `origin` in a temp directory, with a fake `gh` on `PATH` that logs its calls and a throwaway SSH signing key in a temp `HOME`. `YES=1` answers the prompts.
    - Each Phase 0 refusal has a case. Each case checks that the script names the reason, that the tags and branches of `origin` are unchanged, and that the fake `gh` logged no `gh pr create` and no `gh workflow run`.
    - One case runs Phases 1 to 3, through the tag push. It checks the `cmd/*/go.sum` hashes against the bare clone (`url.insteadOf`, `GOPROXY=direct`, `GONOSUMDB`) and runs `git verify-tag` on the pushed tags.
- **Files:** `.github/allowed_signers`, `.github/workflows/release.yml`, `.goreleaser.yaml`, `CODEOWNERS`, `CHANGELOG.md`, `docs/releases/compatibility.md`, an empty `.apidiff-allow`, a supported-versions table in `SECURITY.md` (rows `| 0.N.x | Yes |` or `| 0.N.x | Security fixes only |`), the first upgrade guide under `docs/upgrade/` linked from `docs/README.md` and `mkdocs.yml`, and the agent release rule in `AGENTS.md`.
- **Modules:**
    - Add `cmd/profiler` to `GO_MODULES`. Today it lists 10 modules.
    - Move `cmd/profiler/auto-instrument.go` to `cmd/profiler/autoinstrument/`, next to `injecttracer/`.
    - Set every internal require to the last published release. Today several modules require `v0.0.0` or placeholder pseudo-versions.
    - Add the `retract` blocks of [Retracting versions](#86-retracting-versions).
    - Add a shared `version` command to every tool. Today only `tokengen` has one.
- **CI:** the `release-*` triggers in `tests.yml`, `codeql-analysis.yml`, `docs.yml`, `md_links.yml` and `protect-integration-test-types.yml`; the `tests-ok` and apidiff jobs; an empty `fsc-version` default; the `BUF_BREAKING_AGAINST` default; the `update-all-deps-latest` guard; the scheduled govulncheck job; the Dependabot `target-branch` entries.
- **Docs:** `mike` in `requirements.txt` and `mkdocs.yml`, per-branch "Edit this page" links, and the `outdated` block in `overrides/main.html` (with `theme.custom_dir: overrides` in `mkdocs.yml`).
- **GitHub settings:**
    - The rulesets of [Rulesets](#131-rulesets): Release branches, Release-branch creation, Tag creation, Tag immutability and Frozen release branches. Today only "DCO" and "Repo-ownership" are active.
    - Re-enable the `main` ruleset. It exists but is disabled.
    - The team `panurus-release-managers`.
    - The labels `breaking-change-approved` and `backport/release-0.N`. Today `breaking-change` and `release` exist.
    - The `release` environment. Only `github-pages` exists.
    - Immutable releases.

## 14. Versioning towards v1.0

### 14.1 Why the root module stays v0

A `v1.0.0` tag freezes every exported name of every package in the module, until a new `/v2` module path. Minors may still add names and deprecate them. A stable module must not depend on an unstable one. FSC is v0, and Panurus exposes FSC types widely. So the root module stays v0 while FSC is v0.

Instead, Panurus gives a written stability promise for a small set of packages: [the stable tier](#94-the-stable-tier). Over time, the tier may become its own v1 module.

### 14.2 Stages 1 to 3

The stated direction is a v1 core module, reached in three stages.

A *quiet period* is three minors and at least 90 days without a break outside the promise.

- Stage 1 starts when the stable tier completes a quiet period.
- Stage 2 starts at Stage 1's exit.
- Stage 3 starts when Stage 2 exits and all Stage 3 entry criteria hold.

| Stage | Goal | Exit |
|---|---|---|
| 1 | Remove FSC and `services` types from the tier's exported signatures, in one break that the release notes list. | A CI check finds no FSC or other v0 type in the tier's signatures, and the tier completes another quiet period. |
| 2 | Move the tier into its own core module, under a fresh path prefix. Old paths keep deprecated forwards for one minor and 90 days. | One minor ships the core module, and at least one adopter listed in `ADOPTERS.md` builds against it. |
| 3 | Tag the core module `v1.0.0`. Other modules stay v0, in lockstep. | — |

Stage 2 rules:

- The core imports nothing from the root module, mocks and test helpers included. The root module requires the core.
- `token/driver/protos-go/*` moves with the core, to avoid duplicate proto registration.

Stage 3 rules:

- Deprecated names stay until `/v2`, so the 90-day rule ends.
- New SPI methods go in new interfaces.
- The core excludes `token/core`.
- `release.sh` gets a second version input, for the core.

Stage 2 adds a twelfth tag and changes the root `go.mod` at C. For the first release with the core module, run `release.sh` with `DRY=1` and confirm that the Phase 1 hash check passes for 12 modules.

At stage 3, the core module gets its own version line, `release-1.M` branches and changelog. It is tagged only when it changes. gorelease's exit code gates it. `v0.*` patterns must not match its tags.

**Stage 3 entry criteria (all required):**

1. No v0 type in exported signatures. Allowed pinned v0 requires: FSC `pkg/utils/errors`, and `IBM/mathlib` until `services/utils` is cut. FSC's `pkg/utils/errors` returns plain `error` values and exposes no FSC type.
2. The core completes a quiet period.
3. A maintainer API review.
4. Godoc on every exported name and a `Stability:` line in every package.
5. Fuzz targets on every exported parser.
6. At least two public adopters in [`ADOPTERS.md`](../../ADOPTERS.md).
7. A decided v1 support window.

`token/sdk`, `token/core` and `services/*` stay v0. They are revisited when FSC reaches v1 or when Panurus no longer exposes FSC's deep types.
