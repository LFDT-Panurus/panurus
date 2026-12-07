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
    - [2.1 release-status.sh](#21-release-statussh)
    - [2.2 backport-status.sh](#22-backport-statussh)
    - [2.3 release-revert.sh](#23-release-revertsh)
    - [2.4 release-preflight.sh](#24-release-preflightsh)
    - [2.5 Exit codes](#25-exit-codes)
- [3. api-report.sh](#3-api-reportsh)
    - [3.1 Behaviour](#31-behaviour)
    - [3.2 Filters and blind spots](#32-filters-and-blind-spots)
    - [3.3 The apidiff PR job](#33-the-apidiff-pr-job)
- [4. changelog.sh](#4-changelogsh)
- [5. release.yml](#5-releaseyml)
- [6. go.mod checks](#6-gomod-checks)
- [7. Script tests](#7-script-tests)
- [8. The shared lib](#8-the-shared-lib)

## 1. release.sh

`make release` runs `ci/scripts/release.sh`. It runs Phases 0 to 4.

### 1.1 Inputs and environment

- `VERSION` (required) matches `^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$`. An RC must be `vM.N.0-rc.K`.
- `DRY=1` writes nothing to origin and creates no tag, PR or dispatch. It fetches from origin. From a fresh start it runs Phases 0 and 1 and prints the diff of each commit. Otherwise it prints the next action.
- `POLL_INTERVAL` (default 30), `POLL_TIMEOUT` (default 2100) and `DISPATCH_TIMEOUT` (default 120) are in seconds. They set the interval and the limit of the Phase 3 proxy poll, and the wait for the dispatched `release.yml` run to appear. A value that is not a positive integer is a usage error.
- `YES`, `RELEASE_PROXY` and `RELEASE_SUMDB` are test-only.
- Each error line of `release.sh` starts with `release.sh: phase <n>:`. The stderr of a failing `git` or `gh` call is printed as it is, before that line. [Exit codes](#25-exit-codes) gives the exit codes.
- Panurus modules resolve from a throwaway local clone in the steps that need unpublished versions. Nothing touches the user's git config or module cache.

### 1.2 Prompts

`release.sh` asks before:

- pushing `rel/vX` and opening its PR;
- deleting a leftover `rel/vX` branch with no open PR;
- the tag push;
- the dispatch of `release.yml` and `bom.yml`. One prompt covers both.

Any answer but `y` or `yes`, or end of input, stops it with exit 1. So Phases 2 to 4 need a person at a terminal. `YES=1` answers yes to every prompt. It is test-only: an agent or a script must not set it, because it approves each write for the person.

### 1.3 Phases

| Phase | Invariants |
|---|---|
| 0 | The [Phase 0 checks](#14-phase-0-checks) pass, in order. |
| 1 | In a temporary worktree, it builds D (the docs commit), L, C and R. C has no `replace` in `cmd/*`, builds with `-mod=readonly`, and its `cmd/*/go.sum` hashes match a clone of L. The full module graph of each `cmd/*` module of C resolves (`module-graph-check.sh`, as `go list -m all` in `bom.yml`); a third-party dependency that needs a `replace` fails here, because `go install …@vX` rejects a `go.mod` with a `replace`. The module graph of R resolves with the proxy and an empty module cache, as in CI (`module-graph-check.sh`). |
| 2 | It pushes `rel/vX` and opens the release PR into `release-M.N`, with the label `release`, the milestone `vM.N.P` (an RC uses `vM.N.0`) and the project `Panurus`, and the project Status `In Review`. The PR body has one line `D: <sha>`, `L: <sha>` (if present), `C: <sha>` and `R: <sha>` per commit. It exits. |
| 3 | The merged trees of C and R equal the reviewed trees. No tag of the tag set exists. It signs the tags (`git tag -s`) and pushes the tag set atomically. The proxy hashes equal a clone of C. Every tool installs with `go install`. |
| 4 | It dispatches `release.yml` from `main` and `bom.yml` on the tag `vX`, watches the `release.yml` run and prints the draft Release URL. A failed `bom.yml` dispatch prints a warning with the command to run by hand, and the release goes on. |

### 1.4 Phase 0 checks

Every run:

- the tools and the `gh` scopes `repo`, `workflow` and `project`;
- `user.signingkey` is set, because Phase 3 signs the tags with `git tag -s`;
- origin is `LFDT-Panurus/panurus`;
- `GOFLAGS`, `GOPRIVATE`, `GONOPROXY`, `GONOSUMDB` and `GOINSECURE` are unset;
- `origin/release-M.N` exists;
- `GOTOOLCHAIN` is pinned to the `go` line of the root `go.mod`, which needs three parts, such as `1.27.3`.

Fresh start only:

- the checkout is on `release-M.N`;
- the tree is clean, except an uncommitted `docs/releases/vX.md`;
- HEAD equals `origin/release-M.N`;
- the `Makefile` has one `GO_MODULES :=` line, and no entry is invalid or listed twice;
- every `go.mod` is in `GO_MODULES`, except the unreleased modules ([The shared lib](#8-the-shared-lib)), and declares its module path; from major 2 the path ends in `/vM`;
- `VERSION` is the next version of the line;
- after an RC, no Go change since that RC, outside the unreleased modules;
- no open release PR for another version;
- no `export-ignore` or `export-subst` in `.gitattributes`;
- the `version:` of `.goreleaser.yaml` equals `GORELEASER_CONFIG_VERSION` of `release.yml` on `origin/main`;
- the milestone `vM.N.P` (an RC uses `vM.N.0`) is open;
- FSC supports the FSC minor of the root `go.mod`. It warns on stderr, `release.sh: WARNING: release-M.N requires FSC vX, which FSC no longer supports (FSC supports vA.B and vC.D); line M.N gets no FSC fixes. ...`, and goes on: a patch of an older line keeps its FSC minor. When it cannot read the FSC tags, it warns `cannot check whether FSC supports vX`;
- last, `docs/releases/vX.md` exists and has at most `RELEASE_NOTES_MAX_BYTES` (125,000) bytes, the largest GitHub Release body.

### 1.5 Release commits

The subjects are exact. `release.sh`, `release-revert.sh` and `changelog.sh` find the commits by them.

| Commit | Subject |
|---|---|
| D | `docs(release): vX notes` |
| L | `chore(release): vX: bump library requires` |
| C | `chore(release): vX` |
| R | `chore(release): vX: restore replaces` |

After a revert and a rerun, a branch can hold several commits with one subject. The current commit is the newest that no later commit reverts. `vX` counts as reverted when a commit on `origin/release-M.N` says `This reverts commit <sha>` for the newest C of `vX`.

### 1.6 Resuming

`release.sh` checks these states in order and acts on the first match:

| State | Action |
|---|---|
| Some `vX` tags on origin, but not the whole tag set on one commit | Stop. `vX` is burned. |
| The whole tag set on origin, no GitHub Release | Rerun the Phase 3 proxy and smoke checks, then Phase 4. Phase 4 dispatches `release.yml` and `bom.yml` only when no `release.yml` run is active. |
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
make release-preflight
make release-status VERSION=vX
make backport-status LINE=M.N
make release-revert VERSION=vX [DRY=1]
```

Each target runs the script of the same name in `ci/scripts/`. `release-preflight`, `release-status` and `backport-status` are read-only.

### 2.1 release-status.sh

`make release-status VERSION=vX` runs `ci/scripts/release-status.sh`. It reports where the release of `vX` is, and the next action. It needs no checkout of `release-M.N`, accepts a dirty tree and builds nothing.

- It prints one line per item: `OK`, `NOT OK` with the fix, `INFO` for a fact, or `ERROR` for a failed query. The items are:
    - the line: origin, `origin/release-M.N`, its `go` line (three parts), and the next versions;
    - "Checks on main": the latest `nightly-fuzz.yml` and `codeql-analysis.yml` runs on `main`, `OK` on success, `NOT OK` on another conclusion, `INFO` when no run exists or it still runs;
    - the release PR and its checks;
    - each tag of the tag set, local and on origin;
    - the proxy hashes;
    - the GitHub Release: the pre-release flag and `checksums.txt`;
    - the latest `release.yml` run;
    - for the next step: the next version, no open release PR for another version, the milestone, the checkout and the notes.
- It ends with `STATE`, a row of [Resuming](#16-resuming), and `NEXT`, the next command.
- It queries the proxy only when origin has the whole tag set, and compares the hashes with a clone of the tagged commit. It does not check the asset hashes or the latest flag.
- It changes nothing on origin or GitHub, and no local branch, tag or file. It fetches `release-M.N` into `origin/release-M.N`, and the tag and PR refs into `FETCH_HEAD`.
- It repeats the state detection of `release.sh`. `TestDocStates` in `ci/scripts/tests/status` checks that each state it prints is a row of [Resuming](#16-resuming), and that each row has a test case.

### 2.2 backport-status.sh

`make backport-status LINE=M.N` runs `ci/scripts/backport-status.sh`. `LINE` matches `^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`.

- It reads the merged `main` PRs with the label `backport/release-M.N`, and the open PRs into `release-M.N`.
- A labelled PR is backported when a `(cherry picked from commit <sha>)` line on `origin/release-M.N` names its squash commit, or when that commit is an ancestor of the branch, because the PR merged before the cut.
- It prints `OK` for a backported PR. It prints `NOT OK` for a PR that is not backported, a PR with no squash commit, and each open PR into `release-M.N`. It prints `ERROR` for a failed query.
- When origin has no `release-M.N`, it prints `NOT OK  origin has no release-M.N` and stops.
- It changes nothing on origin or GitHub, and no local branch, tag or file. It fetches `release-M.N` into `origin/release-M.N`.

### 2.3 release-revert.sh

`make release-revert VERSION=vX [DRY=1]` runs `ci/scripts/release-revert.sh`. It prepares the revert PR of a merged release PR ([If something fails](release-guide.md#7-if-something-fails)). It never pushes.

- It finds D, L (if present), C and R of `vX` on `origin/release-M.N` by the subjects of [Release commits](#15-release-commits). For each, it takes the newest commit that no later commit reverts, and checks the order D, L, C, R.
- It creates the local branch `revert-vX` from `origin/release-M.N` and runs `git revert -s --no-edit` on R, C, L and D, in that order.
- It prints the next commands: `git push -u origin revert-vX`, and `gh pr create` with the title `[release-M.N] revert: chore(release): vX`, the label `release`, the milestone and the project `Panurus`.
- `DRY=1` runs the same checks, prints the commits and changes nothing.
- It refuses when origin is not `LFDT-Panurus/panurus`, the working tree is not clean, `revert-vX` exists, origin has no `release-M.N`, origin has a tag of `vX`, or D, C or R is missing or already reverted. A tagged version is never reverted: release a next version.
- On a conflict, it stops and prints how to continue or abort the revert.

### 2.4 release-preflight.sh

`make release-preflight` runs `ci/scripts/release-preflight.sh`. It checks [Before you start](release-guide.md#1-before-you-start) and [One-time setup](release-process.md#124-one-time-setup), and prints `OK`, `NOT OK` with the fix, or `CHECK` for an item it cannot verify. It is read-only.

- It checks that the four release rulesets are active by name, not their rules.
- It checks the rules that apply to `main` (squash only, `tests-ok` and `apidiff` required), the branch policy of the `release` environment, and the role of each Active Maintainer in `MAINTAINERS.md`.
- It checks the labels `release` and `breaking-change`, and `backport/release-M.N` for each `release-M.N` branch on origin.
- It checks `user.signingkey` and `gpg.format`, and signs a throwaway tag with them. For `gpg.format=ssh` it is NOT OK when that tag does not verify against `docs/development/allowed_signers`, and CHECK when `gpg.ssh.allowedSignersFile` is unset.
- It checks that the release tooling, the lib included, and `tests.yml` are on `origin/main`. The `tests.yml` check is a text match. It reads `origin/main` as fetched; run `git fetch origin` first.
- 2FA is a CHECK item unless the caller is an organization owner.
- It runs the dependency [license policy](license-policy.md) check: it builds the SBOMs with `ci/scripts/sbom-generate.sh` and runs `ci/scripts/license-check.sh`. This needs the network and `cyclonedx-gomod`, and takes about two minutes. A finding, or a missing `cyclonedx-gomod`, is NOT OK. `release.yml` runs the same check ([Release gate](license-policy.md#4-release-gate)).

### 2.5 Exit codes

The script tests check these codes. Run a script directly to get its code: through `make`, a failing script makes `make` exit 2.

| Script | 0 | 1 | 2 |
|---|---|---|---|
| `release.sh` | success or a planned stop | a failed check or a declined prompt | a usage error |
| `changelog.sh` | success | a failed check | a usage error |
| `api-report.sh` | the report is printed, with or without API changes, `apidiff-failed` records or removed modules | | a tool, setup or input error |
| `release-preflight.sh` | no item is NOT OK | an item is NOT OK | a usage error |
| `release-status.sh` | the report is complete | a query failed (`STATE unknown`) | a usage error |
| `backport-status.sh` | every labelled PR is backported, and no PR into the line is open | an item is NOT OK, or a query failed | a usage error |
| `release-revert.sh` | success | a refusal or a failed command | a usage error |

`release.sh` exits 130 on a signal.

## 3. api-report.sh

### 3.1 Behaviour

- It compares `git archive` copies of `BASE` and `HEAD`, so uncommitted changes take no part.
- On `release-M.N`, `BASE` defaults to `PREV` ([Version numbers](release-process.md#32-version-numbers)): the latest final tag of the line, else the highest final root tag below `vM.N.0`. Elsewhere `BASE` is required.
- It runs one pass per entry of `RELEASE_API_PASSES` ([The shared lib](#8-the-shared-lib)), on `GOOS=linux`. Today these are the default pass with `CGO_ENABLED=0`, and `-tags=pkcs11` with `CGO_ENABLED=1`. `TAGS` adds tags to every pass.
- `FORMAT=json` emits `[{module, package, kind, message, filtered}]`. The kinds are `incompatible`, `compatible`, `new-module`, `path-changed` and `apidiff-failed`.
- When apidiff fails on the base, the head or the diff of a pass, the module gets one `apidiff-failed` record. Its message is `apidiff failed on the <base|head|diff> of the <default|pkcs11> pass:`, then the last 20 lines of the error. The module's later passes are skipped, and the other modules are still reported. With `GITHUB_ACTIONS` set, stderr also gets a `::warning::` line.
- A removed module is a `GO_MODULES` entry at `BASE` that is not in `GO_MODULES` at `HEAD`, or a selected entry with no `go.mod` at `HEAD`. If it has a base, it gets an `incompatible` record with the message `module removed`. An entry dropped from `GO_MODULES` is reported whatever `MODULES` selects.
- It exits 2 on a missing tool, a bad input variable, a bad `GO_MODULES` at `HEAD` or `BASE`, a failed `git archive` or `jq`, or a selected module with no `go.mod` at `HEAD` and no base. A `BASE` with no `Makefile` or no `GO_MODULES` line lists no module and is not an error.

### 3.2 Filters and blind spots

| Problem | Handling |
|---|---|
| Mocks, fakes, `testutils`, the packages under `ci/scripts` (test code), and the `Test*` helpers of the modules in `RELEASE_REPORT_ONLY_MODULES` | The script filters them and collapses them in a `<details>` block. |
| A module path rename shows no changes | The script prints **MODULE PATH CHANGED**. |
| A false positive on a release branch | The `breaking-change` label ([Gates](release-process.md#92-gates)). |
| Tightened generic constraints are not reported | Review them by hand. |

### 3.3 The apidiff PR job

`apidiff.yml` runs on PRs into `main` and `release-*`, label changes included. It implements [Gates](release-process.md#92-gates). It sources the lib from `$GITHUB_WORKSPACE`.

- A changed module is a `GO_MODULES` directory with a changed file since the merge-base. A file belongs to the deepest such directory.
- The job writes the report to the job summary.
- **Into `main`:** it fails only on a setup error: the report step exits non-zero, or its output is not a JSON array.
- **Into `release-*`:** against the latest tag of the line, or the cut commit before the first tag, it fails on:
    - any unfiltered `apidiff-failed` record, with or without `breaking-change`;
    - any unfiltered `incompatible` record, `module removed` included, while the PR lacks `breaking-change`.
- The modules of `RELEASE_REPORT_ONLY_MODULES`, with or without a `/vM` suffix, block in no case.

## 4. changelog.sh

`ci/scripts/changelog.sh` takes `VERSION` (required), `PREV` and `DRY`.

- `PREV` defaults as in [Version numbers](release-process.md#32-version-numbers): for `vM.N.P` with `P > 0`, the latest final tag of the line reachable from HEAD; otherwise the highest final root tag below `vM.N.0`.
- When it picks `PREV` itself and `PREV` has no published GitHub Release, it prints `changelog.sh: WARNING: PREV vY has no published GitHub Release; if vY is burned, set PREV to the last published version`. An explicit `PREV` skips this check.
- It writes one file, `docs/releases/vX.md`. `DRY=1` prints it instead.
- It refuses to overwrite that file. Delete it to regenerate.
- HEAD must equal `origin/release-M.N`.
- It maps each commit since `PREV` to its PR and skips the release commits and their reverts.
- When apidiff cannot compare a module (`apidiff-failed`), that module's section says `**apidiff failed**: the API changes of this module are unknown.`, and the script prints `changelog.sh: WARNING: apidiff failed for <module>; its API changes are not in the notes`.

The `SECTIONS` table at the top of `changelog.sh` maps PR titles to sections, in output order. Today it holds:

| Section | PRs |
|---|---|
| Breaking changes | one line with the number of apidiff incompatible changes, PRs with the `breaking-change` label, and titles with `!` before the colon |
| Features | `feat` |
| Fixes | `fix` |
| Performance | `perf` |
| Docs | `docs` |
| CI/Build | `ci`, `build` |
| Dependencies | `chore(deps)`, `Bump*` |
| Other | anything else |

A PR whose body has a Compatibility heading (any level) gets a line `  - Compatibility: <first paragraph>` under its entry, in its section. A PR that breaks a wire format, a protocol or the stored data and has neither `!` in its title nor the label still needs a manual move to Breaking changes.

When FSC supports only its latest two minors and the FSC minor of the root `go.mod` is older, the note has a line `WARNING: FSC supports only vA.B and vC.D; line M.N gets no FSC fixes` after the `FSC:` line. `changelog.sh` reads the FSC tags with `gh api`. When it cannot read them, or the version is a `v0.0.0` pseudo-version, it prints `changelog.sh: WARNING: cannot check whether FSC supports <version>` and adds no line.

The template, without empty sections:

```
# vX

FSC: <version>
WARNING: FSC supports only ...   (only when FSC no longer supports the minor)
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

`release.yml` uploads the note as the GitHub Release body, which takes at most 125,000 characters. When the note is over 100,000 bytes (`COMPACT_BYTES`), which leaves too little room for the releaser's edits, `changelog.sh` prints `changelog.sh: the note is over 100000 bytes, too close to the 125000 of a GitHub Release body; it lists the API changes as counts per package`. Then each module lists a table of counts per package for its incompatible and compatible changes, and one count for the mocks and test helpers. The section starts with `The full report: \`make api-report BASE=PREV HEAD=vX\`.` If the note is still too large, it prints `changelog.sh: WARNING: the note has <n> bytes, over the 125000 of a GitHub Release body; shorten it, or make release refuses it`. Phase 0 of `release.sh` refuses a note over `RELEASE_NOTES_MAX_BYTES` (125,000) bytes. If your edits pass the cap, shorten the API lists by hand, for example to counts per package.

## 5. release.yml

Phase 4 dispatches it from `main`: `gh workflow run release.yml --ref main -f version=vX`. `release.yml` has no push trigger, because GitHub sends no push event when more than 3 tags are pushed at once. The input `dry_run` builds everything and creates no Release. It needs the tag `vX` on origin.

For the same reason, Phase 4 then dispatches `gh workflow run bom.yml --ref vX`. `bom.yml` uploads the SBOM and the CBOM as workflow artifacts. Its SBOM job is the reusable workflow `sbom.yml`, which `release.yml` also calls. The dispatch needs `workflow_dispatch` in the `bom.yml` of the tagged commit.

It guarantees:

- `version` matches the `VERSION` expression;
- `GITHUB_REF` is `refs/heads/main`;
- the checked-out commit is the commit of the tag `vX`;
- the `version:` of the tag's `.goreleaser.yaml` equals `GORELEASER_CONFIG_VERSION`; otherwise the step "Check the goreleaser config version" fails before the build;
- the dependency licenses of the tag meet the [license policy](license-policy.md); otherwise the step "Check dependency licenses" fails before the build;
- it creates a draft only, titled `Panurus vX`;
- outside a dry run, it refuses when a Release for `vX` exists.

The step "Compute the Release flags" sets the flags: an RC is a pre-release; a final version is latest only when it is the highest final root tag. The `build` job has `contents: read`. The `sbom` job calls `sbom.yml` on the tag and has `contents: read`. The `publish` job has `contents: write`, `id-token: write`, `attestations: write` and the environment `release`.

The `publish` job:

- downloads the SBOMs, copies `*.cdx.json` into `dist/` and appends their hashes to `checksums.txt`;
- installs cosign from the pin of the top-level `env` (`COSIGN_VERSION`, `COSIGN_SHA256`);
- signs `checksums.txt` keyless: `cosign sign-blob --bundle dist/checksums.txt.sigstore.json`;
- runs `cosign verify-blob` with the identity `https://github.com/LFDT-Panurus/panurus/.github/workflows/release.yml@refs/heads/main` before the upload;
- attests the build provenance of the files in `checksums.txt` with `actions/attest-build-provenance`;
- uploads the archives, the SBOMs, `checksums.txt` and the bundle.

A dry run builds `checksums.txt` with the SBOMs, and skips cosign and the attestation: keyless signing writes to the public transparency log. [Verifying a Release](verifying-releases.md) gives the consumer side.

The goreleaser pin is the top-level `env` of `release.yml`: `GORELEASER_VERSION`, `GORELEASER_SHA256` (of `goreleaser_Linux_x86_64.tar.gz`) and `GORELEASER_CONFIG_VERSION`. No job overrides them. The comment above the block gives the bump procedure. A new goreleaser major needs the `.goreleaser.yaml` change on every supported line first ([How a change reaches a line](release-process.md#133-how-a-change-reaches-a-line)).

## 6. go.mod checks

`make gomod-requires-check` (part of `make checks-fast`) checks the requires, replaces and `toolchain` lines of every tracked `go.mod`. [Internal requires](versioning.md#internal-requires) gives its rules.

## 7. Script tests

Go tests under `ci/scripts/tests/` run the scripts against a synthetic origin, with a fake `gh` and a `file://` proxy. Run them with `go test ./ci/scripts/... -timeout 30m`.

- Each Phase 0 refusal has a case.
- One case runs Phases 0 to 4 and checks the `cmd/*/go.sum` hashes against origin. It runs only with `RELEASE_E2E=1`.
- `ci/scripts/tests/status` runs `release-status.sh` in each state of [Resuming](#16-resuming), with an HTTP proxy that counts its requests.
- `ci/scripts/tests/backport` and `ci/scripts/tests/revert` cover `backport-status.sh` and `release-revert.sh`.
- `ci/scripts/tests/packaging` checks `.goreleaser.yaml` and `release.yml`. The builds must equal the main packages of the `cmd/*` modules in `GO_MODULES`, and no two builds share an id or a binary name. It also checks the goreleaser pin and the Release flags.
- A subtest name must not contain a comma: the proxy URL sits under `t.TempDir()`, and `GOPROXY` splits on commas.

## 8. The shared lib

Every release script, and the gate of `apidiff.yml`, sources `ci/scripts/lib/release-common.sh`. Sourcing it only defines variables and functions. It is the one source of truth for:

- the repository: `RELEASE_REPO`, `RELEASE_ROOT` and `RELEASE_ORIGIN_RE`;
- the version and subject expressions: `RELEASE_VERSION_RE`, `RELEASE_FINAL_RE`, `RELEASE_V_RE` and `RELEASE_SUBJECT_RE`;
- the modules: `RELEASE_UNRELEASED_MODULES` (outside `GO_MODULES`, never released), `RELEASE_REPORT_ONLY_MODULES` (in `GO_MODULES`, report-only in the API gates) and `RELEASE_API_PASSES` (the passes of `api-report.sh`, as `<build tags>:<CGO_ENABLED>`);
- the GitHub names: `RELEASE_LABEL`, `RELEASE_BREAKING_LABEL`, `RELEASE_BACKPORT_LABEL_PREFIX`, `RELEASE_PROJECT`, `RELEASE_CHANNEL`, `RELEASE_ENVIRONMENT`, `RELEASE_RULESETS`, `RELEASE_FUZZ_WORKFLOW` and `RELEASE_CODEQL_WORKFLOW`.

Its functions:

- `release_parse_go_modules` reads `GO_MODULES` from the `Makefile`. It joins lines that end in a backslash, drops comments, and applies one `GO_MODULES :=` line and any `GO_MODULES +=` lines. It refuses no `:=` line, two `:=` lines, an empty list, an invalid entry and a duplicate entry.
- `release_modpath` gives the module path of an entry; from major 2 it ends in `/vM`.
- `release_is_unreleased`, `release_is_tool` (a `cmd/*` entry) and `release_is_library` classify an entry.
- `release_current_commit` finds the current release commit with a subject, as [Release commits](#15-release-commits) defines it.
- `release_prev` computes `PREV`.

`release.yml` has copies of the version expression. `TestReleaseWorkflowVersionRegex` checks that they agree with the lib.
