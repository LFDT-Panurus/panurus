# Public Parameters Lifecycle

Public Parameters (PP) are the cryptographic foundation of a Token Management System (TMS). They define the rules of the token system, including the cryptographic curves, generators, and authorized participants (issuers, auditors).

This document describes the lifecycle of public parameters in Panurus, from generation to dynamic updates.

---

## Generation

Public parameters are generated using the [`tokengen`](../cmd/tokengen/README.md) CLI tool. The generation process is driver-specific because different drivers require different cryptographic setups.

### Command Example
```bash
# Generate FabToken public parameters
tokengen gen fabtoken.v1 --auditors ./msp/auditor --issuers ./msp/issuer --output ./params

# Generate ZKAT-DLOG public parameters
tokengen gen zkatdlognogh.v1 --curve bls12_381_bbs --idemix-issuer-pk ./msp/idemix --output ./params
```

### Driver-Specific Details:
- **[FabToken](drivers/fabtoken.md#public-parameters)**: Focuses on auditor and issuer identities (X.509), and optional X.509 owner CA certificates.
- **[DLOG w/o Graph Hiding](drivers/dlogwogh.md#4-public-parameters)**: Includes Pedersen generators, range proof parameters, and Idemix issuer keys for privacy. See also [Hash Agility](drivers/dlogwogh-hash-agility.md) for switching the proof hash.

### X.509 Owner Certificates (FabToken)

FabToken public parameters can carry X.509 owner CA certificates and CRLs: `X509OwnerRoots`, `X509OwnerIntermediates`, and `X509OwnerCRLs` on `PublicParams`.
When roots are set, an X.509 owner certificate must chain to them without being revoked by any listed CRL before a node trusts its enrollment ID.
When no roots are set, the driver behaves as before and logs a warning.
See [tokengen](../cmd/tokengen/README.md) for the generation flags.
See [X.509 Owner Chain Validation](services/identity.md#x509-owner-chain-validation) for the rules and the rollout order.

ZKAT-DLOG public parameters do not carry owner certificates yet.

---

## Publication and Management

The publication mechanism varies depending on the network driver being used (Fabric vs. Chaguar).

### Fabric (Standard)
In a standard Hyperledger Fabric network, public parameters are managed by the **Token Chaincode (TCC)**.
1.  **Embedding**: The parameters are typically embedded into the TCC source code (`params.go`) or provided as transient data during chaincode `Init`/`Upgrade`.
2.  **Ledger State**: The TCC writes the parameters to a specific "Setup Key" in its world state.
3.  **Validation**: The TCC uses these parameters to validate all incoming token requests.

### Chaguar
In Chaguar, public parameters are managed through a dedicated **Public Parameters Service** and the **Vault**.
1.  **Publication**: Parameters are written to the ledger under a well-known setup key within the token namespace. When deploying public parameters via `DeployTMSWithPP`:
    - The deployer dynamically queries the current namespace policy version (`NsVersion`) from the ledger via `qs.GetState(committerpb.MetaNamespaceID, namespace)` (the `_meta` system namespace) using protobuf varint decoding, ensuring the deployment transaction is validated against the active policy epoch.
    - If the namespace has no `_meta` entry on the ledger (e.g., initial deployment of a new namespace before any endorsement policy updates), it defaults cleanly to initial version 0.
2.  **Query Service**: FSC nodes use the `Chaguar` Query Service to fetch these parameters directly from the vault's world state.

---

## Discovery and Fetching

When an FSC node starts or connects to a TMS, it must fetch the current public parameters to initialize its local drivers.

- **Fetching**: The node uses the `PublicParamsFetcher` (provided by the **Network Service**) to query the ledger (via TCC or the Query Service).
- **Local Cache**: Fetched parameters are cached in the node's local `PublicParametersStorage` to ensure they are available even if the network is temporarily unreachable.

### Resolution Order

`TMSProvider` (`token/core/tms.go`) resolves the public parameters of a TMS from four sources, in priority order:

| # | Source | Description |
| :--- | :--- | :--- |
| 1 | `options` | The public parameters passed by the caller in `driver.ServiceOptions.PublicParams` (for example, the new parameters delivered by an update event). |
| 2 | `fetcher` | The `PublicParamsFetcher`, which reads the parameters from the ledger. This is the authoritative source. |
| 3 | `storage` | The node's local `PublicParametersStorage`. It is the fallback for a node that cannot reach the ledger. A stored value that differs from the ledger's does not win. |
| 4 | `configuration` | The file referenced by `publicParameters.path` in the TMS configuration. |

For each source, the provider retrieves the parameters **and immediately tries to instantiate the token service with them**. The first source whose parameters the driver accepts wins, and its parameters become the ones the TMS runs with. A source is skipped, and the next one is given its chance, when it:

- holds no public parameters, or fails to return them (storage error, missing file, …); or
- holds public parameters the driver rejects — driver name/version skew (`invalid identifier, expecting [dlog.v1], got [dlog.v2]`), an unparsable container, an invalid curve id, or any other field-level validation failure; or
- holds public parameters byte-identical to those a higher-priority source already tried (they are not deserialized twice).

When the driver accepts the parameters from the `fetcher`, the provider writes them to the storage, replacing any other copy. A write failure is logged and does not stop the start.

This is what lets a node recover on its own during an upgrade: when the local copy of the parameters is stale or malformed, it does not shadow the authoritative parameters on the ledger — the provider consults the fetcher first. The ledger read is bounded by a 30-second default timeout (configurable with `TMSProvider.SetFetchTimeout`); on timeout the walk continues with the storage. Note that source 2 is only available when the caller supplied a `PublicParamsFetcher` in the service options.

### Resolution vs. update

The walk above applies when a TMS is being **resolved** (`GetTokenManagerService`, `NewTokenManagerService`). It does **not** apply to `Update`, which resolves from source 1 only.

`Update` carries the public parameters the TMS is to adopt — typically the new parameters just committed to the ledger. If the driver rejects them, `Update` fails and the currently cached core service is left running and cached, untouched. Falling back to another source would report success while the node kept running on an older copy; and since the service options an update is built from carry no `PublicParamsFetcher`, such a fallback could only ever land on a stale local copy — the opposite of what the walk exists for.

If no source produces usable public parameters, the returned error aggregates the failure of every source, each tagged with the source name, so the offending copy can be identified. The error wraps `ErrTMSNotFound` if, and only if, **every** source positively confirmed that no public parameters exist (empty options, empty storage, no configured `publicParameters.path` or `config.ErrConfigurationNotFound`, and a successful ledger fetch returning empty bytes) and **no** source failed to answer. If any source failed to answer (for example, a peer/network fetch error, timeout, storage error, or unreadable/malformed configuration file), `TMSProvider` fails closed and returns a plain aggregated error without `ErrTMSNotFound`. On Fabric, `tcc.TokenChaincode.QueryPublicParams` returns `shim.Success(nil)` when the namespace has not been initialized yet, so the fetcher can distinguish confirmed absence from a peer or chaincode read failure.

Resolution and update are serialised per TMS (network, channel, namespace), not across the provider. They share one lock per TMS, so a resolution and an update of the same TMS never run at the same time, and concurrent resolutions of the same TMS build it once. A slow source — a driver deserialization or, on the resolution path, the ledger fetch — blocks only that TMS. Other TMSs are created, updated and looked up as usual. As a consequence, the post-initialization callback (`SetCallback`) can run concurrently for different TMSs. On update, the new core service replaces the old one in the cache first, and then the old service is unloaded (`Done`). Core cache lookups after the swap return the replacement. If unloading fails, `Update` returns the error, and the new service stays cached. See [#2306](https://github.com/LFDT-Panurus/panurus/issues/2306).

`ManagementServiceProvider` (`token/provider.go`), which wraps each TMS into a `ManagementService` for `token.GetManagementService`, follows the same rule: its creation and update are serialised per TMS, and its provider-wide lock guards only its cache. It evicts the management wrapper before calling the core update. Lookups after eviction wait for that TMS's update, including unloading, and then build one shared wrapper around the core service that remains cached. The wrapper stays evicted even if the update returns an error: rejected parameters leave the old core service available, whereas an unloading error leaves the replacement available. Identical-parameter updates reuse the core service and rebuild only its wrapper, without fetching parameters again.

These cache operations do not refresh or extend the lifetime of service references obtained before eviction or the core swap. A caller already holding the old service may still hold it when `Done` runs.

---

## Dynamic Updates and Synchronization

Panurus supports dynamic synchronization of public parameter updates across the entire network without requiring node restarts.

### The Role of the Network Service
The **Network Service** is responsible for monitoring the ledger for changes to the public parameters.
1.  **Event Listening**: For each connected TMS, the Network Service registers a `PermanentLookupListener` (using the `setupListener`) on the Setup Key.
2.  **Notification**: When a transaction updates the public parameters on the ledger (e.g., rotating an auditor's key or upgrading the protocol), the underlying blockchain platform triggers an event.
3.  **Auto-Reload**: The `setupListener` receives the new raw parameters and triggers `TMSProvider.Update(tmsID, newParams)`.
4.  **Driver Refresh**: The node transparently unloads the old driver instance and hot-swaps it with a new instance configured with the updated parameters.

---

## Summary of Roles

| Stage | Tool/Component | Responsibility |
| :--- | :--- | :--- |
| **Generation** | [`tokengen`](../cmd/tokengen/README.md) | Creates the cryptographic blob for a specific driver version. |
| **Publication** | `tcc` (Fabric) / Vault (Chaguar) | Persists the blob to the ledger's world state. |
| **Monitoring** | **Network Service** | Listens for ledger events on the Setup Key. |
| **Synchronization** | `TMSProvider` | Hot-swaps the driver instance in the FSC node upon update. |
