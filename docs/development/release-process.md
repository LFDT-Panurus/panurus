# Release Process

## Table of Contents

- [1. Overview](#1-overview)
- [2. Roles](#2-roles)
- [3. Branches, tags and versions](#3-branches-tags-and-versions)
    - [3.1 Branches](#31-branches)
    - [3.2 Version numbers](#32-version-numbers)
    - [3.3 Tags](#33-tags)
    - [3.4 The release commits](#34-the-release-commits)
- [4. Contributor workflow](#4-contributor-workflow)
    - [4.1 Day-to-day development](#41-day-to-day-development)
    - [4.2 Changing a module that other modules use](#42-changing-a-module-that-other-modules-use)
- [5. Backports](#5-backports)
    - [5.1 What can be backported](#51-what-can-be-backported)
    - [5.2 Rules](#52-rules)
    - [5.3 Steps](#53-steps)
- [6. Release cycle](#6-release-cycle)
    - [6.1 Cutting a release branch](#61-cutting-a-release-branch)
    - [6.2 Releasing a version](#62-releasing-a-version)
    - [6.3 Release candidates](#63-release-candidates)
    - [6.4 Patch releases](#64-patch-releases)
    - [6.5 Security releases](#65-security-releases)
    - [6.6 Support window and end of life](#66-support-window-and-end-of-life)
- [7. Special cases](#7-special-cases)
- [8. Modules and tags reference](#8-modules-and-tags-reference)
    - [8.1 Modules and tag names](#81-modules-and-tag-names)
    - [8.2 Installing the tools with go install](#82-installing-the-tools-with-go-install)
    - [8.3 Version reporting](#83-version-reporting)
    - [8.4 Go version policy](#84-go-version-policy)
    - [8.5 Retracting versions](#85-retracting-versions)
- [9. API compatibility](#9-api-compatibility)
    - [9.1 Tools](#91-tools)
    - [9.2 Gates](#92-gates)
- [10. Changelog and release notes](#10-changelog-and-release-notes)
    - [10.1 Upgrade guides](#101-upgrade-guides)
- [11. Release artifacts](#11-release-artifacts)
    - [11.1 The release workflow](#111-the-release-workflow)
    - [11.2 Verifying artifacts](#112-verifying-artifacts)
- [12. Required configuration](#12-required-configuration)
    - [12.1 Rulesets](#121-rulesets)
    - [12.2 Labels and settings](#122-labels-and-settings)
    - [12.3 CI workflows](#123-ci-workflows)
    - [12.4 One-time setup](#124-one-time-setup)
- [13. Changing the release process](#13-changing-the-release-process)
    - [13.1 Files that change together](#131-files-that-change-together)
    - [13.2 Testing a change](#132-testing-a-change)
    - [13.3 How a change reaches a line](#133-how-a-change-reaches-a-line)

## 1. Overview

Panurus develops on `main` and releases from one long-lived branch per minor, `release-M.N`. Each release tags every Go module with one version, on one commit. `ci/scripts/release.sh` runs every release. [Releasing a Version: Step by Step](release-guide.md) gives the commands. [Release Scripts and Workflows](release-scripts.md) specifies the scripts.

This page describes the recommended process. Maintainers may make exceptions and say why in the PR or the release notes. `release.sh` has no skip flags: to depart from one of its checks, change the script by PR ([Changing the release process](#13-changing-the-release-process)). Rulesets, required checks and published tags and versions allow no exception.

For generic Go versioning practice, see [Best Practices for Versioning Go Projects](versioning.md).

## 2. Roles

**Maintainers** are listed in [`MAINTAINERS.md`](../../MAINTAINERS.md). Any maintainer can release. The maintainer who runs a release is the **releaser**. The releaser needs the Maintain or Admin role, because the Tag creation ruleset allows only these roles ([Rulesets](#121-rulesets)). A second maintainer approves the release PR.

Only maintainers create `release-*` branches and `v*` tags.

**Backporters** copy a labelled fix to a release branch. A backporter is usually the original author, but any contributor may do it.

**Contributors** open PRs against `main`, as described in [Contributor workflow](#4-contributor-workflow).

## 3. Branches, tags and versions

### 3.1 Branches

- **`main`** holds the next minor or major. Work lands there first, fixes included.
- **`release-M.N`**: the releaser cuts it from `main` at feature freeze.
    - It changes only through PRs: backports, the direct PRs of [Rules](#52-rules), release PRs and release reverts ([If something fails](release-guide.md#7-if-something-fails)).
    - It is never deleted.

The cut commit is the `main` commit that `release-M.N` starts from: `git merge-base origin/main origin/release-M.N`.

RCs, the `.0` release and all patch releases of a line are tagged on its branch, one after the other.

Each release adds, in one release PR, its docs commit D, then L (optional), C (tagged) and R; the diagram omits D and L. See [The release commits](#34-the-release-commits).

```mermaid
gitGraph
    commit id: "feat A"
    commit id: "feat B"
    branch "release-0.29"
    checkout "release-0.29"
    commit id: "rc.1 C" tag: "v0.29.0-rc.1 (all modules)"
    commit id: "rc.1 R"
    checkout main
    commit id: "feat C (v0.30 work)"
    commit id: "fix X"
    checkout "release-0.29"
    cherry-pick id: "fix X"
    commit id: "rc.2 C" tag: "v0.29.0-rc.2 (all modules)"
    commit id: "rc.2 R"
    commit id: ".0 C" tag: "v0.29.0 (all modules)"
    commit id: ".0 R"
    checkout main
    commit id: "fix Y"
    commit id: "feat D"
    checkout "release-0.29"
    cherry-pick id: "fix Y"
    commit id: ".1 C" tag: "v0.29.1 (all modules)"
    commit id: ".1 R"
```

Fix X changes Go code after rc.1, so rc.2 ships before `v0.29.0` ([Release candidates](#63-release-candidates)).

### 3.2 Version numbers

In this document, `vX` is the version being released, for example `v0.29.1` or `v0.29.0-rc.2`. `M` is the major, `N` the minor, `P` the patch and `K` the RC number. A line is one `M.N`, released from `release-M.N`.

`PREV` is the previous release. It is never an RC:

- For an RC or `vM.N.0`, it is the highest final root tag below `vX` by semver.
- For a patch, it is the previous final tag on the same line.

The newest line is the highest `M.N`, by semver, with a final `vM.N.0` root tag. Every other supported line is an older line.

Versions follow [Semantic Versioning](versioning.md#2-adhere-to-semantic-versioning-semver). All release tags live on release branches.

| Release | Tag |
|---|---|
| Release candidate (RC) | `vM.N.0-rc.K` |
| Minor or major | `vM.N.0` |
| Patch | `vM.N.P` |
| Security | `vM.N.P` on each affected supported line |

- The dot before `K` in `-rc.K` makes RC tags sort by number.
- Panurus picks its own version numbers, independent of FSC.
- Each release note states the FSC and Go versions.
- For consumers, that FSC version is a minimum: Go uses the highest version that any module requires. We recommend upgrading all Panurus modules together.
- A new major starts at `vM.0.0` on `release-M.0` and follows the rules of a minor. From major 2, every module path ends in `/vM`, and Phase 0 checks the `module` line of each `go.mod` for it.
- The modules are at major 0, where a minor may break the API. [Versioning towards v1.0](v1-roadmap.md) describes the path to v1.

### 3.3 Tags

Every release tags every module with the same version, even modules with no changes. This is "lockstep" tagging.

- A tag name is the module directory plus `/vX`, for example `integration/v0.29.0`. The root tag is `vX`.
- All tags sit on the release commit C.
- Tags are annotated and signed by the releaser with `git tag -s` (an SSH or GPG key). `release.sh` fails when `user.signingkey` is unset. The public keys of the maintainers are in `docs/development/allowed_signers` ([Verifying a Release](verifying-releases.md#2-verify-the-tag-author)). The `allowed_signers` file is protected by the `main` review rules only. The Go checksum database and the Phase 3 proxy hash check pin the content of each module version, and the tag rulesets block a moved tag.
- Tags are permanent. The tag rulesets ([Rulesets](#121-rulesets)) block their update and deletion, and the Go proxy and checksum database keep each published version forever. Never move or delete a tag. A later release retracts a bad version ([Retracting versions](#85-retracting-versions)).

### 3.4 The release commits

Tools must install with `go install …@vX`, so the tagged commit C has no `replace` in `cmd/*`.

[Release commits](release-scripts.md#15-release-commits) gives their exact subjects.

- **D**, the docs commit, adds `docs/releases/vX.md`.
- **L** bumps the sibling requires of the library submodules to `vX`. They keep their local replaces, because Go ignores `replace` lines in a dependency. `release.sh` omits L when it would change nothing.
- **C** drops every `replace` in `cmd/*` and requires the Panurus siblings at `vX`. It is tagged. `release.sh` builds each `cmd/*` module of C with `GOFLAGS=-mod=readonly`, and `release.yml` builds the tag with it. It also checks that the full module graph of each `cmd/*` module of C resolves, because a build loads only the modules it needs.
- **R** restores the replaces. Requires stay at `vX`.

One PR lands them together in one rebase-merge, so no other commit can fall between them.

## 4. Contributor workflow

### 4.1 Day-to-day development

- Open PRs against `main`, fixes included. PRs into `main` are squash-merged.
- Use a Conventional Commit PR title, for example `fix(ttx): reject empty owner`. `changelog.sh` maps the type to a section of the notes ([changelog.sh](release-scripts.md#4-changelogsh)). The releaser fixes a wrong type in the notes.
- Keep the local `replace` line for every Panurus module that a `go.mod` requires.
- Avoid committing a `go.work` file. A workspace breaks FSC's node builder, which the integration tests use.
- Requires between Panurus modules may lag behind the latest release. Bump them by hand when a consumer needs it.
- Never require `v0.0.0`, a placeholder pseudo-version (such as `v0.0.0-00010101000000-000000000000`) or an unpublished version. Consumers cannot resolve them.
- Ask for a backport in the PR and say why the next minor is too late. A maintainer adds `backport/release-M.N` ([What can be backported](#51-what-can-be-backported)).

### 4.2 Changing a module that other modules use

A change in the root module may break a submodule.

The submodule's local `replace` builds it against your working tree. For example, `x/token/services/network/evm/go.mod` contains:

```
replace github.com/LFDT-Panurus/panurus => ../../../../..
```

Fix every affected submodule in the same PR. CI runs `go vet` in every module of `GO_MODULES` (the module list in the `Makefile`), so a broken submodule fails the PR. No tag or `go.mod` version bump is needed.

## 5. Backports

A backport copies a fix from `main` to a release branch. Backporters do it by hand.

### 5.1 What can be backported

**Good candidates:**

- security fixes;
- regressions;
- crash or data-loss bugs;
- required dependency or security bumps;
- CI, test and docs fixes, only when a release needs them.

**Not backported:** features and incompatible API changes. They wait for the next minor.

An older line usually takes security fixes only. Maintainers may backport another fix to it as an exception ([Support window and end of life](#66-support-window-and-end-of-life)).

### 5.2 Rules

- The fix merges on `main` first.
- Exception: a fix for code that no longer exists on `main`, or an FSC bump on a line ([Patch releases](#64-patch-releases)), goes straight to the release branch. The PR says why. It has no label and no `(#PR)` suffix. Title: `[release-M.N] <type>(<scope>): <summary>`.
- The label `backport/release-M.N` requests a backport.
- By convention, the title is `[release-M.N] <original PR title> (#<original PR>)`. Keep the Conventional Commit type; the changelog script reads it.
- Cherry-pick the original PR's squash commit with `-x` (records the original commit) and `-s` (adds your sign-off for DCO). The original author and sign-off stay. When one backport combines several merged PRs, cherry-pick each and list every PR in the title, for example `[release-M.N] fix(ttx): reject empty owner (#A, #B)`.
- `release-*` PRs merge by **rebase only**. A squash merge drops the `-x` line and the sign-off.

### 5.3 Steps

1. A maintainer adds `backport/release-M.N` to the merged PR on `main`.
2. The backporter creates the branch and cherry-picks the squash commit:

    ```bash
    git fetch origin
    git checkout -b backport-<PR>-release-M.N origin/release-M.N
    sha=$(gh pr view <PR> --json mergeCommit -q .mergeCommit.oid)
    title=$(gh pr view <PR> --json title -q .title)
    git cherry-pick -x -s "$sha"
    ```

    For a combined backport, cherry-pick each squash commit in merge order. List every PR in the title, as [Rules](#52-rules) says.

3. On conflict, resolve the files, then run `git add <files>` and `git cherry-pick --continue`. This keeps `-x` and the sign-off. Say in the PR description that you resolved a conflict, so reviewers check the resolution.
4. Push the branch to your fork and open the PR:

    ```bash
    git push -u <your-fork> backport-<PR>-release-M.N
    gh pr create --base release-M.N --head <your-user>:backport-<PR>-release-M.N \
      --title "[release-M.N] $title (#<PR>)" \
      --body "Backport of #<PR>. Refs #<issue>" \
      --assignee @me --label <label of the original PR> --milestone <next version of the line> --project Panurus
    ```

    Use the milestone `vM.N.0` until `vM.N.0` ships.

5. CI runs the required checks ([Rulesets](#121-rulesets)).
6. A maintainer reviews and rebase-merges the PR. If the branch moved, run `git fetch origin && git rebase origin/release-M.N` and force-push, or use "Update with rebase". The `-x` line survives.

Before a release, the releaser runs `make backport-status LINE=M.N`. It lists the labelled PRs that are not backported ([Release vX](release-guide.md#4-release-vx)). To cancel a backport, a maintainer removes the label and says why.

## 6. Release cycle

### 6.1 Cutting a release branch

The releaser cuts `release-M.N` from `main` at feature freeze. Keep the time between a cut and its `.0` short, because every fix in that window needs a backport.

At the cut, `main` pins FSC to a final tag of an FSC minor that FSC still supports. FSC patches only its `release-X.Y` branches, so a line needs a supported FSC minor to get FSC fixes.

[Cut release-M.N](release-guide.md#3-cut-release-mn) gives the steps.

### 6.2 Releasing a version

The releaser writes the notes with `make changelog`. The first `make release` opens one release PR with the notes and L, C and R. After a second maintainer approves it and it is merged, the second `make release` tags, verifies and builds the draft Release. The releaser then reviews and publishes it. [Release vX](release-guide.md#4-release-vx) gives the commands. [Phases](release-scripts.md#13-phases) specifies the script.

When something fails, follow [If something fails](release-guide.md#7-if-something-fails). Three rules apply:

- Never move or delete a tag.
- A burned version is skipped, and the next version is released.
- A revert PR is the only way to abandon a merged release PR.

### 6.3 Release candidates

An RC is a full release with a version like `vM.N.0-rc.K`. RCs are recommended, not required. The releaser may release `vM.N.0` directly after the cut.

- An RC runs Phases 0 to 4.
- GitHub marks RCs as pre-releases. `go get …@latest` skips them once a module has a final release.
- After `rc.K`, any Go change merged on the branch requires `rc.(K+1)` before `vM.N.0`. Changes in the unreleased modules ([Modules and tag names](#81-modules-and-tag-names)) and the release commits do not count. Phase 0 enforces this with no override, so a final version always matches its last RC.

The releaser decides when an RC is ready to ship. `vM.N.0` is then a new run on the branch, with its own release commits.

### 6.4 Patch releases

A patch release is the same run with `VERSION=vM.N.P`. It adds these rules:

- No incompatible API change, except in the report-only modules. The required apidiff check on `release-*` enforces it ([Gates](#92-gates)).
- No features. Reviewers enforce it.
- No wire format or DB schema change without a migration ([Upgradability](../upgradability.md)). On `release-*` PRs, the `proto-breaking` job also checks the protos against the line's last release tag ([CI workflows](#123-ci-workflows)).
- Raise the `go` directive or bump a dependency minor only for a security or FSC fix, and say why in the notes.
- Get FSC fixes through FSC's backport [workflow](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/dev/workflow.md), then bump with a `[release-M.N] chore(deps): …` PR ([Rules](#52-rules)).
- A patch on an older line is never marked latest.

A burned `vM.N.0` is replaced by `vM.N.1` with the same content. The patch rules do not apply to that `vM.N.1`. Its `PREV` is the `PREV` of the burned `vM.N.0`.

### 6.5 Security releases

- Fix in private, in the draft advisory's private fork.
- Release all affected supported lines on the same day.
- The fix is public from the first PR until the tags are out. Keep this window short.
- Publish the advisory after every line's Release is published.

[Patch and security releases](release-guide.md#5-patch-and-security-releases) gives the steps. [`SECURITY.md`](../../SECURITY.md) describes how to report a vulnerability.

### 6.6 Support window and end of life

Panurus supports the newest line. Maintainers may patch an older line as an exception, for example for a security fix. [`SECURITY.md`](../../SECURITY.md) states this.

FSC supports only its latest two minors ([FSC releasing](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/dev/releasing.md)). When a line's FSC minor leaves that window, an FSC fix needs a newer FSC minor.

[End of life](release-guide.md#6-end-of-life) gives the steps to end a line.

## 7. Special cases

Failures during a release are in [If something fails](release-guide.md#7-if-something-fails).

| Situation | What to do |
|---|---|
| A new module appears | Add it to `GO_MODULES`. A tool also gets one `.goreleaser.yaml` build per main package, with a binary name that no other build uses. `ci/scripts/tests/packaging` fails on a missing build or a duplicate name. Mark the module new in the release notes. |
| A module is removed or renamed | Update `GO_MODULES`. Document its old tags in the release notes. |

## 8. Modules and tags reference

### 8.1 Modules and tag names

Every `GO_MODULES` entry is tagged `<dir>/vX` (root: `vX`). `cmd/*` are tools, the rest are libraries. The modules of `RELEASE_UNRELEASED_MODULES` in `ci/scripts/lib/release-common.sh` are not in `GO_MODULES`, so they are neither tagged nor released.

### 8.2 Installing the tools with go install

```bash
go install github.com/LFDT-Panurus/panurus/cmd/<tool>@vX
```

`.goreleaser.yaml` builds one binary per main package of the `cmd/*` modules in `GO_MODULES`. The default builds need no CGO. Only `-tags pkcs11` needs CGO.

### 8.3 Version reporting

Tools report the module version that Go records in the binary (`go version -m <binary>`). Builds do not set `-ldflags -X`.

`version` in `node`, `tokengen`, `tokendiag` and `skicleanup` also prints the Panurus module version, the protocol versions and the driver identifiers ([Reporting versions](../upgradability.md#reporting-versions)). A binary built from the repository, where `cmd/*` replaces the root module with a local directory, reports `(devel)`.

### 8.4 Go version policy

- The minimum Go version is the `go` directive of the root `go.mod`.
- `go.mod` files have no `toolchain` lines. `make gomod-requires-check` rejects them.
- `release.sh` pins `GOTOOLCHAIN` to the `go` directive's version. Release binaries are built with the latest patch of that Go minor.
- Users with an older Go get the required version automatically under the default `GOTOOLCHAIN=auto`.

### 8.5 Retracting versions

A `retract` directive in `go.mod` marks a published version as unusable. The go command then skips it. Go reads retractions only from the highest version of a module.

- Add the `retract` block on `main` and backport it to the newest line. Release it in that line's next version. Keep it in every later version.
- A retraction added only on an older line has no effect once a newer minor exists.
- `@latest`, upgrade queries, pkg.go.dev and dependency bots skip retracted versions.

The root `go.mod` retracts the tags with the old module path. The hashicorp `go.mod` (`token/services/storage/db/kvs/hashicorp`) retracts the tags with a wrong module path. The first release adds these blocks ([First release](release-examples/v0.29.0.md#first-release)). Keep them in every later version.

Maintainers may also retract unusable old tags of other submodules.

## 9. API compatibility

### 9.1 Tools

apidiff lists the API changes between two versions of a module. It is the only API tool of the process. gorelease returns with a v1 module ([Versioning towards v1.0](v1-roadmap.md)).

apidiff comes from `golang.org/x/exp`, which has no tags. `tools/go.mod` pins it, and `make install-tools` installs it. `make api-report` runs it ([api-report.sh](release-scripts.md#3-api-reportsh)).

### 9.2 Gates

| Context | Gate |
|---|---|
| PR into `main` | Report in the job summary. Fails only on a setup error of the job. |
| PR into `release-*` | Fails on an incompatible change against the latest tag of the line, or the cut commit before the first tag. A module removed from `GO_MODULES` counts as an incompatible change. Fails also when apidiff cannot compare a module (`apidiff-failed`). |
| Minor release | Report only, in the release notes. |

- These gates assume major 0. [Versioning towards v1.0](v1-roadmap.md) describes the path to a v1 module.
- The modules of `RELEASE_REPORT_ONLY_MODULES` in `ci/scripts/lib/release-common.sh` are report-only in every gate. They are test infrastructure, and real breaks fail the `cmd/*` builds.
- `apidiff.yml` runs the PR check ([The apidiff PR job](release-scripts.md#33-the-apidiff-pr-job)). Its check `apidiff` is required on `main` and `release-*` ([Rulesets](#121-rulesets)).
- apidiff has blind spots. [Filters and blind spots](release-scripts.md#32-filters-and-blind-spots) lists them.
- For a false positive or a needed break on `release-*`, a maintainer applies the `breaking-change` label and says why in the PR. The check then passes. The label does not exempt an `apidiff-failed` record: the API of that module is unknown.
- A PR into `main` fails the check only on a setup error of the job.

## 10. Changelog and release notes

`changelog.sh` writes `docs/releases/vX.md`, the release note and the GitHub Release body ([changelog.sh](release-scripts.md#4-changelogsh)). The releaser edits it (checklist in [Release vX](release-guide.md#4-release-vx)) and leaves it uncommitted. `make release` commits it as the first commit of the release PR, where the second maintainer reviews it.

### 10.1 Upgrade guides

Upgrade guides are optional: write `docs/upgrade/v<prev>-to-vM.N.md` when a break needs more than the Breaking changes list, and link it from the notes.

## 11. Release artifacts

### 11.1 The release workflow

`.github/workflows/release.yml` is dispatched from `main` and checks out the tag. It builds linux and darwin binaries and one SBOM per Go module, lists both in `checksums.txt`, signs `checksums.txt` keyless with cosign, attests the build provenance, and creates a draft GitHub Release with all of them. Each version has one Release. Panurus publishes no Docker images. [release.yml](release-scripts.md#5-releaseyml) specifies it.

Phase 4 also dispatches `.github/workflows/bom.yml` on the tag. It uploads the SBOM and the CBOM as workflow artifacts. The release carries its own SBOMs, built by the same reusable workflow `sbom.yml`. The tag push sends no push event for more than 3 tags, so `bom.yml` does not run on its own.

### 11.2 Verifying artifacts

[Verifying a Release](verifying-releases.md) gives the steps: the checksums, the cosign signature of `checksums.txt` (identity `release.yml@refs/heads/main`), the build-provenance attestation and the tag signature.

## 12. Required configuration

The process depends on these GitHub and CI settings. `release-*` branches get at least the protection of `main`. The names that the scripts use, such as the rulesets, labels, project and environment, are in `ci/scripts/lib/release-common.sh`.

### 12.1 Rulesets

| Ruleset | Target | Rules | Bypass |
|---|---|---|---|
| Release branches | `refs/heads/release-*` | No deletion or force-push. PRs with 1 approval, **rebase only**, branch up to date (`strict_required_status_checks_policy: true`). Required checks `DCO`, `tests-ok`, `apidiff` and `Analyze`, each pinned to its app. Linear history. | None |
| Release-branch creation | `refs/heads/release-*` | Restrict creation. | Repository roles Maintain and Admin |
| Tag creation | `refs/tags/v*`, `refs/tags/**/v*` | Restrict creation. | Repository roles Maintain and Admin |
| Tag immutability | `refs/tags/v*`, `refs/tags/**/v*` | Restrict update and deletion. Block non-fast-forward. | None |

- Every [`MAINTAINERS.md`](../../MAINTAINERS.md) member holds the Maintain role.
- Tags need two rulesets, because a bypass actor bypasses every rule of its ruleset.
- Pin `tests-ok`, `apidiff` and `Analyze` (the CodeQL job) to the GitHub Actions app (`integration_id` 15368), and `DCO` to the DCO app.
- A `main` ruleset requires squash merges and the `tests-ok` and `apidiff` checks.

### 12.2 Labels and settings

- Labels:
    - `release`, set by `release.sh` on its PRs;
    - `backport/release-M.N`, created at each cut and deleted at end of life. `make release-preflight` checks it for each `release-M.N` branch on origin;
    - `breaking-change`, applied by a maintainer to pass the `release-*` API gate ([Gates](#92-gates)).
- The `release` environment allows only the `main` branch.
- Immutable releases are enabled.
- Every account with the Maintain or Admin role uses 2FA (org setting).
- Head branches are deleted automatically after a merge.

### 12.3 CI workflows

- **`tests.yml`** runs on pushes and PRs to `main` and `release-*`.
    - Its `checks` job runs `make checks-fast`, which includes `gomod-requires-check` and `tidy-check`.
    - Its required `tests-ok` job needs every other job. It fails if one of them fails or is cancelled.
    - It sets `GOFLAGS=-mod=mod`. `-mod=readonly` applies where the release builds: commit C in `release.sh` and `release.yml` ([The release commits](#34-the-release-commits)).
    - On PRs, the `proto-breaking` job checks the protos against the base branch. On `release-*` PRs, a second pass checks them against the line's last release tag, or the branch tip before `vM.N.0` (`BUF_BREAKING_AGAINST` in `checks.mk`). See [Upgradability](../upgradability.md).
    - `make release-preflight` checks the `release-*` trigger, the `tests-ok` job and `make checks-fast` by a text match.
- **`apidiff.yml`** runs the apidiff PR check ([Gates](#92-gates)).
- **`codeql-analysis.yml`** runs on `main` and `release-*`. Its job `Analyze` is a required check.
- **`bom.yml`** builds one SBOM per module, with the detected license of every dependency, on pushes to `main`, on `go.mod` PRs into `main`, and on the Phase 4 dispatch. [Dependency License Dispositions](license-dispositions.md) records the decision on each flagged license. `ci/scripts/depscan.sh` lists archived or stale GitHub dependencies. [License Policy](license-policy.md) defines the allowed licenses. `license-policy.yml` checks them on `go.mod` PRs and nightly, and `make release-preflight` and `release.yml` check them before a release. `release.sh` runs no license scan of its own, and `make govulncheck` checks vulnerabilities ([Release vX](release-guide.md#4-release-vx)).

### 12.4 One-time setup

An Admin completes this setup before the first release. `make release-preflight` reports it under "First-release setup".

- The release tooling is on `main`: the scripts in `ci/scripts/`, the lib `ci/scripts/lib/release-common.sh`, their Make targets, `release.yml`, `apidiff.yml` and `.goreleaser.yaml`. A release branch is cut from `main`, and `release.sh` dispatches `release.yml` from `main`.
- Every setting of this section, the CI workflows included.
- `make gomod-requires-check` passes, and `make checks` runs it.
- The `retract` blocks of [Retracting versions](#85-retracting-versions) are on `main`.
- The first `make release VERSION=vX DRY=1` reaches "Phases 0 and 1 passed". It needs the release branch, the milestone and the notes, so it runs after the cut.

## 13. Changing the release process

`release.sh` has no skip flags. To change a check or a step, change the tooling by a PR on `main`.

### 13.1 Files that change together

| Change | Files |
|---|---|
| The repository, a label, the project, a ruleset, the environment, a version or subject regex, the unreleased or report-only modules, the apidiff passes | `ci/scripts/lib/release-common.sh`. `release.yml` has copies of the version regex; a test checks that they agree. |
| A module | `GO_MODULES` in the `Makefile`. Before another module requires it, add its first release to `min_version` in `ci/scripts/gomod-requires-check.sh`. An unreleased module goes in `RELEASE_UNRELEASED_MODULES` instead of `GO_MODULES`. A tool also needs its builds in `.goreleaser.yaml` ([Special cases](#7-special-cases)). |
| A release step or check | The script, its tests under `ci/scripts/tests/`, [Release Scripts and Workflows](release-scripts.md), and the guide if a command or message changes. |
| A release commit subject | `release.sh`, `release-revert.sh`, `changelog.sh` and `RELEASE_SUBJECT_RE`. Old lines keep the old subjects in their history. |
| A changelog section | The `SECTIONS` table of `changelog.sh` and [changelog.sh](release-scripts.md#4-changelogsh). |
| The goreleaser version | The `env` block at the top of `release.yml`. A new goreleaser major also changes `GORELEASER_CONFIG_VERSION` and the `version:` of `.goreleaser.yaml`. |
| A required setting | [Required configuration](#12-required-configuration), the preflight checks, [One-time setup](#124-one-time-setup), and the check list of `.mergify.yml` for a required check on `main`. |

### 13.2 Testing a change

- Run `go test ./ci/scripts/... -count=1 -timeout 30m`. The tests run the scripts against a synthetic origin ([Script tests](release-scripts.md#7-script-tests)).
- Run `RELEASE_E2E=1 go test ./ci/scripts/tests/release -run '^TestE2E$' -count=1 -timeout 30m` for a change of Phases 1 to 4. It runs Phases 0 to 4 end to end.
- For a `release.yml` change, dispatch a dry run on a released tag ([Dry runs](release-guide.md#2-dry-runs)).
- Run `make release VERSION=vX DRY=1` before the first real run with the changed tooling.

### 13.3 How a change reaches a line

- `make release` runs the scripts of the `release-M.N` checkout. A script fix on `main` reaches a line only by a backport.
- `release.yml` always runs from `main`. It reads `.goreleaser.yaml` and `docs/releases/vX.md` from the tag.

So these rules apply:

- Merge a tooling change on `main` first. Label it `backport/release-M.N` for each supported line that needs it, and backport it before the next release of that line.
- Keep `release.yml` on `main` compatible with the scripts and `.goreleaser.yaml` of every supported line.
- Before a goreleaser major changes `GORELEASER_CONFIG_VERSION`, backport the `.goreleaser.yaml` change to every supported line. Otherwise Phase 0 of `release.sh` refuses the release of that line. `release.yml` checks it again, after the tag push.
