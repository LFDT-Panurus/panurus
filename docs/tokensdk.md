# Panurus

Panurus is a comprehensive framework for building token-based decentralized applications. It provides a modular, extensible, and privacy-preserving architecture that abstracts the complexities of the underlying blockchain platform.

---

## Key Concepts & Terminology

- **UTXO (Unspent Transaction Output)**: The fundamental data model where a token is an output of a transaction that has not yet been spent.
- **TMS (Token Management Service)**: The central hub of Panurus, providing access to wallets, vault, and selection services for a specific `(Network, Channel, Namespace)`.
- **Token Request**: A collection of token operations (Actions) and signatures bundled into an atomic transaction for the ledger.
- **Action**: An individual operation within a request, such as `Issue` (creating new tokens) or `Transfer` (spending existing tokens).
- **Token Request Metadata**: Private data (e.g., blinding factors, audit information) required by participants and auditors to process privacy-preserving tokens.
- **Anchor**: A unique reference (e.g., Fabric Transaction ID) that binds a Token Request to a specific ledger event.
- **Public Parameters**: The global cryptographic configuration (e.g., curves, generators, authorized issuers) that governs a TMS instance.
- **Vault**: The local node's storage for unspent tokens, transaction history, and associated metadata.
- **Selector**: A service that identifies and locks available UTXOs to prevent double-spending in concurrent local transactions.
- **Wallet**: A digital container for cryptographic identities (X.509 or Idemix) and the tokens they own.
- **Pedersen Commitment**: A cryptographic structure used by privacy drivers to hide token values and types while enabling zero-knowledge proofs of balance.
- **Idemix (Identity Mixer)**: An anonymous credential system used to provide owner anonymity and transaction unlinkability.
- **NOGH (No Graph Hiding)**: A ZKAT-DLOG variant that hides token values and types but reveals the spending graph for optimized performance.
- **TCC (Token Chaincode)**: A Fabric component responsible for validating Token Requests and persisting Public Parameters.
- **In-place Upgrade**: A mechanism allowing newer drivers to spend legacy token formats directly without an explicit migration transaction.
- **Burn and Re-issue**: A protocol for major token migrations that involves consuming old tokens and creating new ones in a single atomic transaction.

---

## Architecture at a Glance

![Panurus architecture](imgs/panurus_architecture.png)

The editable source is [`imgs/panurus_architecture.svg`](imgs/panurus_architecture.svg). The sections below describe each part in detail.

---

## Architectural Layers

Panurus is organized into a vertical stack of layers, each providing a specific level of abstraction. A key design principle is the isolation of the **Network Service** to handle backend-specific complexities, allowing drivers to remain entirely ledger-agnostic.

![Panurus architectural layers](imgs/panurus_layers.png)

The editable source is [`imgs/panurus_layers.svg`](imgs/panurus_layers.svg).

### Key Components
- **Services Layer**: High-level libraries for common patterns. `TTX` handles multi-party flows. The **Identity Service** is internal to Panurus and manages cryptographic materials, signatures, and identity resolution independently of the underlying platform.
- **Token API**: The primary developer entry point. The `ManagementService` (TMS) acts as a gateway to all token functionalities for a specific namespace.
- **Driver Layer**: This layer is **backend-agnostic**. Drivers (like FabToken or ZKAT-DLOG) focus exclusively on token logic, cryptographic proofs, and data structures without any awareness of the underlying network (Fabric, Chaguar, etc.).
- **Network Service Layer**: The "bridge" between Panurus and the blockchain. It handles the translation of token requests into the format understood by the specific backend and manages communication (broadcasting, finality listening).

---

## Integration with Fabric Smart Client (FSC)

Panurus is built atop the **Fabric Smart Client**, leveraging its foundational platform services for workflow orchestration and infrastructure. Notably, Panurus manages its own identities and does not rely on the FSC identity service. However, the entire SDK consistently uses FSC's cross-cutting facilities for error handling, logging, and system monitoring.

```mermaid
graph LR
    subgraph Panurus [Panurus]
        PanurusCore[SDK]
    end

    subgraph FSC Services
        Network[Network: Event Listening & Broadcast]
        Storage[Storage: SQL Vault & DB]
        Workflow[Workflow: View System]
        Errors[Errors: Project-wide handling]
        Logging[Logging: Unified infrastructure]
        Monitoring[Monitoring: Metrics & Traces]
    end

    PanurusCore -.-> Network
    PanurusCore -.-> Storage
    PanurusCore -.-> Workflow
    PanurusCore -.-> Errors
    PanurusCore -.-> Logging
    PanurusCore -.-> Monitoring
```

