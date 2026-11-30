# Release Scripts and Workflows

This page is the contract of the scripts and workflows that run a Panurus release. The [Release Process](release-process.md) gives the policy. [Releasing a Version: Step by Step](release-guide.md) gives the commands.

## Table of Contents

- [1. release.sh](#1-releasesh)
    - [1.1 Inputs and environment](#11-inputs-and-environment)
    - [1.2 Prompts](#12-prompts)
    - [1.3 Phases](#13-phases)
    - [1.4 Phase 0 checks](#14-phase-0-checks)
    - [1.5 Release commits](#15-release-commits)
    - [1.6 Resuming](#16-resuming)
- [2. Make targets](#2-make-targets)
- [3. api-report.sh](#3-api-reportsh)
    - [3.1 Behaviour](#31-behaviour)
    - [3.2 Filters and blind spots](#32-filters-and-blind-spots)
    - [3.3 The apidiff PR job](#33-the-apidiff-pr-job)
- [4. changelog.sh](#4-changelogsh)
- [5. release.yml](#5-releaseyml)
- [6. check-gomod.sh](#6-check-gomodsh)
- [7. Script tests](#7-script-tests)

## 1. release.sh

`make release` runs `ci/scripts/release.sh`. It runs Phases 0 to 4.

### 1.1 Inputs and environment

- `VERSION` (required) matches `^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$`. An RC must be `vM.N.0-rc.K`.
- `DRY=1` writes nothing to origin and creates no tag, PR or dispatch. It fetches from origin. From a fresh start it runs Phases 0 and 1 and prints the diff of each commit. Otherwise it prints the next action.
- `YES`, `RELEASE_PROXY` and `RELEASE_SUMDB` are test-only.
- It exits 0 on success or at a planned stop, 1 on a failed check or a declined prompt, 2 on a usage error, and 130 on a signal. Each error line starts with `release.sh: phase <n>:`.
- Panurus modules resolve from a throwaway local clone in the steps that need unpublished versions. Nothing touches the user's git config or module cache.

### 1.2 Prompts

`release.sh` asks before:

- pushing `rel/vX` and opening its PR;
- deleting a leftover `rel/vX` branch with no open PR;
- the tag push;
- the dispatch of `release.yml`.

Any answer but `y` or `yes` stops it with exit 1.

### 1.3 Phases

| Phase | Invariants |
|---|---|
| 0 | The [Phase 0 checks](#14-phase-0-checks) pass, in order. |
| 1 | In a temporary worktree, it builds N (the notes), L, C and R. C has no `replace` in `cmd/*`, builds with `-mod=readonly`, and its `cmd/*/go.sum` hashes match a clone of L. |
| 2 | It pushes `rel/vX` and opens the release PR into `release-M.N`, with the label `release`, the milestone `vM.N.P` (an RC uses `vM.N.0`) and the project `Panurus`. It exits. |
| 3 | The merged trees of C and R equal the reviewed trees. No tag of the tag set exists. It pushes the tag set atomically. The proxy hashes equal a clone of C. Every tool installs with `go install`. |
| 4 | It dispatches `release.yml` from `main`, watches the run and prints the draft Release URL. |

### 1.4 Phase 0 checks

Every run:

- the tools and the `gh` scopes `repo`, `workflow` and `project`;
- origin is `LFDT-Panurus/panurus`;
- `GOFLAGS`, `GOPRIVATE`, `GONOPROXY`, `GONOSUMDB` and `GOINSECURE` are unset;
- `origin/release-M.N` exists;
- `GOTOOLCHAIN` is pinned to the `go` line of the root `go.mod`.

Fresh start only:

- the checkout is on `release-M.N`;
- the tree is clean, except an uncommitted `docs/releases/vX.md`;
- HEAD equals `origin/release-M.N`;
- every `go.mod` is in `GO_MODULES` (except `tools/go.mod` and `cmd/profiler/go.mod`), with the right `module` line;
- `VERSION` is the next version of the line;
- after an RC, no Go change since that RC (`tools/` excluded);
- no open release PR for another version;
- no `export-ignore` or `export-subst` in `.gitattributes`;
- the milestone `vM.N.P` (an RC uses `vM.N.0`) is open;
- last, `docs/releases/vX.md` exists.

### 1.5 Release commits

The subjects are exact. `release.sh` and `changelog.sh` find the commits by them.

| Commit | Subject |
|---|---|
| N | `docs(release): vX notes` |
| L | `chore(release): vX: bump library requires` |
| C | `chore(release): vX` |
| R | `chore(release): vX: restore replaces` |

After a revert and a rerun, a branch can hold several commits with one subject. The current commit is the newest that no later commit reverts. `vX` counts as reverted when a commit on `origin/release-M.N` says `This reverts commit <sha>` for the newest C of `vX`.

### 1.6 Resuming

`release.sh` checks these states in order and acts on the first match:

| State | Action |
|---|---|
| Some `vX` tags on origin, but not the whole tag set on one commit | Stop. `vX` is burned. |
| The whole tag set on origin, no GitHub Release | Rerun the Phase 3 proxy and smoke checks, then Phase 4. |
| Draft Release exists | Print the publish reminder. Exit. |
| Release published | Print `vX complete`. Exit. |
| Release PR merged, `vX` reverted | Start at Phase 0. |
| Release PR merged, no tags | Phase 3. |
| Release PR open, base and head unchanged | Print the PR URL. Exit. |
| Release PR open, base or head changed | Stop. Print `gh pr close <n> --delete-branch`. |
| No release PR, or it was closed unmerged | Start at Phase 0. |

## 2. Make targets

```bash
make api-report [BASE=…] [HEAD=…] [MODULES=…] [TAGS=…] [FORMAT=md|json]
make changelog  VERSION=vX [PREV=…] [DRY=1]
make release    VERSION=vX [DRY=1]
make check-gomod [DRY=1]
make release-preflight
```

Through `make`, any script failure exits 2, and `make` prints `make: *** [<target>] Error 1`. Run the script directly to get its own exit code.

`release-preflight` runs `ci/scripts/release-preflight.sh`. It checks [Before you start](release-guide.md#1-before-you-start) and prints `OK`, `NOT OK` with the fix, or `CHECK` for an item it cannot verify. It is read-only. It exits 1 when an item is NOT OK. It checks that the rulesets are active by name, not their rules.

## 3. api-report.sh

### 3.1 Behaviour

- It compares `git archive` copies of `BASE` and `HEAD`, so uncommitted changes take no part.
- On `release-M.N`, `BASE` defaults to `PREV` ([Version numbers](release-process.md#32-version-numbers)). Elsewhere `BASE` is required.
- It runs two passes on `GOOS=linux`: the default one with `CGO_ENABLED=0`, and one with `-tags=pkcs11`. `TAGS` adds tags to both.
- `FORMAT=json` emits `[{module, package, kind, message, filtered}]`.
- It exits 0, or 2 on a tool or input error.

### 3.2 Filters and blind spots

| Problem | Handling |
|---|---|
| Mocks, fakes, `testutils` and `integration` `Test*` helpers | The script filters them and collapses them in a `<details>` block. |
| A module path rename shows no changes | The script prints **MODULE PATH CHANGED**. |
| A false positive on a release branch | The `breaking-change` label ([Gates](release-process.md#92-gates)). |
| Tightened generic constraints are not reported | Review them by hand. |

### 3.3 The apidiff PR job

`apidiff.yml` runs on PRs into `main` and `release-*`, label changes included. It implements [Gates](release-process.md#92-gates).

- A changed module is a `GO_MODULES` directory with a changed file since the merge-base. A file belongs to the deepest such directory.
- The job writes the report to the job summary.
- **Into `main`:** it never fails.
- **Into `release-*`:** it fails on any incompatible change outside `integration`, against the latest tag of the line, or the cut commit before the first tag, while the PR lacks `breaking-change`.

## 4. changelog.sh

`ci/scripts/changelog.sh` takes `VERSION` (required), `PREV` and `DRY`. `PREV` defaults as in [Version numbers](release-process.md#32-version-numbers).

- It writes one file, `docs/releases/vX.md`. `DRY=1` prints it instead.
- It refuses to overwrite that file. Delete it to regenerate.
- HEAD must equal `origin/release-M.N`.
- It maps each commit since `PREV` to its PR and skips the release commits and their reverts.

| Section | PRs |
|---|---|
| Breaking changes | apidiff incompatible changes, and titles with `!` before the colon |
| Features | `feat` |
| Fixes | `fix` |
| Performance | `perf` |
| Docs | `docs` |
| CI/Build | `ci`, `build` |
| Dependencies | `chore(deps)`, `Bump*` |
| Other | anything else |

The template, without empty sections:

```
# vX

FSC: <version>
FSC commit: <sha> (TODO: reason)   (only when FSC is a pseudo-version)
Go: <version>

## Breaking changes
## Features
## Fixes
## Performance
## Docs
## CI/Build
## Dependencies
## Other
## API changes per module
```

The releaser adds `FSC breaking changes`, `Retractions` and an upgrade guide link by hand.

## 5. release.yml

Phase 4 dispatches it from `main`: `gh workflow run release.yml --ref main -f version=vX`. It has no push trigger, because GitHub sends no push event when more than 3 tags are pushed at once. The input `dry_run` builds everything and creates no Release. It needs the tag `vX` on origin.

It guarantees:

- `version` matches the `VERSION` expression;
- `GITHUB_REF` is `refs/heads/main`;
- the checked-out commit is the commit of the tag `vX`;
- it creates a draft only;
- outside a dry run, it refuses when a Release for `vX` exists.

The `build` job has `contents: read`. The `publish` job has `contents: write` and the environment `release`.

## 6. check-gomod.sh

`make check-gomod` checks that each `GO_MODULES` module has a local `replace` for every Panurus module it requires, that no Panurus require is `v0.0.0` or `v0.0.0-*`, and that no `go.mod` has a `toolchain` line.

## 7. Script tests

Go tests under `ci/scripts/tests/` run the scripts against a synthetic origin, with a fake `gh` and a `file://` proxy. Each Phase 0 refusal has a case. One case runs Phases 0 to 4 and checks the `cmd/*/go.sum` hashes against origin; it runs only with `RELEASE_E2E=1`. `TestCheckGomod` in `ci/scripts/tests/apireport` covers `check-gomod`.
