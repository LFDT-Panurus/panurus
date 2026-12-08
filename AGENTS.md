# Panurus

> **Performance Tip**: Use `Ctrl+F` to jump to sections using anchor links (e.g., `#building-and-running`)

## 🚀 Quick Reference Commands

### Testing
- `make unit-tests` - Run unit tests
- `make unit-tests-race` - Unit tests with race detector
- `make unit-tests-main` - One module (targets in `unit-tests.mk`); add `RACE=1` for race
- `make integration-tests-fabtoken-fabric-t1` - Fabtoken integration tests
- `make integration-tests-dlog-fabric-t1 TEST_FILTER="T1"` - ZK integration tests with T1 filter

### Development & CI Preparation
- `make fmt` - Format code using gofmt
- `make lint` - Check code style
- `make lint-auto-fix` - Auto-fix linting issues (recommended pre-commit)
- `make install-tools` - Install development dependencies
- `make checks` - Run all pre-CI checks (license, fmt, vet, etc.)
- `make api-surface-check` - Check that no public signature names an `internal/` type and that the exported surface matches the baselines in `ci/apisurface` (`make api-surface-baseline` rewrites them; [details](docs/development/api-surface.md)). Part of `make checks-heavy`.
- `make protos-breaking` - Detect backward-incompatible protobuf changes vs. a base ref (defaults to local `main`, or on `release-X.Y` to its last `vX.Y.Z` tag, else that branch's tip; override with `BUF_BREAKING_AGAINST=".git#ref=origin/main"`). PR-only in CI; not part of `make checks`.
- `make download-fabric` - Download Fabric binaries
- `make docker-images` - Prepare Docker images
- `make testing-docker-images` - Prepare test Docker images

### Release
- `make release VERSION=vX.Y.Z DRY=1` - Dry-run the release ([docs/development/release-guide.md](docs/development/release-guide.md)). Agents run `make release` or `ci/scripts/release.sh` only with `DRY=1`.
- `make api-report BASE=<ref>` - Report API changes per module.
- `make release-preflight` - Check the release prerequisites (read-only).
- `make release-status VERSION=vX.Y.Z` - Report the state of a release and the next command (read-only).
- `make backport-status LINE=M.N` - Report the labelled main PRs not yet backported to `release-M.N`, and the open PRs into it (read-only).
- `make release-revert VERSION=vX.Y.Z DRY=1` - Show the merged release commits to revert; without `DRY=1` it creates the local branch `revert-vX.Y.Z` with the reverts. It never pushes.
- `make changelog VERSION=vX.Y.Z DRY=1` - Print the release notes; without `DRY=1` it writes `docs/releases/vX.md`.
- `make gomod-requires-check` - Check the Panurus requires, local replaces and `toolchain` lines in `go.mod` files.

### Maintenance
- `make clean` - Remove build artifacts
- `make clean-all-containers` - Remove Docker containers
- `make tidy` - Synchronize Go dependencies
- `make api-surface-baseline` - Rewrite the API-surface baselines in `ci/apisurface` after an intended change; commit them with the code
- `go generate ./...` - Generate mocks

## 🔧 Development Workflow

### 1. Setup (One-time)
```bash
make install-tools
make download-fabric
export FAB_BINS=$PWD/../fabric/bin
make docker-images
make testing-docker-images
```

### 2. Daily Development
```bash
# Code quality
make lint-auto-fix
make checks

# Testing
make unit-tests          # Standard
make unit-tests-race     # With race detection
make integration-tests-fabtoken-fabric-t1  # Integration tests
```

### 3. Debugging
```bash
# Performance profiling
go test -cpuprofile=cpu.out ./...
go test -memprofile=mem.out ./...

# Focused testing
make integration-tests-dlog-fabric TEST_FILTER="T1"
```

## 🐛 Troubleshooting Quick Reference

- **Chaincode packaging failed**: Verify `FAB_BINS` is set correctly and points to valid Fabric binaries
- **Docker errors**: Run `make testing-docker-images`
- **Linting errors on commit**: Run `make lint-auto-fix`
- **Test timeouts**: Increase Docker resource allocation
- **Permission denied**: `chmod +x` on Fabric binaries in `$FAB_BINS`
- **Container conflicts**: `make clean-all-containers`
- **Go module issues**: `make tidy`
- **`api-surface-check` fails**: a `+` entry is a new exported identifier no other package names, or a new public mock. Unexport it or move it under `internal/`; only if it is meant as API, run `make api-surface-baseline` and say why in the PR. A `-` entry means the surface shrank: run `make api-surface-baseline` to lock it in. An internal-type finding has no baseline: re-export the type with an alias, or move or unexport it ([details](docs/development/api-surface.md))
- **Mock generation failures**: `make install-tools` (ensures counterfeiter is installed)

## 🏗️ Architecture Overview

### Core Patterns
- **Driver Pattern**: Swappable token technologies via interfaces in `token/driver`
- **Service Pattern**: Encapsulated high-level logic in `token/services`
- **TTX Service**: Orchestrates token transaction lifecycle (Request → Assemble → Sign → Commit)

## 🧪 Testing Strategy

### Unit Tests
- Located alongside implementation code (`*_test.go`)
- Use testify for assertions (`assert` for values, `require` for error handling)
- Prefer table-driven tests for service logic
- Use context struct pattern to minimize mock boilerplate

### Integration Tests
- Located in `integration/` directory
- Utilize Network Orchestrator (NWO) for ephemeral Fabric networks
- Use `TEST_FILTER` environment variable with Ginkgo labels for focused testing
- Example: `TEST_FILTER="T1"` runs only tests with T1 label

### Fuzz Testing
- Add a `FuzzXxx` test (Go native fuzzing) wherever meaningful — any exported
  function that parses untrusted/attacker-controlled bytes (deserializers,
  wire-format decoders, signature/identity/token parsers) should get one,
  proactively when the entry point is added or touched, not only after a bug
  is found there.
- Seed the corpus with `f.Add(...)`: valid input, empty input, truncated/
  malformed input, and any known historical edge cases (e.g. a payload that
  previously triggered a panic).
- Verify locally before committing: `go test <pkg> -run='^$' -fuzz='^FuzzXxx$' -fuzztime=20s`
  with no panics, plus a plain `go test <pkg>` run to confirm the seed corpus
  passes as ordinary test cases.
- **Wire every new `FuzzXxx` target into `.github/workflows/nightly-fuzz.yml`**:
  add a `{name, pkg, func}` entry to the `fuzz` job's `strategy.matrix.include`
  list. A fuzz test that isn't in that matrix never actually runs under
  extended `-fuzztime` in CI — it only gets exercised by its seed corpus in
  the regular unit-test run.

### Mocking Best Practices
- Generate mocks with `counterfeiter` (`go generate ./...`)
- A fake used only by one package's tests goes into a `fake_<name>_test.go` file of that
  package (`counterfeiter -test -o fake_<name>_test.go` for `package x_test`, plain `-o` for
  `package x`), not into a public `mock` package. Fakes that several packages share go under
  `internal/mock/<original path>` ([details](docs/development/mock.md#where-a-fake-goes))
- Generate new mocks into an `internal/` package or a `_test.go` file, never into a public `mock` package (`make api-surface-check` enforces it)
- Use `disabled.Provider` for metrics to avoid nil panics
- Use `noop.NewTracerProvider()` for tracing
- Employ Context Struct + Setup Helper pattern (see `token/services/ttx` for example)

## 📝 Development Conventions

### Coding Standards
- **Error Handling**: Handle errors explicitly; avoid blank identifier for errors
- **Error Construction**: Never use `fmt.Errorf` (or `fmt` at all) to build or wrap errors. Use `errors.New`, `errors.Errorf`, `errors.Wrap`, `errors.Wrapf`, `errors.WithMessage`, `errors.WithMessagef`, `errors.Join`, etc. from `github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors` — except in the token API (`token`, `token/token`, `token/driver`) and anything they import, which must carry no `fabric-smart-client` reference ([Token API](docs/tokenapi.md#no-fabric-smart-client-in-the-token-api)) and use the standard library (`errors.New`, `fmt.Errorf` with `%w`) — no third-party error package. This applies to source code, tests, and code samples in `docs/`.
- **Interfaces**: Define small, focused interfaces on consumer side; favor composition
- **Concurrency**: Use goroutines and channels; avoid shared state; validate with race detector
- **Globals**: Avoid global variables for testability
- **New Packages**: A new package starts under `internal/` unless it is meant as API. No exported identifier of a public package may name an `internal/` type; re-export one with an alias if callers need it ([details](docs/development/api-surface.md))
- **Secret Keys**: Never cache private keys; load them only when needed so they don't linger in memory ([details](docs/services/identity.md#key-handling))
- **Documentation**: All exported functions MUST have Godoc comments
- **Fiat-Shamir transcripts**: ZK protocols never seed their own transcript; they receive one from their caller (rooted in `fiatshamir.NewSystemTranscript`) and absorb a versioned label and their statement first. Follow the rules in [ZK-ATDLOG Fiat-Shamir Transcripts](docs/security/dlognogh_range_proof_transcripts.md#adding-or-changing-a-protocol).

### Git Workflow
- **DCO Sign-off**: All commits MUST be signed off (`git commit -s`)
- **Linear History**: Use rebase workflow; avoid merge commits
- **License**: Apache License, Version 2.0

### Issue & PR Metadata (Workflow Rule)
Full guidance: [docs/development/general.md](docs/development/general.md). Summary:

- **Open an issue before non-trivial work**, unless one already exists. Describe the
  problem/impact only — do not reference a fix that already exists or is in progress.
- **Every issue and PR must be assigned**: Assignee, Labels (`gh label list` for the
  current set), Milestone (`gh api repos/LFDT-Panurus/panurus/milestones --jq '.[].title'`),
  and Project (always `"Panurus"`). One `gh pr create`/`gh issue create` call can set
  all of these via `--assignee`, `--label`, `--milestone`, `--project`.
- **PRs only** also get Reviewers set to the `panurus-maintainers` team
  (`--reviewer LFDT-Panurus/panurus-maintainers`) and the Project's Status set to
  `In Review`. `gh pr create` has no flag for Status; set it with `gh project item-edit`.
- **Issues only** also get an Issue Type (Bug/Task/Feature) — this field does not exist
  on PRs. `gh` has no CLI flag for it; set it via `gh api graphql` with
  `updateIssueIssueType` (node IDs from `gh api orgs/LFDT-Panurus/issue-types`).
- **Link the PR to its issue** with `Fixes #N` / `Closes #N` in the PR body — not just a
  mention — so GitHub connects them and the project board updates automatically.
  For partial work, `Part of #N` is accepted; it does not link or close the issue. A maintainer
  or triager gives the PR its issue's `priority/*` label. CI checks both (`pr-linked-issue`, `pr-priority`;
  see [Automation](docs/development/general.md#automation)).
- Never push directly or open a PR without the user's explicit go-ahead; confirm before
  `git push` and before `gh pr create`.

### Plan Documentation (Workflow Rule)
Before implementing any task:
1. Create `plan.md` in project root with:
   - Clear goal description
   - Numbered implementation steps
   - "Implementation Progress" section with `[ ] Pending` checkboxes
2. Update immediately when completing steps: `[x] Done` + brief change notes
3. Log blockers/decisions under `## Notes & Decisions`
4. Mark plan as `✅ COMPLETE` when finished

### Documentation Updates (Workflow Rule)
Before marking a task complete, update or create the relevant documentation under `docs/`:
- If the task changes a public API, protocol, or user-facing behaviour, update the corresponding `docs/` page (or create one if it does not exist).
- Keep docs consistent with code: function names, message fields, flow diagrams, and examples must match the implementation.
- New `docs/` pages must follow the existing style (Markdown, same heading hierarchy as neighbouring files).
- If no existing doc page covers the changed area, create `docs/<subsystem>/<topic>.md` and add a link from the nearest index or README.
- **Cryptographic inventory**: if a change touches a cryptographic primitive, curve, hash, signature scheme or crypto dependency version (`IBM/mathlib`, `IBM/idemix`, `consensys/gnark-crypto`, `golang.org/x/crypto`), update [docs/security/crypto_inventory.md](docs/security/crypto_inventory.md) in the same PR.

### Automation Runbooks (Workflow Rule)
Reusable, agent-agnostic step-by-step procedures live under `docs/development/` and are
readable by any agent that reads this file — not just Claude Code. When Claude Code also
needs a `/slash-command` trigger for one, add a symlink at
`.claude/skills/<name>/SKILL.md` pointing back at the doc, so there is one source of truth.

- **Debugging Integration Tests**: [docs/development/debug-integration-tests.md](docs/development/debug-integration-tests.md)
  (Claude Code: `/debug-integration-tests`). Log locations, Docker/network inspection, and
  Ginkgo focus/skip techniques for diagnosing failing integration tests.

## 🔍 Debugging & Advanced Testing

See [Debugging Integration Tests](docs/development/debug-integration-tests.md) (Claude Code: `/debug-integration-tests`).