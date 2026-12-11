# Makefile Guide

This document explains the targets available in the `Makefile` for Panurus. The Makefile allows you to automate common tasks such as installing tools, running tests, and managing Docker images.

## Setup & Installation

These targets help you set up your development environment.

| Target | Description |
| :--- | :--- |
| `make install-tools` | Installs necessary Go tools (linters, generators, etc.) defined in `tools/tools.go`. It also installs `golangci-lint`. |
| `make download-fabric` | Downloads Hyperledger Fabric binaries. You can specify `FABRIC_VERSION` and `FABRIC_CA_VERSION` env vars to control the versions. |
| `make build-fabric` | Builds Hyperledger Fabric and Fabric CA from source, at `FABRIC_VERSION` and `FABRIC_CA_VERSION`, and installs them where `download-fabric` does. Use it on a host with no published binaries, such as macOS on Apple silicon. Needs `go` and `git`. |
| `make install-softhsm` | Installs SoftHSM for testing hardware security module integration. Skips the install if SoftHSM is present. Retries transient network failures up to 3 times. |

## Testing

These targets run various test suites.

### Unit Tests

The unit-test targets live in [unit-tests.mk](../../unit-tests.mk). There is one target per Go module; `unit-tests-cmd` covers every `cmd/*` module.

| Target | Description |
| :--- | :--- |
| `make unit-tests` | Runs every target below, one after the other. |
| `make unit-tests-race` | Same as `make unit-tests RACE=1`. |
| `make unit-tests-main` | The main module. The other packages run with `-timeout $(UNIT_TEST_TIMEOUT)` (30m): `ci/scripts/tests/release` takes about 12m. The regression packages run in a second `go test` call without the test timeout. Most selector and storage tests start Postgres or Vault containers; needs `make testing-docker-images`. |
| `make unit-tests-hashicorp` | The `token/services/storage/db/kvs/hashicorp` module. Starts a Vault container. |
| `make unit-tests-evm` | The `x/token/services/network/evm` module. The anvil e2e suite needs Foundry. |
| `make unit-tests-integration` | The `integration` module packages whose tests do not import Ginkgo. The Ginkgo suites are integration tests. |
| `make unit-tests-cmd` | Every `cmd/*` module. |
| `make unit-tests-check` | Fails if a tracked Go module has no target, if an exempt module (`tools`) has tests, or if the two CI workflows do not run exactly these targets with the same `docker` and `foundry` flags. Part of `make checks-fast`. |
| `make unit-tests-mk-test` | Tests the targets above (`ci/scripts/unit-tests-mk-test.sh`). Part of `make checks-fast`. |
| `make pr-issue-check-test` | Offline test of the PR metadata checks (`ci/scripts/pr-issue-check-test.sh`, see [Automation](general.md#automation)). Part of `make checks-fast`. |
| `make test-evm-contracts` | Runs the EVM driver's Solidity tests (`forge test`) and `forge fmt --check`. Skips without `forge` or the `forge-std` submodule; set `EVM_CONTRACTS_REQUIRED=1` to fail instead. |

Every unit-test target accepts `RACE=1`, which adds `-race` and sets `GORACE=history_size=7`. `unit-tests-main` and `unit-tests-evm` accept `COVERAGE=1`, which instruments every package of the module (`-coverpkg=./...`) and writes the profile to `COVERAGE_PROFILE` (default `profile.cov`). `unit-tests-main` fails if it finds no regression packages, instead of silently testing the repository root.

### Integration Tests

Panurus has several integration test targets. Some common ones include:

| Target | Description |
| :--- | :--- |
| `make integration-tests-nft-dlog` | Runs NFT integration tests with Idemix driver. |
| `make integration-tests-nft-fabtoken` | Runs NFT integration tests with FabToken driver. |
| `make integration-tests-dvp-fabtoken` | Runs Delivery vs Payment (DvP) integration tests with FabToken. |
| `make integration-tests-dvp-dlog` | Runs DvP integration tests with Idemix. |

(See the `Makefile` for the full list of integration test targets).

## Docker Images

These targets build or pull Docker images required for testing and development.

| Target | Description |
| :--- | :--- |
| `make docker-images` | Pulls all necessary images (Fabric, monitoring, testing). |
| `make fabric-docker-images` | Pulls Hyperledger Fabric images. |
| `make testing-docker-images` | Pulls images like Postgres and Vault for testing. |
| `make monitoring-docker-images` | Pulls monitoring tools like Prometheus, Grafana, Jaeger, and Explorer. |

## Maintenance

These targets help keep your project clean and tidy.

| Target | Description |
| :--- | :--- |
| `make tidy` | Runs `go mod tidy` in all modules to ensure dependencies are clean. |
| `make licensecheck` | Fails if a Go file (except `*.pb.go`) or a tracked `.sh` or `.py` file has no license header (`addlicense -check`). Part of `make checks-fast`. |
| `make gomod-requires-check` | Fails if a `go.mod` requires a Panurus module at a placeholder version (`v0.0.0`, `v0.0.0-00010101000000-...`) or at a release with the old module path, requires one without an unversioned local `replace`, lacks a local `replace` for a Panurus module that a locally replaced Panurus module requires, or has a `toolchain` line. See [Versioning](versioning.md#internal-requires). Part of `make checks-fast`. |
| `make gomod-requires-check-test` | Tests `ci/scripts/gomod-requires-check.sh` offline. Part of `make checks-fast`. |
| `make license-policy-check` | Builds one SBOM per module (network, `cyclonedx-gomod`) and checks every dependency license against `license-policy.json`. Set `SBOM_DIR` to reuse SBOMs. Not part of `make checks`; CI runs it in `license-policy.yml`. See [License Policy](license-policy.md). |
| `make license-policy-check-test` | Tests `ci/scripts/license-check.sh` offline with fixture SBOMs. Part of `make checks-fast`. |
| `make sbom-generate-test` | Tests `ci/scripts/sbom-generate.sh` offline, with stub `go` and `cyclonedx-gomod`. Part of `make checks-fast`. |
| `make shellcheck` | Runs `shellcheck` on the scripts in `SHELLCHECK_FILES` (`checks.mk`); `.shellcheckrc` holds the options. Needs `shellcheck` installed. Part of `make checks-fast`. Add a script to the list when it passes. |
| `make module-graph-check` | Fails if `go list -mod=readonly -m all` cannot resolve the module graph of any tracked `go.mod`. Part of `make checks-fast`. |
| `make module-graph-check-test` | Tests `ci/scripts/module-graph-check.sh` offline. Part of `make checks-fast`. |
| `make api-surface-check` | Fails if a public signature names an `internal/` type, or if the exported identifiers that no other package names, or the counterfeiter outputs in public packages, differ from the baselines in `ci/apisurface`. Part of `make checks-heavy`. See [API Surface Checks](api-surface.md). |
| `make api-surface-baseline` | Rewrites the baselines in `ci/apisurface` from the working tree. |
| `make clean` | cleans up Docker artifacts (containers, volumes, networks) and removes generated test output directories. **Use with caution as it removes Docker volumes.** |
| `make clean-all-containers` | Removes all running and stopped Docker containers. |
| `make clean-fabric-peer-images` | Removes Docker images related to Fabric peers. |
| `make lint` | Runs `golangci-lint` to check code quality. |
| `make ruff` | Runs Ruff on the Python code. |
| `make ruff-fix` | Runs Ruff and applies the safe fixes. |
| `make lint-auto-fix` | Runs `golangci-lint` and automatically fixes issues where possible. |
| `make api-report [BASE=...] [FORMAT=md\|json]` | Reports the API changes of each module since `BASE`, with apidiff. See [API Compatibility Report](./api-compatibility.md). |
| `make govulncheck` | Scans dependencies for known, reachable vulnerabilities with `govulncheck`. Findings listed in `ci/govulncheck-allowlist.txt` don't fail the build. |

## Release

| Target | Description |
| :--- | :--- |
| `make release VERSION=vX [DRY=1]` | Runs a release: notes, release PR, tags, proxy check and the draft Release. See [Releasing a Version](release-guide.md). |
| `make release-preflight` | Checks the release prerequisites. Read-only. |
| `make release-status VERSION=vX` | Reports the state of a release and the next command. Read-only. |
| `make backport-status LINE=M.N` | Lists labelled `main` PRs that are not backported to `release-M.N`. Read-only. |
| `make release-revert VERSION=vX [DRY=1]` | Builds a local branch that reverts the release commits of `vX`. It never pushes. |
| `make changelog VERSION=vX [PREV=...] [DRY=1]` | Writes `docs/releases/vX.md`. |

[Release Scripts and Workflows](release-scripts.md#2-make-targets) specifies each target.

## Tools Generation

| Target | Description |
| :--- | :--- |
| `make tokengen` | Installs the `tokengen` tool. |
| `make traceinspector` | Installs the `traceinspector` tool. |
| `make memcheck` | Installs the `memcheck` tool. |