- **Workflow**: All token operations are orchestrated within FSC **Views**.
- **Network**: Panurus uses the FSC Network Service to listen for ledger events (e.g., Public Parameter updates or transaction finality).
- **Storage**: Tokens and transaction metadata are stored in the FSC-managed local database.
- **Error Handling**: Panurus utilizes FSC's specialized error packages to provide consistent and descriptive error reporting across all layers.
- **Logging**: The project relies on FSC's logging infrastructure for unified output, level control, and context-aware logs.
- **Monitoring**: Integrated project-wide with FSC's metrics (Prometheus) and tracing (OpenTelemetry) providers.

### Building a node

A Panurus node composes the FSC platform modules first and then wraps them with the token SDK of
`token/sdk/dig`. Application modules (network and token drivers, views) go on top:

```go
base := viewsdk.Compose(n, &viewsdk.Module{}, &fabricsdk.Module{}, &chaguarsdk.Module{})
sdk := viewsdk.Wrap(tokensdk.NewFrom(base), &appModule{})
if err := n.InstallSDK(sdk); err != nil {
	return err
}
```

Here `viewsdk`, `fabricsdk`, `chaguarsdk` and `tokensdk` are FSC's `platform/view/sdk`,
`platform/fabric/sdk` and `platform/chaguar/sdk`, and Panurus's `token/sdk/dig`.
[`chaguardlog/sdk.go`](../integration/token/common/sdk/chaguardlog/sdk.go) is a complete example;
the other SDKs under `integration/token/common/sdk` build their stacks the same way.

Panurus supports only this shape: do not pass `tokensdk.Module` to `viewsdk.Compose` or to NWO's
`AddModules`. FSC starts a module before the modules below it, but the token services can only
connect their networks after the Chaguar module's `Start` has set up finality, and before Fabric's
`PostStart` starts delivery. The `SDK` that `tokensdk.NewFrom` returns starts them at that point.
Composed on top of the Chaguar module, the token module starts too early and the node fails to
start.

The view module opens its listeners in its own `Start`, before the token networks connect. A
request that arrives in that window finds no connected token network.

---

## Token Lifecycle

The lifecycle of a token (UTXO) is governed by state transitions from creation to consumption.

```mermaid
graph LR
    Issued[Issued] --> Unspent[Unspent / Available]
    Unspent --> Locked[Locked / Pending]
    Locked -->|Commit Success| Spent[Spent]
    Locked -->|Abort / Timeout| Unspent
    Unspent -->|Driver Upgrade| UpgradeRequired[Upgrade Required]
    UpgradeRequired -->|Upgrade Tx| Unspent
```

1.  **Issuance**: An authorized issuer creates a new token output on the ledger. See [Issuance Details](services/ttx.md#issue).
2.  **Discovery**: Panurus registers a listener to the **Network Service** to learn when transactions assembled by the node (and therefore registered in the local Transaction DB) are confirmed or rejected on the ledger. Upon notification, Panurus updates the local [Token Store](services/storage.md#token-store-tokendb) to make the tokens available in the [Vault](tokenapi.md#token-vault-and-selector).
3.  **Selection & Locking**: When an owner wants to spend tokens, the [Selector](tokenapi.md#token-vault-and-selector) picks available UTXOs and **locks** them locally to prevent double-spending. See [Transfer Operation](services/ttx.md#transfer).
4.  **Spending (Assembly & Signing)**: The initiator assembles a [Token Request](tokenapi.md#token-requests-and-transactions) and collects the necessary signatures. See [Collecting Endorsements](services/ttx.md#collecting-endorsements).
5.  **Commitment & Finality**: The transaction is submitted to the [Ordering Service](services/ttx.md#distribution-and-ordering). The [Network Service](services/network.md#3--finality-tracking) monitors its status until it reaches [Finality](services/ttx.md#finality-and-discovery).
6.  **Upgradability**: If the network transitions to a new driver version, existing tokens may be marked as "Upgrade Required" until a migration transaction is performed. See [Upgradability Guide](upgradability.md).

---

## Developer Experience

- **High-Level API**: Developers typically use the `ManagementService` and `TTX` views to build applications.
- **Testing**: Panurus includes the **Network Orchestrator (NWO)** for spinning up full Fabric networks in integration tests.
- **CLI**: The `tokengen` tool is used to generate cryptographic material, chaincode packages, and public parameters. See [tokengen documentation](../cmd/tokengen/README.md).

---

## Operation & Maintenance

- **High Availability**: Multiple FSC nodes can share the same SQL backend. Panurus's locking mechanism and state synchronization ensure consistency across replicas.
- **Monitoring**: Integrated with FSC's metrics (Prometheus) and tracing (OpenTelemetry) for performance analysis.
- **Upgradability**: Supports atomic "Burn and Re-issue" and in-place upgrades for protocol evolution. See [Upgradability Guide](./upgradability.md).

---

## Platform Support

- **Language**: Go 1.24+
- **Backends**: Hyperledger Fabric, Chaguar.
- **Cryptography**: Supports standard ECDSA and privacy-preserving Idemix/BBS+ curves.
