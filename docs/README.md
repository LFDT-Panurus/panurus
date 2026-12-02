# Panurus Documentation

Welcome to Panurus documentation.

## Core Concepts

*   [**Panurus Overview**](tokensdk.md): Start here to understand the architecture, key concepts (Tokens, Wallets, Privacy), and layers of Panurus.
*   [**Token API**](tokenapi.md): The high-level API for interacting with tokens.
*   [**Token API Usage**](token_sdk_usage.md): API Usage Guide.
*   [**Driver API**](driverapi.md): The interface for building token drivers.
*   [**Configuration**](configuration.md): Panurus configuration.
*   [**Services**](services.md): Additional services like transaction assembly.
*   [**Upgradability**](upgradability.md): How to upgrade tokens, drivers, and storage.
*   [**Public Parameters Lifecycle**](public_parameters.md): How public parameters are generated, published, and updated across the network.

## Security

*   [**OpenSSF Security Baseline**](openssf/README.md): Which OpenSSF Baseline level Panurus targets, what is already satisfied, and what is still pending.
*   [**Cryptographic Inventory**](security/crypto_inventory.md): The primitives, curves and post-quantum status of the drivers and identity services.
*   [**GO-2026-5932: the `openpgp` unmaintained-package advisory**](security/openpgp_unmaintained_advisory.md): Why the advisory against `golang.org/x/crypto/openpgp` is not a Panurus vulnerability — Panurus imports no openpgp code, so the risk is on whoever chooses to use OpenPGP.
*   [**HTLC Deadlines and Clock Synchronisation**](security/htlc_deadline_clock_assumptions.md): The clock-synchronisation assumption that the HTLC claim/reclaim deadline rests on, and the deadline margin it requires of a deployment.
*   [**Selector Resource Limits**](security/selector_resource_limits.md): How to throttle token selection, either with the opt-in built-in per-wallet rate limiter or by supplying your own limiter or `Locker`.
*   [**Security Policy**](../SECURITY.md): How to report a vulnerability.
*   [**Store Integrity Verification**](security/store_integrity_verification.md): What each store verifies about the payloads it persists, what it requires of its caller, and what it deliberately does not check.
*   [**ZK-ATDLOG Fiat-Shamir Transcripts**](security/dlognogh_range_proof_transcripts.md): How ZK-ATDLOG transcripts are seeded from the public parameters and the action, passed from protocol to sub-protocol, the absorb order of every protocol, and the rules for adding one.

## Command-Line Tools

Panurus ships several standalone CLI tools, each living in its own Go module under `cmd/`.

| Tool | Description |
|------|-------------|
| [**tokengen**](../cmd/tokengen/README.md) | Generates public parameters, token chaincode packages, and other cryptographic artifacts. Used to pre-configure development and test environments. |
| [**artifactgen**](../cmd/artifactgen/README.md) | Topology-driven artifact generation (previously part of `tokengen`). Kept separate to avoid pulling in the `integration/nwo` test framework. |
| [**skicleanup**](../cmd/skicleanup/README.md) | Diagnostic tool that lists orphaned signer entries and their derived SKIs, the SKIs that cannot be removed because their identity owns tokens, and the SKIs of every identity configuration. Connects directly to an existing Panurus database (SQLite or PostgreSQL). |
| [**tokendiag**](../cmd/tokendiag/README.md) | Diagnostic tool for inspecting token-selector state, starting with currently held token locks and settlement-status leaks. Connects directly to an existing Panurus database (SQLite or PostgreSQL). |

## Development

If you are developing *using* Panurus or contributing *to* Panurus, check out the [Development](development/development.md) section.

*   [General Guidelines](development/general.md)
*   [Idiomatic Go](development/idiomatic.md)
*   [Dependency License Policy](development/license-policy.md)
*   [Dependency License Dispositions](development/license-dispositions.md)
*   [Testing](development/testing.md)
*   [Releasing a Version: Step by Step](development/release-guide.md)
*   [Release Process](development/release-process.md)
*   [Release Scripts and Workflows](development/release-scripts.md)
*   [Verifying a Release](development/verifying-releases.md)
*   Release examples: [v0.29.0 without an RC](development/release-examples/v0.29.0.md), [v0.30.0 through rc.1](development/release-examples/v0.30.0-rc.1.md) and [v1.0.0 without an RC](development/release-examples/v1.0.0.md)
*   [Versioning towards v1.0](development/v1-roadmap.md)
*   [Monitoring](development/monitoring.md), the [Metrics Reference](development/metrics.md) and the
    [Grafana dashboards](monitoring/grafana/README.md)
*   [Test & Benchmark Profiler](../cmd/profiler/README.md)

## Evolution

*   [**Evolution Summary (v0.4.0 -> Present)**](evolution_summary.md): A summary of how the functionalities provided by Panurus have evolved since tag v0.4.0 when it was still called `token-sdk`.

## Guides & Tutorials

*   [Fabric Smart Client](https://github.com/hyperledger-labs/fabric-smart-client): The underlying platform.
*   [Fabric Samples](https://github.com/hyperledger/fabric-samples/tree/main/token-sdk): Runnable examples.
