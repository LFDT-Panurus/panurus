# Releasing a Version: Step by Step

This page gives every command of a Panurus release. The [Release Process](release-process.md) gives the policy. [Release Scripts and Workflows](release-scripts.md) specifies the scripts.

Worked examples:

- [v0.29.0 without an RC](release-examples/v0.29.0.md): the first release of this process.
- [v0.30.0 through rc.1](release-examples/v0.30.0-rc.1.md): an RC, then the final version.
- [v1.0.0 without an RC](release-examples/v1.0.0.md): a new major.

The commands use these placeholders:

| Placeholder | Meaning | Example |
|---|---|---|
| `M.N` | The line: major `M`, minor `N` | `0.29` |
| `P` | The patch number | `1` in `v0.29.1` |
| `K` | The RC number | `2` in `v0.29.0-rc.2` |
| `vX` | The version to release | `v0.29.0-rc.1`, `v0.29.0`, `v0.29.1` |
| `PREV` | The previous release, never an RC ([Version numbers](release-process.md#32-version-numbers)) | `v0.28.0` |
| `<n>` | A PR or milestone number, as the step says | `2706` |

## Glossary

- **Line**: one `M.N`. It is released from the branch `release-M.N`.
- **Cut commit**: the `main` commit that `release-M.N` starts from.
- **Tag set**: the tags of one version, one per `GO_MODULES` entry: `vX` for the root module, `<dir>/vX` for the others.
- **Release PR**: the PR `chore(release): vX` that `make release` opens into `release-M.N`.
- **Release commits**: the commits of the release PR ([The release commits](release-process.md#34-the-release-commits)):
    - **D**, the docs commit: it adds `docs/releases/vX.md`;
    - **L**: it bumps the library requires (optional);
    - **C**: the tagged commit;
    - **R**: it restores the replaces.
- **Phases**: `release.sh` runs Phases 0 to 4 ([Phases](release-scripts.md#13-phases)). Phase 0 checks, 1 builds the commits, 2 opens the release PR, 3 tags and verifies, 4 builds the draft Release.
- **Burned**: a version that cannot be released, for example after a partial tag push. It is skipped forever ([If vX is burned](#71-if-vx-is-burned)).

## Table of Contents

- [Glossary](#glossary)
- [1. Before you start](#1-before-you-start)
- [2. Dry runs](#2-dry-runs)
- [3. Cut release-M.N](#3-cut-release-mn)
- [4. Release vX](#4-release-vx)
- [5. Patch and security releases](#5-patch-and-security-releases)
- [6. End of life](#6-end-of-life)
- [7. If something fails](#7-if-something-fails)
    - [7.1 If vX is burned](#71-if-vx-is-burned)

## 1. Before you start

Run `make release-preflight`. It prints `OK`, `NOT OK` with the fix, or `CHECK` for an item to check by hand. It changes nothing. Its first group checks your machine:

- You have the Maintain or Admin role ([Roles](release-process.md#2-roles)).
- `gh` has the `repo`, `workflow` and `project` scopes: `gh auth refresh -s workflow,project`.
- origin is `LFDT-Panurus/panurus`: `git remote get-url origin`.
- `GOFLAGS`, `GOPRIVATE`, `GONOPROXY`, `GONOSUMDB` and `GOINSECURE` are unset, in the shell and in `go env -w`. If a shell rc file sets one, every new shell sets it again. Remove it there, or run each release command with `env -u <name>`, for example `env -u GOPRIVATE make release VERSION=vX`. Type the `env -u` prefix in the command. Do not store it in a variable (`E="env -u GOPRIVATE"; $E make release ...`): zsh does not split the variable into words, and the command fails.
- The tools are installed: `make install-tools`.
- A second maintainer is available to approve the release PR.
- You can sign tags: `user.signingkey` is set, and `gpg.format` is `ssh` for an SSH key. Your public key is in `docs/development/allowed_signers` ([Verifying a Release](verifying-releases.md#2-verify-the-tag-author)).

Its second group, "First-release setup", checks the one-time Admin setup of [One-time setup](release-process.md#124-one-time-setup). If an item there is NOT OK, ask an Admin. You do not fix it during a release.

[Release vX](#4-release-vx), step 1, gives the checks for one version.

## 2. Dry runs

`DRY=1` is optional. It writes nothing to origin and creates no tag, PR or dispatch, but it fetches from origin. It shows what the next real run does.

Use it for the first release, and after a change of `release.sh`. Otherwise, run each step once without `DRY=1`: the real run asks `[y/N]` before each write to origin ([Prompts](release-scripts.md#12-prompts)).

`release.yml` can be tested only with a tag that is already released, for example `PREV`:

```bash
gh workflow run release.yml --ref main -f version=PREV -f dry_run=true
```

The tag needs `.goreleaser.yaml` and `docs/releases/PREV.md`. So before the first release of this process, no tag can test `release.yml`.

## 3. Cut release-M.N

Skip this section for a patch.

1. Announce the freeze in `#panurus`. Say which feature branches wait for the cut.
2. Check the FSC pin on `main`:

    ```bash
    git fetch origin && git show origin/main:go.mod | grep 'hyperledger-labs/fabric-smart-client '
    ```

    It passes when the version is `vA.B.C`, with no pseudo-version suffix, and `A.B` is one of FSC's latest two minors ([Cutting a release branch](release-process.md#61-cutting-a-release-branch)). List the FSC releases with `gh release list --repo hyperledger-labs/fabric-smart-client`. If it fails, pin FSC first in a `chore(deps): pin FSC vA.B.C` PR on `main`.
3. Create the branch: `git push origin origin/main:refs/heads/release-M.N`.
4. Create the label: `gh label create backport/release-M.N`.
5. Create the milestone: `gh api repos/LFDT-Panurus/panurus/milestones -f title=vM.N.0`.

RCs use the milestone `vM.N.0`.

## 4. Release vX

Run this section for each RC, for `vM.N.0` and for each patch.

1. Switch to the line and check it:

    ```bash
    git fetch origin && git switch -C release-M.N origin/release-M.N
    make release-status VERSION=vX
    make backport-status LINE=M.N
    make govulncheck
    ```

    - `release-status` reports the line, the `go` line, the next versions, the milestone and any other open release PR. Its "Checks on main" group gives the latest fuzz and CodeQL runs on `main` ([release-status.sh](release-scripts.md#21-release-statussh)).
    - `backport-status` lists the labelled `main` PRs that are not on `release-M.N`, and the open PRs into it ([backport-status.sh](release-scripts.md#22-backport-statussh)). Backport each one, or a maintainer removes its label.
    - `govulncheck` passes on the checkout.

    A red fuzz or CodeQL run on `main` does not block. Say why in the release PR. The CodeQL check that blocks is the required `Analyze` check on the release PR into `release-M.N`. To see the runs on `main` by hand:

    ```bash
    gh run list --repo LFDT-Panurus/panurus --workflow nightly-fuzz.yml --branch main --limit 1
    gh run list --repo LFDT-Panurus/panurus --workflow codeql-analysis.yml --branch main --limit 1
    ```

2. Write the notes: `make changelog VERSION=vX`. It writes `docs/releases/vX.md`. Edit that file:
    - for `vM.N.0` after an RC, name the RC it follows and what changed since;
    - replace the TODO on an `FSC commit:` line with the reason;
    - add `## FSC breaking changes` if any;
    - for a patch, justify any dependency minor or `go` bump;
    - add `## Retractions` and the burned versions, if any;
    - links to files of the repository: use `blob/release-M.N/...` or `blob/main/...`. A link to `blob/vX/...` returns 404 until the tag push, and `linkspector` fails the release PR on it;
    - check the `FSC:` line. If the note says `WARNING: FSC supports only ...`, the line gets no FSC fixes. Say so in the release PR, or bump FSC on `release-M.N` first ([Support window](release-process.md#66-support-window-and-end-of-life));
    - `make changelog` lists in `## Breaking changes` the PRs with the `breaking-change` label, and shows the first paragraph of a Compatibility section under each PR. Add to `## Breaking changes` each PR that breaks a wire format, a protocol or the stored data without `!` in its title. Its PR body says so, for example in a Compatibility section.

    Leave the file uncommitted. Keep a copy of your edits outside the repository, for example `cp docs/releases/vX.md ~/vX.md`. `make changelog` refuses to overwrite the file. To regenerate it, delete it and rerun, then reapply your edits from the copy. Regenerating loses every edit in the file.

    If `make changelog` prints `WARNING: PREV ... has no published GitHub Release`, `PREV` may be burned. See [If vX is burned](#71-if-vx-is-burned).

3. Open the release PR: `make release VERSION=vX`. It checks, builds D, L, C and R, then asks before it pushes `rel/vX` and opens the release PR with the notes. Run it in an interactive terminal: without one, each `[y/N]` reads end of input and declines. An agent or a script can run `make release ... DRY=1`, the `release-*` and `*-status` targets and `make changelog`. It cannot run Phase 2 or Phases 3 and 4: a person answers the prompts. The script also sets the Status of the release PR to `In Review`.
4. Wait for the required checks. A second maintainer approves the release PR. Rebase-merge it with the GitHub button, never with the Mergify queue: the queue squash-merges. Then delete the local notes: `rm docs/releases/vX.md`. The branch now holds the file, and the untracked copy blocks `git switch`.
5. Tag and build: `make release VERSION=vX`. It prints the tag set and the commit C, then asks before the tag push. It checks the proxy, runs the smoke test and asks before it dispatches `release.yml` and `bom.yml`. It ends with the draft Release URL. If the `bom.yml` dispatch fails, run the command that the warning prints.

    This step can take 40 minutes: the proxy check waits up to 35 minutes. Keep the terminal open. If the run stops after the tag push, for example on Ctrl-C or a lost connection, rerun the same command. It resumes at the proxy check.

6. Review and publish the draft:
    - Check the assets and the notes.
    - Check the flags. The `release.yml` log of the step "Compute the Release flags" prints them, for example `final=true latest=true`. Fix a flag with `gh release edit vX`.

        | Release | Pre-release | Latest |
        |---|---|---|
        | An RC | yes | no |
        | A final version that is the highest final root tag | no | yes |
        | Any other final version, for example a patch on an older line | no | no |

    - Publish soon. Until then, anyone with write access can publish another Release for the tag.
    - For a final version, close milestone `vX` and create the next one:

        ```bash
        n=$(gh api 'repos/LFDT-Panurus/panurus/milestones?state=open' --jq '.[] | select(.title == "vX") | .number')
        gh api -X PATCH "repos/LFDT-Panurus/panurus/milestones/$n" -f state=closed
        gh api repos/LFDT-Panurus/panurus/milestones -f title=vM.N.(P+1)
        ```

    - Post the Release link in `#panurus`. For a security release, post after the advisory.

## 5. Patch and security releases

A patch is [section 4](#4-release-vx) with `VERSION=vM.N.P`.

A security release:

1. Open a draft advisory on GitHub and create its private fork. Prepare the fix there:

    ```bash
    gh repo clone LFDT-Panurus/panurus-ghsa-<id>
    cd panurus-ghsa-<id>
    git switch -c <fix-branch>
    ```

    Run the tests in the clone: `make unit-tests`, and the integration targets that cover the fix, for example `make integration-tests-dlog-fabric-t1`. Draft the notes text in the advisory. Line up the approver.
2. On release day, push the fix branch to your fork and open the `main` PR:

    ```bash
    git remote add fork https://github.com/<your-user>/panurus.git
    git push fork <fix-branch>
    gh pr create --repo LFDT-Panurus/panurus --base main --head <your-user>:<fix-branch>
    ```

    Label it `backport/release-M.N` for each affected line.
3. Merge it. Then open one backport PR per line ([Steps](release-process.md#53-steps)).
4. Run [section 4](#4-release-vx) on each line, after its backport merges. `make changelog` then lists the backport. Paste the drafted text into `docs/releases/vX.md`.
5. Publish the advisory after every line's Release is published.

## 6. End of life

1. Delete the label: `gh label delete backport/release-M.N --yes`.
2. Close the open PRs into `release-M.N`:

    ```bash
    for n in $(gh pr list --repo LFDT-Panurus/panurus --base release-M.N --state open --json number --jq '.[].number'); do
      gh pr close "$n" --repo LFDT-Panurus/panurus --comment "release-M.N reached its end of life"
    done
    ```

3. Close the open milestone of the line, as in [section 4](#4-release-vx), step 6.
4. If [`SECURITY.md`](../../SECURITY.md) names the supported lines, update it by a PR on `main`.

## 7. If something fails

After any stop, run `make release-status VERSION=vX`. It needs no checkout. It prints the state and the next command (`NEXT`). Then fix the cause and rerun `make release VERSION=vX`.

| Symptom | Action |
|---|---|
| A refusal before the tag push | Fix the cause and rerun. |
| The run was killed (`SIGKILL`, a crash) before the tag push | Delete the local tags and the leftovers, then rerun. See the block below this table. |
| A flaky CI job on the release PR | Use "Re-run failed jobs". It does not change the tree. |
| The release PR needs changes, or its base moved. Phase 0 prints `release PR #<n> is stale` | Fix by a normal PR into `release-M.N`. Then regenerate the notes and rerun. See the block below this table. |
| The merged PR differs from the reviewed PR (head or tree), or the release is abandoned after the merge | Run `make release-revert VERSION=vX`. It creates the local branch `revert-vX` with the reverts of R, C, L and D, and prints the push and `gh pr create` commands. Run them. A second maintainer approves the PR. Rebase-merge it. Then start again at [section 4](#4-release-vx), step 1, with the same or the next version and new notes ([release-revert.sh](release-scripts.md#23-release-revertsh)). |
| Phase 3 timed out | Rerun. |
| `release.yml` failed | Run `gh release delete vX --yes` if a draft exists. Fix `release.yml` on `main` if needed. Rerun. As a last resort, run `gh release create vX --verify-tag --notes-file docs/releases/vX.md`, with `--prerelease` for an RC and `--latest=false` on an older line. Say in the notes that there are no binaries. If the failure came after `Sign checksums.txt`, the public transparency log keeps that signature and the attestation. They cannot be deleted. The rerun signs again and adds new entries. The old entries are harmless: the `checksums.txt` in the final Release is the one to trust ([Verifying a Release](verifying-releases.md#12-the-signature-of-checksumstxt)). |
| A burned version: a proxy hash mismatch, a `SECURITY ERROR`, a partial tag set, or a smoke test that fails again | Follow [If vX is burned](#71-if-vx-is-burned). |

After a killed run, before the tag push:

```bash
for t in $(git tag -l 'vX' '*/vX'); do git tag -d "$t"; done
git ls-remote --tags origin vX    # expect no output: no tag was pushed
git worktree prune
ls -d "${TMPDIR:-/tmp}"/release.*  # remove the directories of the killed run
```

If `git ls-remote` prints tags, the push happened. Rerun `make release VERSION=vX` instead.

For a stale release PR, after the fix merges:

```bash
gh pr close <n> --delete-branch
git fetch origin && git switch -C release-M.N origin/release-M.N
rm docs/releases/vX.md
make changelog VERSION=vX
```

Reapply your edits from the copy of step 2, then rerun `make release VERSION=vX`.

### 7.1 If vX is burned

A burned version is never released. Release the next version instead. Phase 0 accepts only the next version of the line, so `make release-status VERSION=vX` names it.

`make changelog` picks `PREV` from the tags. A burned version has tags but no published Release. When `PREV` has no published Release, `make changelog` prints `WARNING: PREV vY has no published GitHub Release; ...`. Then pass the right `PREV` by hand.

**A burned RC, `vM.N.0-rc.K`:**

1. Release `vM.N.0-rc.(K+1)` with [section 4](#4-release-vx). The milestone stays `vM.N.0`.
2. In the notes, say that `vM.N.0-rc.K` is burned. `PREV` needs no change.

**A burned `vM.N.0`:**

1. Release `vM.N.1` with the same content. The patch rules do not apply to it ([Patch releases](release-process.md#64-patch-releases)).
2. Create the milestone `vM.N.1`. Move the open items of `vM.N.0` to it, then close `vM.N.0`:

    ```bash
    gh api repos/LFDT-Panurus/panurus/milestones -f title=vM.N.1
    for n in $(gh issue list --repo LFDT-Panurus/panurus --milestone vM.N.0 --state open --json number --jq '.[].number'); do
      gh issue edit "$n" --repo LFDT-Panurus/panurus --milestone vM.N.1
    done
    for n in $(gh pr list --repo LFDT-Panurus/panurus --search 'milestone:vM.N.0' --state open --json number --jq '.[].number'); do
      gh pr edit "$n" --repo LFDT-Panurus/panurus --milestone vM.N.1
    done
    ```

    Then close `vM.N.0` as in [section 4](#4-release-vx), step 6.
3. Write the notes with the `PREV` of `vM.N.0`: `make changelog VERSION=vM.N.1 PREV=<PREV of vM.N.0>`. Say that `vM.N.0` is burned.

**A burned patch, `vM.N.P`:**

1. Release `vM.N.(P+1)`.
2. Create its milestone, move the open items of `vM.N.P` and close `vM.N.P`, as for a burned `vM.N.0`.
3. Write the notes with the last published version of the line as `PREV`: `make changelog VERSION=vM.N.(P+1) PREV=<last published vM.N.*>`. Say that `vM.N.P` is burned.

**In every case**, if the burned version is unusable, retract it: add `retract vX` to the `go.mod` of each module with a `vX` tag, by a PR on `main`, and backport it before the next run ([Retracting versions](release-process.md#85-retracting-versions)).
