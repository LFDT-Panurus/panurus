# Releasing a Version: Step by Step

This page gives every command of a Panurus release. The [Release Process](release-process.md) gives the policy. [Release Scripts and Workflows](release-scripts.md) specifies the scripts.

For worked examples, see [v0.29.0 without an RC](release-examples/v0.29.0.md) and [v1.0.0 without an RC](release-examples/v1.0.0.md).

The examples use these placeholders:

| Placeholder | Meaning | Example |
|---|---|---|
| `M.N` | The line | `0.29` |
| `vX` | The version to release | `v0.29.0-rc.1`, `v0.29.0`, `v0.29.1` |
| `PREV` | The previous release, never an RC ([Version numbers](release-process.md#32-version-numbers)) | `v0.28.0` |

## Table of Contents

- [1. Before you start](#1-before-you-start)
- [2. Dry runs](#2-dry-runs)
- [3. Cut release-M.N](#3-cut-release-mn)
- [4. Release vX](#4-release-vx)
- [5. Patch and security releases](#5-patch-and-security-releases)
- [6. End of life](#6-end-of-life)
- [7. If something fails](#7-if-something-fails)

## 1. Before you start

Run `make release-preflight`. It checks the items below and prints `OK`, `NOT OK` with the fix, or `CHECK` for an item to check by hand. It changes nothing.

- You have the Maintain or Admin role ([Roles](release-process.md#2-roles)).
- `gh` has the `repo`, `workflow` and `project` scopes: `gh auth refresh -s workflow,project`.
- origin is `LFDT-Panurus/panurus`: `git remote get-url origin`.
- `GOFLAGS`, `GOPRIVATE`, `GONOPROXY`, `GONOSUMDB` and `GOINSECURE` are unset, in the shell and in `go env -w`.
- The tools are installed: `make install-tools`.
- A second maintainer is available to approve the release PR.

Before the first release, an Admin completes this setup:

- The release tooling is on `main`: the scripts in `ci/scripts/`, their Make targets, `release.yml`, `apidiff.yml` and `.goreleaser.yaml`. A release branch is cut from `main`, and `release.sh` dispatches `release.yml` from `main`.
- Every setting of [Required configuration](release-process.md#12-required-configuration), the CI workflows included.
- `make check-gomod` passes, and `make checks` runs it.
- The `retract` blocks of [Retracting versions](release-process.md#85-retracting-versions) are on `main`.

The dry run of [section 4](#4-release-vx), step 3, is the last check before the first real run. It needs the release branch, the milestone and the notes, so it runs after the cut. A dry run checks none of the setup items above.

## 2. Dry runs

`DRY=1` writes nothing to origin and creates no tag, PR or dispatch, but it fetches from origin. To test a `release.yml` change, run `gh workflow run release.yml --ref main -f version=vX -f dry_run=true` on a pushed tag set.

## 3. Cut release-M.N

Skip this section for a patch.

1. Announce the freeze in `#panurus`. Say which feature branches wait for the cut.
2. Check the FSC pin ([Cutting a release branch](release-process.md#61-cutting-a-release-branch)). If needed, pin it first in a `chore(deps): pin FSC vA.B.C` PR.
3. Create the branch: `git fetch origin && git push origin origin/main:refs/heads/release-M.N`.
4. Create the label: `gh label create backport/release-M.N`.
5. Create the milestone: `gh api repos/LFDT-Panurus/panurus/milestones -f title=vM.N.0`.

RCs use the milestone `vM.N.0`.

## 4. Release vX

Run this section for each RC, for `vM.N.0` and for each patch.

Checklist first:

- No labelled `main` PR is still unbackported. Run `gh pr list --base main --state merged --label backport/release-M.N --limit 1000`, then check that each one is backported or unlabelled.
- The latest scheduled fuzz and CodeQL runs on `main` are green, or the release PR says why not.
- `make govulncheck` passes on `release-M.N`.

Steps:

1. Switch to the line: `git fetch origin && git switch -C release-M.N origin/release-M.N`.
2. Write the notes: `make changelog VERSION=vX DRY=1`, then `make changelog VERSION=vX`. Edit `docs/releases/vX.md`:
    - for `vM.N.0` after an RC, name the RC it follows and what changed since;
    - replace the TODO on an `FSC commit:` line with the reason;
    - add `## FSC breaking changes` if any;
    - for a patch, justify any dependency minor or `go` bump;
    - add `## Retractions` and the burned versions, if any.

    Leave the file uncommitted. To regenerate it, delete it and rerun. After the release PR merges, delete the local copy: the branch now holds the file, and the copy blocks `git switch`.

3. Open the release PR: `make release VERSION=vX DRY=1` (it ends with "Phases 0 and 1 passed"), then `make release VERSION=vX`. It opens the release PR with the notes.
4. A second maintainer approves the release PR. Rebase-merge it.
5. Tag and build: `make release VERSION=vX DRY=1` (it prints the tag set and the commit), then `make release VERSION=vX`. It tags, checks the proxy, runs the smoke test and builds the draft Release.
6. Review and publish the draft:
    - Check the assets, the notes, and the pre-release and latest flags. Fix them with `gh release edit vX`.
    - Publish soon. Until then, anyone with write access can publish another Release for the tag.
    - For a final version, close milestone `vX`: `gh api -X PATCH repos/LFDT-Panurus/panurus/milestones/<n> -f state=closed`. Create `vM.N.(P+1)`.
    - Post the Release link in `#panurus`. For a security release, post after the advisory.

## 5. Patch and security releases

A patch is [section 4](#4-release-vx) with `VERSION=vM.N.P`.

A security release:

1. Open a draft advisory and prepare the fix in its private fork. Run the full tests privately. Draft the notes text. Line up the approver.
2. On release day, push the fix branch from the private fork to your fork. Open the `main` PR. Label it `backport/release-M.N` for each line.
3. Merge it. Then open one backport PR per line ([Backports](release-process.md#5-backports)).
4. Run [section 4](#4-release-vx) on each line.
5. Publish the advisory after every line's Release is published.

## 6. End of life

1. Delete the label: `gh label delete backport/release-M.N --yes`.
2. Close the open PRs into `release-M.N` and the line's open milestone, with a comment.

## 7. If something fails

After any stop, rerun `make release VERSION=vX`. `DRY=1` shows the next action.

| Symptom | Action |
|---|---|
| A refusal before the tag push | Fix the cause and rerun. After a `SIGKILL` or a crash, run `git tag -d <tag set>`. Check `git ls-remote --tags origin`. |
| A flaky CI job on the release PR | Use "Re-run failed jobs". It does not change the tree. |
| The release PR needs changes, or its base moved | Fix by a normal PR into `release-M.N`. Run `gh pr close <n> --delete-branch`. Rerun. |
| The merged PR differs from the reviewed PR (head or tree), or the release is abandoned after the merge | Revert R, C, L (if present) and N with `git revert -s`, in one PR titled `[release-M.N] revert: chore(release): vX`. Rebase-merge it. Rerun with the same or the next VERSION and new notes. |
| Phase 3 timed out | Rerun. |
| `release.yml` failed | Run `gh release delete vX --yes` if a draft exists. Fix `release.yml` on `main` if needed. Rerun. As a last resort, run `gh release create vX --verify-tag --notes-file docs/releases/vX.md`, with `--prerelease` for an RC and `--latest=false` on an older line. Say in the notes that there are no binaries. |
| A burned version: a proxy hash mismatch, a SECURITY ERROR, a partial tag set, or a smoke test that fails again | Skip it. Release `rc.(K+1)` or `vM.N.(P+1)`. For `vM.N.(P+1)`, create its milestone. Run `make changelog` with `PREV=<last good version>`. Say in the notes that `vX` is burned. For a burned `vM.N.0`, pass the `PREV` of `vM.N.0`, close milestone `vM.N.0` and move its items to `vM.N.1` ([Patch releases](release-process.md#64-patch-releases)). If it is unusable, add `retract vX` to the `go.mod` of each module with a `vX` tag on `main`, and backport it before the next run ([Retracting versions](release-process.md#85-retracting-versions)). |
