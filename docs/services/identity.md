# Identity Service

The **Identity Service** (`token/services/identity`) is an **internal infrastructure service** of Panurus. It provides a unified interface for managing identities, signatures, and verification, operating **independently** of the core Fabric Smart Client (FSC) identity service. 

This independence ensures that token-related cryptographic material (such as Idemix pseudonyms or X.509 certificates used for token ownership) is managed according to the specific privacy and security requirements of the Token Drivers, regardless of the underlying DLT platform.

## Key Handling

Private key material (X.509 signing keys, Idemix long-term user keys and pseudonym keys) **must not be cached** in signers, key managers, closures, or globals.
Keys are loaded from the keystore only when needed, i.e. at sign time, and released right after use, so they stay in memory for the shortest time possible.
Performance work on the sign/verify path must not resolve a key once and hold it; optimize allocations, hashing, or lookups of non-secret data instead.

## Overview

The Identity Service abstracts the complexity of different cryptographic schemes, allowing Panurus to support multiple identity types (e.g., X.509, Idemix) and different storage backends seamlessly. 

It is a fundamental component used by token drivers and application services (like the TTX service) to handle:
*   **Signature Management**: Generating and verifying signatures for token requests.
*   **Identity Resolution**: Resolving long-term identities to ephemeral pseudonyms and vice-versa.
*   **Auditability**: Managing audit information to reveal the enrollment ID behind an anonymous identity (when authorized).
*   **Wallet Management**: Handling identities for different roles such as Issuer, Auditor, Owner, and Certifier.

## Architecture

The Identity Service implements the **Driver API** interfaces defined in `token/driver/wallet.go`. This ensures that the Token Management System (TMS) can interact with any identity implementation through a standard set of methods.

### Component Mapping

The following table shows how the internal components map to the Driver API interfaces:

| Component              | Implements Driver Interface | Description                                           |
|:-----------------------|:----------------------------|:------------------------------------------------------|
| `identity.Provider`    | `driver.IdentityProvider`   | Core identity management & verification.              |
| `wallet.Service`       | `driver.WalletService`      | Registry for all wallets (Owner, Issuer, etc.).       |
| `role.LongTermOwnerWallet` | `driver.OwnerWallet`      | Long-Term Identity-based Owner wallet functionality.  |
| `role.AnonymousOwnerWallet` | `driver.OwnerWallet`     | Anonymous Identity-based Owner wallet functionality.  |
| `role.IssuerWallet`    | `driver.IssuerWallet`       | Issuer wallet functionality.                          |
| `role.AuditorWallet`   | `driver.AuditorWallet`      | Auditor wallet functionality.                         |
| `role.CertifierWallet` | `driver.CertifierWallet`    | Certifier wallet functionality.                       |

### Component Interaction

```mermaid
classDiagram
    direction TB
%% Driver Interfaces
    class IdentityProvider {
        <<interface>>
        +GetSigner()
        +GetAuditInfo()
        +IsMe()
    }
    class WalletService {
        <<interface>>
        +OwnerWallet()
        +IssuerWallet()
        +RegisterRecipientIdentity()
    }

%% Concrete Implementations
    class identity_Provider["identity.Provider"] {
        -Storage
        -Deserializers
    }
    class wallet_Service["wallet.Service"] {
        -RoleRegistry
        -IdentityProvider
        -OwnerWallet
        -IssuerWallet
        -AuditorWallet
        -CertifierWallet
    }
    class role_Role["role.Role"] {
        -LocalMembership
        +GetIdentityInfo()
    }
    class membership_KeyManagerProvider["membership.KeyManagerProvider"] {
        <<interface>>
        +Get() KeyManager
    }

    identity_Provider ..|> IdentityProvider : Implements
    wallet_Service ..|> WalletService : Implements
    wallet_Service --> identity_Provider : Uses
    wallet_Service --> role_Role : Uses (via RoleRegistry)
    role_Role --> membership_KeyManagerProvider : Uses (via LocalMembership)

    note for membership_KeyManagerProvider "Handles low-level crypto<br/>and identity verification"
    note for wallet_Service "High-level management<br/>of wallets and roles"
```

### Wallet Registry concurrency

`role.Registry` (`token/services/identity/role/registry.go`) holds the per-role wallets behind
`wallet.Service`. `RegisteredWallets` is live state the registry owns, not a cache. Its contract:

*   **`WalletMu` guards the `RegisteredWallets` map only.** It is taken as a short `RLock` for map reads and a
    short `Lock` for map writes. It is never held while calling out to the identity provider, the
    wallet store, or the wallet factory.
*   **`WalletFactory.NewWallet` is always called with no registry lock held.** The factory receives the
    registry itself as `IdentitySupport`, so it may call back into it (e.g. `BindIdentity`, or
    registering the wallet it is building) while the wallet is under construction. `sync.RWMutex` is
    not reentrant, so holding `WalletMu` across `NewWallet` would deadlock such a factory. Wallet
    construction is also expensive (idemix pseudonym generation, store reads and writes), so holding
    the lock across it would serialize every wallet creation for the role.
*   **Concurrent creations of the *same* wallet identifier are coalesced**, not serialized:
    `WalletByID` wraps construction in a `golang.org/x/sync/singleflight` group keyed by wallet id, so
    exactly one `NewWallet` call runs per wallet and all concurrent callers receive the same wallet
    instance. Creations for *distinct* wallet identifiers run in parallel.
*   **A caller is never failed by another caller's cancellation.** `singleflight` is not
    context-aware: it hands the winning goroutine's value *and* error to everyone who joined the same
    flight, and the winner builds the wallet with its own context. `WalletByID` therefore waits on its
    own context rather than the winner's — a caller whose context is cancelled while it waits returns
    that cancellation immediately, and the creation carries on for whoever else is waiting on it — and
    a flight that failed only because *another* caller's context was cancelled is retried instead of
    reported, up to a small bound. What a caller still shares with the flight is the wallet itself:
    the instance handed to every caller is the one the winner built.
*   **Nothing is registered once `Done` has run.** Because construction happens outside `WalletMu`,
    it can overlap `Done`, which drops the map and closes the wallets it held. A creation that
    completes after that point releases the wallet it built (closing it, if it holds resources) and
    returns an error rather than repopulating the map, since a wallet added afterwards would be
    closed by nobody.

A `WalletFactory` implementation must therefore be safe to call concurrently for distinct wallet
identifiers, and may assume no registry lock is held when it is invoked.

A wallet identifier registered with a `nil` wallet counts as absent, both on the fast path and when
creation double-checks the map; a factory that returns no wallet and no error is reported as an
error.

### Wallet accessor error contract

`wallet.Service`'s role accessors — `OwnerWallet`, `IssuerWallet`, `AuditorWallet`,
`CertifierWallet`, and the `RegisterOwnerIdentity` / `RegisterIssuerIdentity` /
`OwnerWalletIDs` delegators — return a typed error rather than panicking on a
misconfiguration or a non-conforming implementation:

*   **Missing role registry.** If `RoleRegistries` has no (or a `nil`) entry for the role
    the accessor indexes into, the accessor returns `no registry configured for <role> role`
    instead of a nil-interface method-call panic. `NewService` does not reject an incomplete
    `RoleRegistries` up front; the guard is applied lazily, at first use of the affected role.
*   **Wrong wallet type.** A `RoleRegistry.WalletByID` implementation that returns a
    `driver.Wallet` not satisfying the concrete role interface the accessor expects (e.g. a
    wallet that does not implement `driver.OwnerWallet`) yields
    `wallet [<concrete-type>] for <role> role lookup [<id>] does not implement the expected wallet interface`,
    rather than a failed type assertion panicking the calling goroutine. The message reports the
    wallet's concrete Go type (via `%T`) and the lookup id, never the wallet's own id, so the
    error path stays panic-free even when the registry hands back a typed-nil wallet whose type
    *fails* the assertion. This is the failure mode a custom or partially-implemented
    `WalletFactory` can produce.
*   **Nil wallet.** A registry that returns a wallet which is nil — either a nil
    `driver.Wallet` interface, or a non-nil interface wrapping a nil pointer whose concrete type
    *does* satisfy the expected role interface (so the type assertion succeeds) — yields
    `registry for <role> role returned a nil wallet for lookup [<id>]`. Without this guard the
    accessor would hand the typed-nil back to the caller, whose first method call (e.g.
    `wallet.ID()` in `authorization.IsMine`) would then panic.

Each guard above also emits a `Warn`-level log when it trips, because the main consumers in
`token/core/common/authorization.go` treat any accessor error as "not my wallet" and degrade
silently — so a mis-wired role would otherwise leave no trace. The guards never trip for the
shipped drivers, which always wire all four roles with the correct wallet types, so this adds
no log noise on a correctly configured node.

`Service.Wallet` (the best-effort owner-then-issuer resolver) still treats these as
"no wallet found" and returns `nil` to its caller, but it now logs the dropped owner/issuer
accessor error at debug level rather than discarding it silently — so a misconfiguration
(e.g. no owner *and* no issuer registry) that makes `Wallet` return `nil` leaves a trace,
while the explicit accessors still surface the error to their callers.

### LocalMembership

The `LocalMembership` component (`token/services/identity/membership`) plays a pivotal role in managing local identities for a specific role (e.g., Owner, Issuer).

*   **Binding**: Each instance is bound to a list of **Key Managers**.
*   **Identity Wrapping**: When a Key Manager generates an identity (based on the configuration), `LocalMembership` automatically wraps it using `WrapWithType`. 
    This ensures that the generated identity carries the correct type information required by the system (as defined in `token/services/identity/typed.go`).
*   **Role Implementation**: `LocalMembership` serves as the foundational implementation for `role.Role`. 
    When you interact with a Role to resolve an identity or sign a transaction, you are effectively delegating to the underlying `LocalMembership`.
*   **Loading**: `Load` first registers the identities coming from the configuration, then the configurations persisted in the identity store.
    Stored configurations are resolved concurrently — `KeyManagerProvider.Get` must support concurrent calls for distinct configurations, and
    each returned `KeyManager` must either be independently owned by the caller or safe for concurrent `EnrollmentID` calls — and the results
    are committed to the in-memory indices sequentially in the original store order, so identity ordering (e.g. fallback default selection,
    same-name tie-breaks) is deterministic. A stored configuration with the same `(ID, URL)` as a configured one is skipped.
*   **Same-name resolution**: identities sharing a name are kept ordered by priority, and a lookup by that name returns the first one. An
    identity matching one of the `Load` target identities gets the highest priority (`MaxPriority`); otherwise the priority is the index of
    the `KeyManagerProvider` that loaded it. Among equal priorities the identity registered first wins.
*   **Reloading replaces, it does not merge**: `Load` may be called more than once on the same `LocalMembership`, and each call is a full
    replacement of the in-memory view. It resets **all four** indices — `localIdentities`, `localIdentitiesByName`,
    `localIdentitiesByConfig` and `localIdentitiesByIdentity` — plus the cached default identifier, so an identity that was present only in an
    earlier `Load` no longer resolves. `localIdentitiesByIdentity` is the map consulted after a miss on `localIdentitiesByName` (by both
    `lookup` and `getLocalIdentity`, reached from `GetIdentifier` and `GetIdentityInfo`); leaving it unreset was the stale-read fixed for
    [#2073](https://github.com/LFDT-Panurus/panurus/issues/2073). Anything added to `LocalMembership` that indexes identities must be reset
    there too.
*   **Teardown**: `Close` releases every `KeyManager` this membership loaded (those implementing `Close`), unregisters its own `conf_id`s from
    the `SignerRouter` (see below), and unsubscribes from the identity-store notifier. It is idempotent.

### Example: Wiring Services

The following example demonstrates how these services are instantiated and wired together, as seen in the ZKATDLog driver:

```go
func (d *Base) NewWalletService(...) (*wallet.Service, error) {
    // 1. Create Identity Provider
    identityProvider := identity.NewProvider(...)

    // 2. Initialize Membership Role Factory
    roleFactory := membership.NewRoleFactory(...)

    // 3. Configure Key Managers (e.g. Idemix and X.509 for Owner role)
    // we have one key manager to handle fabtoken tokens and one for each idemix issuer public key in the public parameters
    kmps := make([]membership.KeyManagerProvider, 0)
    // ... add Idemix Key Manager Providers ...
    kmps = append(kmps, x509.NewKeyManagerProvider(...))

    // 4. Create and Register Roles
    roles := role.NewRoles()
    
    // Owner Role (with anonymous identities)
    ownerRole, err := roleFactory.NewRole(identity.OwnerRole, true, nil, kmps...)
    roles.Register(identity.OwnerRole, ownerRole)
    
    // Issuer Role (no anonymous identities)
    issuerRole, err := roleFactory.NewRole(identity.IssuerRole, false, pp.Issuers(), x509.NewKeyManagerProvider(...))
    roles.Register(identity.IssuerRole, issuerRole)
    
    // ... Register Auditor and Certifier roles ...

    // 5. Create Wallet Service with the registered roles
    return wallet.NewService(
        logger,
        identityProvider,
        deserializer,
        // Convert the roles registry into the format expected by the wallet service
        wallet.Convert(roles.Registries(...)),
    ), nil
}
```

### Signer resolution

`Provider` keeps no signer cache. Every `GetSigner` resolves the signer again, via the
[`SignerRouter`](#signerrouter-conf_id-pinned-fast-path) when the identity's `conf_id` pins it to a
`KeyManager`, otherwise via the probing fallback deserializer. That re-runs the key load and, for
Idemix on the fallback path, the sign+verify probe, but it is not a database round trip: the identity
store caches signer and audit info (5000 entries each), and the signer info row that marks the
identity as ours is written once, on the first resolution.

The exception is an **ephemeral** signer (`RegisterEphemeralSigner`, used by HTLC claim and reclaim):
nothing can rebuild it, so it stays in memory for the process lifetime and is the first thing
`GetSigner` and `IsMe` look at.

### SignerRouter (conf_id-pinned fast path)

`GetSigner`'s default resolution path is a **fallback deserializer**: a linear scan across every `KeyManager` registered under the identity's type, each probed with a cryptographic sign+verify to find the one that actually matches. `SignerRouter` (`token/services/identity/signer_router.go`) is an optional fast path that skips this scan-and-probe entirely: it resolves the `conf_id` an identity was bound under (via a `ConfIDResolver`) and dispatches straight to the single `KeyManager` registered for that `conf_id`.

*   **Wiring**: a driver builds a `SignerRouter` with `identity.NewSignerRouter(m *Metrics)`, registers `KeyManager`s against their `conf_id` with `Register`, sets a `ConfIDResolver` with `SetConfIDResolver`, and attaches it to the `Provider` with `Provider.SetSignerRouter`. See `token/core/fabtoken/v1/driver/ws.go` and the zkatdlog equivalent.
*   **Fallback semantics**: `Resolve` returns `ok=false` (never an error) whenever routing cannot be attempted (no resolver set, no `conf_id` mapping, no `KeyManager` registered for it) or the routed `KeyManager` itself fails — callers always fall back to the probing deserializer in that case, never treating it as a hard failure.
*   **Probe-free deserialization**: when the registered `KeyManager` also implements `idriver.ProbeFreeSignerDeserializer`, `Resolve` calls `DeserializeSignerNoProbe` directly, skipping the cryptographic probe that the fallback path relies on to catch a mismatched `KeyManager`. This is only safe because the `conf_id` already pins the identity to exactly one `KeyManager`.
*   **Teardown**: a registration pins its `KeyManager` — and, for idemix, the BCCSP instance behind it — for as long as the entry lives, so registrations have an explicit lifecycle:
    *   `Unregister(confIDs ...string)` drops specific entries. `LocalMembership.Close` calls it with the `conf_id`s of its own local identities right after closing their `KeyManager`s, so a released `KeyManager` is never left routable with the probe skipped. Because `conf_id` is derived from `(ID, Type, URL)` with `Type` being the membership's identity type, one role's teardown cannot unpin another's entries.
    *   `Close()` drops every entry, for tearing down a whole router. It does not close the `KeyManager`s themselves — the router borrows them; `LocalMembership` owns them. The router stays usable afterwards.
    *   `Len()` reports how many bindings are currently held.
    *   Both are idempotent, and unregistering an unknown `conf_id` is a no-op. After either, `Resolve` reports `ok=false` for the affected identities and callers fall back to the probing deserializer — correct, just without the fast path.

#### conf_id must be collision-free

Because the probe is skipped, routing correctness rests entirely on `conf_id` identifying **exactly one** configuration. A `conf_id` is minted by `AddConfiguration` from `driver.IdentityConfiguration.UniqueID()` — the hash of `CompositeKey()`, an encoding of the `(ID, Type, URL)` tuple (`token/driver/wallet.go`) — and thereafter lives in `identity_configurations.conf_id`. That encoding joins the three fields with `@` and escapes any `@` or `\` occurring **inside** a field, so distinct tuples always produce distinct keys.

The escaping is what makes the encoding injective. Joining the fields unescaped would let `{ID: "a@b", Type: "c"}` and `{ID: "a", Type: "b@c"}` produce the same `conf_id`; `SignerRouter.byConfID` would then hold a single entry for the two configurations and hand identities of one to the other's `KeyManager` — with the probe skipped, nothing detects it, and it surfaces later as invalid signatures rather than as a routing error.

Three consequences worth knowing:

*   **The escaping is byte-level, not rune-level.** `escapeConfigKeyField` walks its input a byte at a time. Both delimiters are ASCII, so decoding UTF-8 buys nothing — and costs correctness: ranging over a Go string yields `utf8.RuneError` for each byte that is not valid UTF-8, which would substitute a replacement character for the original byte and make `{ID: "\xff@"}` and `{ID: "\xfe@"}` encode identically. `URL` is a filesystem path, and paths are not required to be valid UTF-8, so the encoder treats every field as an opaque byte string.
*   **`configKey` shares the encoding.** `LocalMembership.configKey` (`token/services/identity/membership/lm.go`), which keys the in-memory `localIdentitiesByConfig` index, delegates to the same `CompositeKey()`. The in-memory index and the persisted `conf_id` therefore cannot disagree about whether two configurations are the same one.
*   **`conf_id` is stored state, so it is read back rather than recomputed.** A field containing neither `@` nor `\` is left untouched by the escaping, so for those configurations `conf_id` is byte-identical to what the pre-escaping scheme produced. Every other configuration gets a different value — and that set is **wider** than the set of configurations that could actually collide: a lone `{ID: "alice@org1", Type: "idemix", URL: "/msp"}` changes `conf_id` even though it never had an ambiguous partner. Since `ID` comes from directory entries (`registerLocalIdentities`) and `URL` is a filesystem path, `@` in one of these fields is ordinary rather than exotic.

    That matters because `conf_id` is a `UNIQUE` column of `identity_configurations` and the target of the `wallets.conf_id` foreign key, while `commitLocalIdentity` looks a configuration up by `(id, type, url)` — so it never rewrites a stored `conf_id` in response to an encoding change. Recomputing the identifier for such a configuration therefore yields one that no `identity_configurations` row carries, and `WalletStore.StoreIdentity` fails the foreign key: `FOREIGN KEY constraint failed`. In practice the node can no longer mint a pseudonym or serve `RegisterRecipient`, so it cannot receive tokens.

    For that reason `conf_id` is treated as what it is — persisted state. `LocalMembership.confIDFor` reads it back with `IdentityStoreService.GetConfigurationID` and binds identities under the stored value, falling back to `UniqueID()` only for a configuration that is not in the store yet, where it is exactly what the following `AddConfiguration` writes. Configurations stored before the encoding changed keep their original `conf_id` indefinitely; ones created afterwards get the unambiguous encoding. No migration is needed, and nodes running either release agree on the identifier for the same configuration — which an in-place migration could not guarantee during a rolling upgrade.

    This holds for the SQL backend, which stores `conf_id` in a column and can hand back exactly what it wrote. The kvs backend (`token/services/storage/db/kvs/identitydb.go`) serialises the whole `IdentityConfiguration` under a composite key and keeps no separate `conf_id`, so `GetConfigurationID` re-derives it from the stored record — with the *current* encoding. There is no foreign key there for a changed identifier to violate, so nothing hard-fails; instead a configuration stored before the change is reported with a new `conf_id`, while `WalletStore.GetConfID` — the `ConfIDResolver` the router is wired to — still returns the original one for the identities already bound to it. `SignerRouter.byConfID` therefore misses for those identities and every resolution falls back to the probing deserializer: correct, but without the fast path. Newly registered configurations are unaffected.

#### Metrics

`identity.Metrics` (`token/services/identity/metrics.go`) instruments both `Provider.GetSigner` and `SignerRouter`, sharing one `Metrics` instance built with `identity.NewMetrics(provider)` (a `nil` provider yields a `disabled.Provider`-backed noop):

| Metric | Type | Labels | Purpose |
|:-------|:-----|:-------|:--------|
| `identity_signer_resolutions_total` | Counter | `network`, `channel`, `namespace`, `outcome` = `ephemeral` \| `routed` \| `fallback` | How each `GetSigner` call was ultimately resolved. |
| `identity_get_signer_duration_seconds` | Histogram | `network`, `channel`, `namespace`, `path` = `ephemeral` \| `routed` \| `fallback` | `GetSigner` wall-clock time by resolution path; compares the latency saved by skipping the probe. |
| `identity_signer_router_registrations_total` | Counter | `network`, `channel`, `namespace` | `conf_id`→`KeyManager` bindings registered with the `SignerRouter`. A near-zero count in production means routing is never populated and every call falls back. |
| `identity_signer_router_no_probe_errors_total` | Counter | `network`, `channel`, `namespace` | Failures of the probe-free deserialization path — since that path skips the cryptographic check, a non-zero count is worth investigating as a `conf_id` routing bug. |

> **Note:** `provider` here is a `NewTMSProvider`-wrapped `Provider` (see [Driver Metrics](../drivers/metrics.md#pitfall-labelnames-must-include-network-channel-namespace)), which binds `network`/`channel`/`namespace` on every metric via `.With(...)` before returning it. Every `CounterOpts`/`HistogramOpts` above must therefore declare those three as `LabelNames` in addition to its own label(s), or the metric panics with "inconsistent label cardinality" on first use. This is exactly the bug that crashed the DVP/DLog integration suite in `SignerRouter.Register` before it was fixed.

## Wallet Lifecycle and Recipient Data Caching

Anonymous owner wallets hand out a fresh pseudonym for every payment. Generating one is
expensive (an Idemix pseudonym plus a registry binding), so `AnonymousOwnerWallet` keeps a
pre-provisioned buffer of recipient data.

| Cache | Buffers | Sized by |
|:------|:--------|:---------|
| `role.RecipientDataCache` (`token/services/identity/role/cache.go`) | `driver.RecipientData` (pseudonym + audit info) for one wallet | `wallets.owners[].cacheSize`, falling back to `wallets.defaultCacheSize` (see [configuration](../configuration.md)) |

This is the only buffer in front of pseudonym generation: the idemix key manager itself is
not cached, since a second buffer over the same generator adds queue depth, not throughput.

`wallets.owners[].cacheSize` is a `*int`: `0` means *no cache*, an absent field falls back to
`wallets.defaultCacheSize`, and a negative size is treated as `0`. There is no built-in
default size: with both keys absent the cache is off.

Both follow the same contract:

*   **Provisioning is lazy.** The background goroutine is started by the first request, and
    only when the configured size is greater than zero. With a size of zero the cache is
    disabled: every request goes straight to the backend, without paying the 5 ms timeout
    described below.
*   **Requests never wait on the cache.** A request that does not find a buffered entry
    within a short timeout (5 ms) generates the data on the spot instead of blocking, so a
    slow backend degrades latency rather than stalling the caller. A cancelled caller
    context aborts the request immediately.
*   **A failing backend backs off, and is observable.** The provisioning loop logs the
    failure, increments a counter and waits one second before retrying, so a broken
    identity backend cannot turn pre-provisioning into a busy loop — and the condition can
    be alerted on instead of only appearing in the logs.
*   **`Close()` is mandatory and idempotent.** It cancels the background context, which
    terminates the provisioning goroutine even while it is parked on a full buffer or
    inside a retry backoff. A cache that is never closed keeps its goroutine, its channel
    and its backend closure alive for the lifetime of the process. After `Close()` the
    cache still serves requests from the backend; it simply stops pre-provisioning.

Each cache persists the nym key of every pseudonym it pre-generates. See
[Owner Wallet Key Store Growth](identity-keystore-growth.md) for the resulting growth formula.

### Cache metrics

| Metric | Type | Cache | Purpose |
|:-------|:-----|:------|:--------|
| `recipient_data_cache_level` | Gauge | `RecipientDataCache` | Entries currently buffered. Counted only once an entry is really in the buffer, so it cannot drift upward when the producer is blocked. |
| `recipient_data_provision_failures_total` | Counter | `RecipientDataCache` | Failed pre-provisioning attempts. A rising rate means the identity backend is failing and requests are falling back to the slower on-demand path. |

> **Note:** this provider is `NewTMSProvider`-wrapped, so every `GaugeOpts`/`CounterOpts`
> above must declare `network`, `channel` and `namespace` in `LabelNames` — omitting them
> panics with "inconsistent label cardinality" on first use. See
> [Driver Metrics](../drivers/metrics.md#pitfall-labelnames-must-include-network-channel-namespace).

### Who calls `Close()`

Application code does not normally close the cache itself: it is released by the existing
teardown chain when a token management service is unloaded, for instance when its public
parameters are updated.

```
core.TMSProvider.Update            (token/core/tms.go)
  └── Service.Done()               (token/core/common/tms.go)
        └── wallet.Service.Done()  (token/services/identity/wallet/service.go)
              └── role.Registry.Done()
                    ├── Close() on every wallet it created that holds resources
                    │     └── AnonymousOwnerWallet.Close() → RecipientDataCache.Close()
                    └── Role.Done() → LocalMembership.Close()
```

`LocalMembership.Close()` is best-effort: it releases its key managers, then unsubscribes
from the identity store's change notifier. If the store cannot supply a notifier — because
it does not support one (`storage.ErrNotSupported`) or because it fails outright — the
unsubscribe step is skipped and, in the failure case, logged. `Close()` returns no error and
must never panic, since it runs on the shutdown path of an already-degraded node.

`role.Registry.Done()` closes wallets through a local `interface{ Close() }` assertion
rather than through `driver.Wallet`, so wallet types with nothing to release need not
implement a no-op `Close()`. If you add a wallet type that owns a goroutine, a ticker or
any other resource, give it a `Close()` method and it will be released automatically.

> **Note:** tests that exercise an anonymous owner wallet should `t.Cleanup(w.Close)`,
> otherwise each test leaves a provisioning goroutine behind for the rest of the run.

## Identity Registration Checks

Every path that binds something to an identity — audit info, token metadata, signer info, a signer —
first requires the identity to be **non-empty**, and refuses it outright otherwise. This is not
input tidying. Identity rows and the provider's caches are keyed by `Identity.UniqueID()`, which maps
the empty identity to the literal string `<empty>` rather than to a hash, so every empty identity
would collapse onto one row and one cache entry: one caller's audit info would be readable by any
other empty-identity lookup, and a signer registered for one would be handed back for another. The
guard therefore also applies to ephemeral registrations, which write nothing to storage but populate
the provider's in-memory signer stores.

## Ephemeral Signers

An ephemeral signer (`RegisterEphemeralSigner`, used by HTLC claim and reclaim) is never persisted,
so the provider's copy is the only one. It is therefore held in a store that never evicts: a claim
signer carries the preimage and a reclaim signer wraps another signer, so nothing can rebuild either.
Such an entry lives for the process lifetime.

Two further checks apply where the information to make them exists:

*   `wallet.Service.RegisterRecipientIdentity` matches the recipient identity against its audit info
    (`Deserializer.MatchIdentity`) and requires that an **owner verifier can be derived from it**. An
    identity no verifier can be built from is one whose tokens could never be spent, and both checks
    route through the same typed-identity deserializer, so the second cannot reject an identity the
    first accepts.
*   `token.SignatureService.RegisterSigner` and `RegisterEphemeralSigner` require that a **verifier
    is derivable** from the identity a signer is being bound to. The owner deserializer is the one
    asked: every driver in the tree builds `common.NewDeserializer` from a single
    `TypedVerifierDeserializerMultiplex`, so the owner, issuer and auditor deserializers are the same
    object and route by identity type rather than by role. They deliberately do not compare a
    supplied `Verifier` against the identity; `driver.Verifier` exposes only `Verify`, so there is no
    canonical key to compare.

On the read side, `GetAuditInfo`, `GetTokenInfo`, and (on the SQL backend) `GetSignerInfo` locate a
row by identity hash and then compare the **stored** identity against the requested one before
returning or caching anything, so a hash-addressed read cannot silently return another identity's
data. For the full posture, including the KVS backend's inability to make the last comparison, see
[**Store Integrity Verification**](../security/store_integrity_verification.md).

## Identity Types

The Identity Service leverages a wrapper called **TypedIdentity** to support various identity schemes uniformly. 
This allows Panurus to be extensible and capable of handling different cryptographic requirements.

### TypedIdentity

`TypedIdentity` (defined in `token/services/identity/typed.go`) acts as a generic container. 
It wraps the raw identity bytes with a type label, enabling the system to verify deserializers and process signatures correctly without hardcoding implementation details.

*   **Encoding**: ASN.1 encoded `SEQUENCE`.
*   **Structure**:
    - `Type` (string): The identifier of the identity scheme (e.g., `"x509"`, `"idemix"`).
    - `Identity` (bytes): The raw payload of the identity, specific to the key manager.

#### Canonical encoding requirement

The **DER envelopes** of an identity must be the canonical encoding of the value they decode to — exactly one byte string per logical envelope:

*   `marshal.DecodeIdentity` (the `TypedIdentity` envelope decoder in `token/services/identity/marshal`) pins the outer `SEQUENCE`'s declared length to the end of the buffer, requires the read position to land exactly on the last byte after the final field (`ErrTrailingBytes`), rejects non-minimal DER length encodings — a length that fits the short form written in the long form, or a long form with leading zero bytes (`ErrNonMinimalLen`) — and rejects non-minimal `INTEGER` contents, i.e. a redundant leading `0x00`/`0xFF` in the type field (`ErrNonMinimalInt`).
*   Envelopes decoded with `encoding/asn1` (`MultiIdentity`, `PolicyIdentity`, `MultiSignature`, `PolicySignature`) go through `marshal.UnmarshalCanonicalDER`, which rejects any bytes left over after the top-level value **and** re-encodes the decoded value to require it reproduces the input byte-for-byte (`ErrNonCanonical`). The second check is the load-bearing one: `asn1.Unmarshal`'s `rest` return only reports bytes *after* the top-level TLV, while `encoding/asn1` silently discards `SEQUENCE` elements the destination struct has no field for and accepts `T61String`/`IA5String`/`GeneralString` where a `UTF8String` was declared — neither of which leaves anything in `rest`.

The reason is `Identity.UniqueID()`: it hashes the **raw** identity bytes rather than a canonicalised form of the decoded value, and it is the lookup key throughout the identity and wallet layers (`role/registry.go`'s fast-path wallet lookup, the identity store's signer and audit info caches, and so on). Any two byte strings that decode to the same logical identity but hash differently give that one identity two cache slots — a token paid to the second spelling still verifies, because verification works on the decoded value, but never resolves to its owner's wallet, because the lookup works on `UniqueID()`. Both producers of these bytes — `appendTLV` in the `marshal` package and `encoding/asn1.Marshal` for legacy encodings — already emit minimal lengths, minimal integers and no undeclared elements, so the stricter decode rejects nothing this tree ever writes. That last statement is about data written by *this* encoder — see **Upgrade considerations** below for bytes that are already persisted.

**What this does not cover.** The guarantee is about the envelopes, not about everything reachable through them:

*   **The legacy type spellings remain a `UniqueID()` split, and it is the same class of problem as the one above.** `DecodeIdentity` folds `INTEGER 2`, `UTF8String "x509"` and `PrintableString "x509"` onto the same type for compatibility with identities written by older versions of this SDK. For one x509 identity that is three accepted byte strings and therefore three `UniqueID()`s:

    ```
    3006 020102       040150   -> {Type: 2, "P"}   uid NQ5fFHOcay5c
    3009 0c0478353039 040150   -> {Type: 2, "P"}   uid FK3RQ1kfFhZG
    3009 1304783530 39 040150  -> {Type: 2, "P"}   uid f4VvsY1uwzTB
    ```

    A token paid to the second or third spelling of a victim's identity verifies — validation decodes type 2 and checks the payload's cert — but does not resolve to that owner's wallet. The checks above reduce this set from unbounded to exactly three; closing it to one cannot be done in the decoder, because the older spellings may exist in persisted data. It needs a rule at the validator boundary: require the `INTEGER` spelling for identities in *new* transactions while still decoding the others for reads. Out of scope here, tracked separately.
*   **The HTLC script payload is JSON, and it is the widest remaining `UniqueID()` split.** An `htlc.Script` is JSON-encoded into the `TypedIdentity` payload and decoded with `json.Unmarshal` (`interop/htlc/deserializer.go`). That wrapper (`token/core/common/encoding/json`) does set `DisallowUnknownFields`, so an injected member is rejected — but it decodes with a single `Decoder.Decode`, which reads one value and **ignores every byte after it**. Insignificant whitespace, member reordering, equivalent string escapes, alternate `time.Time` spellings for `Deadline`, and arbitrary trailing junk all decode to the identical logical `Script` under a different `UniqueID()`:

    ```
    canonical        {"Sender":"c2VuZGVy…",…}           -> uid HtE0njeLZx3b…
    leading space    <SP>{"Sender":"c2VuZGVy…",…}       -> uid F5+Z6ceT5HPM…
    trailing space   {"Sender":"c2VuZGVy…",…}<SP>       -> uid awLaNBD0sGt/…
    trailing junk    {"Sender":"c2VuZGVy…",…}GARBAGE    -> uid NA8HzwEzfcQT…
    pretty-printed   json.MarshalIndent of that Script  -> uid xQHjVL91jwdh…
    ```

    Unlike the legacy type spellings above, this set is **unbounded** rather than capped at three, because any suffix yields another accepted spelling. The `TypedIdentity` envelope wrapping the script is covered by the checks above; its payload is not. Closing it needs the JSON equivalent of `UnmarshalCanonicalDER` — reject trailing bytes after the top-level value, and re-encode-and-compare — applied at the five `*Script` decode sites in `interop/htlc/deserializer.go` (lines 71, 103, 126, 178, 244) and the two `ScriptInfo` ones (184, 221). Out of scope here, tracked separately.
*   The payload inside the `TypedIdentity` `OCTET STRING` is **protobuf** for x509 and idemix identities (`x509/crypto/config.go`, `idemix/crypto/deserializer.go`), not DER. Protobuf permits field reordering and redundant varints, so those payload bytes remain malleable and the checks above say nothing about them.

**Upgrade considerations.** `DecodeIdentity` runs on every owner identity during validation, and `MultiSignature`/`PolicySignature.FromBytes` run inside `Verifier.Verify`, so tightening them changes *which transactions are valid*. The tightening is deliberately **ungated** — there is no public-parameters or capability flag for it, matching the precedent set by the nesting-depth and fan-out limits added alongside it. Two consequences follow from that choice:

*   During a rolling upgrade, an upgraded and a non-upgraded validator can reach opposite decisions on the same transaction. For commit-time validation that is a divergence, not a fail-safe, so validators should be upgraded together rather than incrementally.
*   A token already committed to a non-canonically-encoded owner identity becomes unspendable, because its verifier can no longer be deserialized. Before this change such bytes decoded successfully and merely resolved to the wrong `UniqueID()`. Only a producer outside this tree emits them — every encoder here is already minimal — so no token written by this SDK is affected.

This applies to identity decoding only. Signature parsing (`x509/crypto/ecdsa.go`, `idemixnym/nym/signer.go`) stays deliberately lenient: those bytes come from external signers and HSMs whose DER encoders are routinely non-minimal in ways that are still valid for signature purposes. The `MultiSignature` / `PolicySignature` *envelopes* are strict, because we always produce them ourselves; the individual signatures they carry are not.

### Default Key Managers

The identity service includes two primary implementations for concrete identities:

#### 1. X.509
Standard PKIX identities.
*   **Identity (Payload)**: A standard X.509 certificate.
*   **Audit Info**: JSON-encoded `AuditInfo` structure containing the Enrollment ID and Revocation Handle.
    - `EID` (string): The enrollment identifier.
    - `RH` (bytes): The revocation handle.
*   **Encoding**:
    - `TypedIdentity` payload: Raw X.509 certificate bytes.
    - Audit Info: JSON.
*   **Audit Info Matching**: The audit info matches a certificate when `EID` equals the certificate's common name (left of any `@`) and `RH` equals the base64 SHA-256 of its PKIX public key.
*   **Usage**: Ideal for infrastructure components (nodes, services) or scenarios where anonymity is not required.
*   **Implementation**: `token/services/identity/x509`.

##### Expected Folder Structure
The X.509 Key Manager expects a specific folder structure when loading configurations from a local directory. It supports loading public signing certificates and, optionally, private keys for signing capabilities.

###### Directory Structure
The cryptographic materials are stored in standard PEM format. By default, the directory layout is as follows:
```text
<dir>/
├── signcerts/
│   └── <cert>.pem          # Public signing certificate (X.509 PEM format)
└── keystore/
    └── priv_sk             # (Optional) Private key file (PEM format)
```

###### Detailed Structure Components
- **`signcerts/` (Required)**: This folder must contain at least one PEM-encoded X.509 certificate. The Key Manager loads the first valid PEM certificate found in this directory as the public identity/signer.
- **`keystore/` (Optional)**: This folder holds the corresponding private key. 
  - The private key file **must** be named exactly `priv_sk`.
  - The private key file can be in standard PEM formats such as `PRIVATE KEY`, `RSA PRIVATE KEY`, or `EC PRIVATE KEY`.
  - If the private key is present, the loaded `KeyManager` operates in **signing mode** (capable of generating signatures).
  - If the private key is absent, the `KeyManager` operates in **verifying-only mode** (only capable of verifying signatures).

###### Custom Key Store Directory
While `keystore` is the default directory name for the private key, a custom keystore directory name can be passed as an argument when initializing the key manager (e.g. to load `priv_sk` from `<dir>/<custom-keystore-name>/priv_sk`).

##### X.509 Owner Chain Validation

An X.509 owner certificate is not validated by default.
Its enrollment ID (EID) is the certificate `CommonName` up to the first `@`.
Any node can mint a self-signed certificate with `CN=victim` and claim the victim's EID.
Owner CA certificates in the public parameters close this gap.

**Scope.** Only FabToken supports owner CA certificates and CRLs (`X509OwnerRoots`, `X509OwnerIntermediates`, `X509OwnerCRLs`; see [FabToken public parameters](../drivers/fabtoken.md#public-parameters)).
ZKAT-DLOG does not enforce owner roots yet.
Its X.509 owners stay exposed to the forged-EID attack above.

**Activation.** The checks run only when the public parameters carry at least one root.
With no roots, the driver behaves exactly as before and logs one warning when it builds the wallet service.
The zero values `&x509.AuditMatcherDeserializer{}` and `&x509.AuditInfoDeserializer{}` also keep the old behaviour.

**Where the checks run.** The FabToken driver sets `x509.OwnerChainChecker` as the `Checker` of both structs:

*   `x509.AuditInfoMatcher.Match`. This serves `Deserializer.MatchIdentity`, so `wallet.Service.RegisterRecipientIdentity` rejects a forged recipient before it stores anything.
*   `x509.AuditInfoDeserializer.DeserializeAuditInfo`. This serves `deserializer.EIDRHDeserializer` (`GetEnrollmentID`, `GetRevocationHandler`, `GetEIDAndRH`), and through it the auditor and `Metadata.FilterBy`.

Wrapped identities (multisig, boolpolicy, HTLC) reach the same checks through their components.
For an HTLC script, `Match` checks the sender and the recipient.
`DeserializeAuditInfo` returns, and so checks, the recipient's audit info only.
The sender is not attributed to an EID.

**Where the checks do not run.** `IdentityDeserializer.DeserializeVerifier`, `GetOwnerVerifier` and the committer validator do not change.
A forged owner can still receive and spend tokens on the ledger.
The checks stop it from being attributed to an EID it does not own.
Commit-time validation is the same on upgraded and old nodes.

**Key algorithms.** x509 identities use ECDSA or ML-DSA (FIPS 204, parameter sets 44, 65 and 87). Both can coexist in one deployment, including an ML-DSA leaf under an ECDSA root and the reverse.
The algorithm follows the certificate public key. Go 1.27 `crypto/x509` parses and verifies ML-DSA certificates.

*   ECDSA signs the SHA-256 digest of the message and encodes `{R,S}` in ASN.1 with low-S.
*   ML-DSA is pure: it signs the full message, with no pre-hash and no context. The signature is the raw FIPS 204 encoding, so any standard verifier accepts it.
*   The signing key is loaded from the PKCS#8 PEM in the identity config. The key must be a seed-only PKCS#8 key, which is the only form `crypto/x509` reads.
*   An ML-DSA-87 signature is 4627 bytes. The default `maxSignatureBytes` validation limit is 8 KiB so that it fits. Every validating peer must use the same value (see [configuration](../configuration.md)).
*   The BCCSP (`x509/crypto/csp`) keeps its own ML-DSA key types so that the KVS key store can persist them. The SKI is the SHA-256 of the raw public key, as in `fabric-lib-go`.

**Owner certificate (leaf) rules.** The certificate must:

*   be exactly one PEM `CERTIFICATE` block, with no headers and no bytes before or after it;
*   carry an ECDSA or ML-DSA public key;
*   not be a CA;
*   have no unhandled critical extensions;
*   chain to a root by signature, through at most 8 intermediates, honouring `MaxPathLen`. As in RFC 5280, self-issued CA certificates do not count towards `MaxPathLen`;
*   not be revoked by any CRL signed by its issuing CA, and no intermediate on the verified chain may be revoked by a CRL signed by its issuing CA.

The audit info must match the certificate: its EID must equal the CN-derived EID, and its revocation handle must equal the one derived from the certificate key.
The same parse serves the chain check and the EID/RH derivation.
The checker caches up to 1024 certificates that passed the chain check. It never caches failures.

**CA certificate rules.** `PublicParams.Validate` calls `crypto.NewOwnerCAs`. It requires:

*   each entry to be one strict PEM `CERTIFICATE` block of at most 64 KiB;
*   at most 64 entries in each list;
*   a CA: valid basic constraints with `IsCA`, and `CertSign` when key usage is set;
*   no name constraints extension. CAs with name constraints are rejected;
*   no unhandled critical extensions (critical extensions that `crypto/x509` does not process);
*   no certificate twice across both lists;
*   every intermediate to chain to a root;
*   no intermediates or CRLs without roots.

**CRL rules.** `PublicParams.Validate` also validates `X509OwnerCRLs`. It requires:

*   each entry to be one strict PEM `X509 CRL` block of at most 512 KiB;
*   at most 64 CRLs;
*   no duplicate CRLs;
*   no critical extensions on the CRL or on any revoked entry;
*   each CRL to be signed by at least one root or intermediate CA in the public parameters whose subject matches the CRL issuer and whose key usage (if set) includes `cRLSign`.

**What is not checked.** The chain walk checks signatures, CA flags, `MaxPathLen`, unhandled critical extensions, and revocation against `X509OwnerCRLs` only.
A certificate with an unhandled critical extension is rejected as leaf, intermediate or root.
It does not call `x509.Verify`.
It ignores validity and expiration dates of both certificates (`NotBefore`, `NotAfter`) and CRLs (`ThisUpdate`, `NextUpdate`, `RevocationTime`), because wall-clock time cannot be assessed deterministically on the ledger; expired certificates are accepted if not revoked, and expired or future-dated CRLs are still enforced.
It checks no extended key usage and no key usage of the owner certificate.

**One trust domain.** All roots share one EID namespace.
Any root or intermediate can certify any EID.
Add only CAs that you trust for every EID.

**Issuer and auditor exemption.** X.509 identities listed in `pp.Issuers()` and `pp.Auditors()` skip the chain, revocation, and leaf rules (CA flag and unhandled critical extensions).
The match is on the exact certificate bytes.
It runs before the strict PEM parse, so listed identities stored as non-canonical PEM (for example with trailing blank lines) are accepted.
The same bytes, when not listed, fail the strict parse.
Their audit info must still match the certificate.
Two cases are not exempt:

*   With an open issuer policy (empty `Issuers()`), unlisted X.509 issuers must chain to the roots too.
*   A composite issuer (for example a multisig) is exempt only as a whole. Its X.509 components are not exempt and must chain.

**Failure mode.** A failed check fails closed with `identity.ErrUntrustedIdentity`.
The EIDRH layer does not join it with `identity.ErrUnresolvableIdentity`.
So the auditor fails the audit instead of leaving the input unattributed.
Composite owners resolve their members in order and stop at the first error.
If an earlier member is unresolvable, the owner is unresolvable and stays unattributed. It never resolves to the enrollment ID of an untrusted member.
The circuit breaker does not count `ErrUntrustedIdentity` as a failure, so forged input cannot trip it.
When roots are set, the driver also logs a warning for each local owner identity that fails the checks.
It checks the owner identities present when it builds the wallet service, and each owner identity registered later with `RegisterIdentity`.
The warning does not block the identity. Its use fails with `identity.ErrUntrustedIdentity`.

**Residual risks.**

*   *Echo-path replay.* On the recipient echo path, `verifyRecipientAttestation` (`token/services/ttx/recipients.go`) accepts an empty signature. A peer can echo a genuine certificate of another owner with its audit info, and no key-ownership proof is required.
*   *CN collisions.* Two certificates with the same CN under the trusted CAs map to the same EID. The checks cannot tell them apart.

**Rollout.**

*   Old nodes ignore the new field. They keep the old behaviour, so the protection holds on upgraded nodes only.
*   Upgrade all node binaries before you publish public parameters with owner roots.
*   With roots set, X.509 audit info must carry the revocation handle (`RH`). Audit info with only an `EID` fails. Panurus key managers always set it.
*   Upgraded nodes run `Validate` on the owner certificates and reject public parameters that fail it. Old nodes accept them.
*   To rotate a root, add the new root, re-enroll the owners, then remove the old root.
*   Stored audit info is checked again at read time. Owners that do not chain to the current roots fail on every read.

#### 2. Idemix (Identity Mixer)
Advanced identity encryption based on Zero-Knowledge Proofs (ZKP).
*   **Identity (Payload)**: A **full Idemix signature** acting as a commitment to the user's attributes. It is encoded as a Protobuf `SerializedIdemixIdentity` message.
    - `NymPublicKey` (bytes): The pseudonym public key ($N = g^{sk} \cdot h^r$).
    - `Proof` (bytes): A zero-knowledge proof of credential possession and nym derivation.
    - `Schema` (string): The version of the credential schema.
*   **Audit Info**: JSON-encoded `AuditInfo` structure.
    - `EidNymAuditData`: Cryptographic data required to de-anonymize the Enrollment ID.
    - `RhNymAuditData`: Cryptographic data required to de-anonymize the Revocation Handle.
    - `Attributes` (array of bytes): The cleartext values of the attributes (e.g., EID at index 2, RH at index 3).
    - `Schema` (string): The credential schema version.
*   **Encoding**:
    - `TypedIdentity` payload: Protobuf.
    - Audit Info: JSON.
*   **Anonymity**: Users can prove they hold a valid credential without revealing their actual identity.
*   **Unlinkability**: Different transactions from the same user appear uncorrelated.
*   **Auditability**: Authorized auditors can reveal the Enrollment ID using the audit info.
*   **Signature Format**: Signatures are **nym signatures** (pseudonym-based) that do not carry attributes, providing unlinkability between transactions.
*   **Implementation**: `token/services/identity/idemix`.

##### Expected Folder Structure
The Idemix Key Manager expects a specific folder structure when loading configurations from a local directory. It supports two different formats for cryptographic configurations:

###### 1. Standard Idemix Format (Protobuf)
In this format, cryptographic materials are stored in binary protobuf format (generated by [idemixgen](https://github.com/IBM/idemix)). The directory structure is as follows:
```text
<dir>/
├── msp/
│   ├── IssuerPublicKey      # Issuer Public Key (binary protobuf)
│   └── RevocationPublicKey  # (Optional) Revocation Public Key (PEM)
└── user/
    ├── SignerConfig         # Signer configuration (binary protobuf, idemix `IdemixMSPSignerConfig`)
    └── SignerConfigFull     # (Optional) Full signer config with secret keys
```
> [!NOTE]
> `SignerConfigFull` is checked first and used if it exists when the service is configured to force the load of secret keys (i.e. `ignoreVerifyOnlyWallet` is set to `true`).

###### 2. Fabric-CA Idemix Format (JSON)
In this format (typically generated by Fabric-CA), the signer configuration is stored as a JSON file:
```text
<dir>/
├── IssuerPublicKey            # Issuer Public Key (binary protobuf)
├── IssuerRevocationPublicKey  # (Optional) Revocation Public Key (PEM)
└── user/
    └── SignerConfig           # Signer configuration (JSON format)
```

###### Revocation Public Key
The revocation public key (`msp/RevocationPublicKey` or `IssuerRevocationPublicKey`) is stored in the
configuration and imported by the Key Manager, which uses it to authenticate the credential revocation
information (CRI) carried by every signature it deserializes. A missing file is not an error; any other
read or import error is.

If no revocation public key is configured (including configurations persisted before this key was loaded),
the Key Manager logs a warning and CRI authentication is disabled.

> [!NOTE]
> Verifiers built from the public parameters (validators, auditors) have no revocation public key and
> do not authenticate the CRI.

###### Directory Path Fallback
To accommodate different deployment structures, the Key Manager performs directory resolution using a fallback strategy:
1. It first attempts to load the files directly from the configured directory (`<dir>`).
2. If this fails, it appends an extra `msp` path element to the directory (i.e., `<dir>/msp/`) and tries again (e.g. searching for `<dir>/msp/msp/IssuerPublicKey` and `<dir>/msp/user/SignerConfig`). The revocation public key is read relative to the same resolved directory. If both attempts fail, the returned error reports both causes.

##### Credential Verification at Load Time
When the loaded signer configuration carries secret key material (user secret key plus credential),
the Idemix Key Manager verifies the credential against the issuer public key while it is being
constructed. A credential that does not verify — whether the underlying BCCSP reports the failure as
an error or simply as a negative verification result — makes construction fail with
`credential is not cryptographically valid`; no key manager is returned. Configurations without
secret key material are loaded as verify-only (remote) key managers and skip this check.

#### 3. IdemixNym (Idemix with Pseudonym-based Identity)
An extension of Idemix that uses a **commitment to the Enrollment ID (EID)** as the identity instead of the full Idemix signature.
*   **Identity (Payload)**: A small **Nym EID** (a cryptographic commitment to the enrollment ID, $g^{sk} \cdot h^{r_{eid}}$).
*   **Audit Info**: JSON-encoded structure that extends the standard Idemix `AuditInfo`.
    - Includes all fields from Idemix `AuditInfo`.
    - `IdemixSignature` (bytes): The full Idemix signature that would have been the identity in the standard Idemix manager.
*   **Encoding**:
    - `TypedIdentity` payload: Raw bytes of the nym.
    - Audit Info: JSON.
*   **Signature Packaging**: Signatures are wrapped in an ASN.1 `SEQUENCE` containing:
    - `Creator` (bytes): The full Idemix signature (enabling verification against the IPK).
    - `Signature` (bytes): The actual pseudonym signature bytes.
*   **Enhanced Privacy**: The identity itself is a pseudonym (nym) rather than the full Idemix signature with attributes.
*   **Reduced Identity Size**: The nym EID is significantly smaller than a full Idemix signature, reducing storage and transmission overhead.
*   **Backward Compatible Auditability**: Maintains full auditability through the audit info, which contains both the nym proof and the original Idemix signature.
*   **Implementation**: `token/services/identity/idemixnym`.

**Key Differences from Standard Idemix:**

| Aspect | Idemix | IdemixNym |
|:-------|:-------|:----------|
| **Identity (Token Owner)** | Full Idemix signature with attributes | Nym EID (commitment to enrollment ID) |
| **Identity Payload Encoding** | Protobuf | Raw bytes |
| **Audit Info Encoding** | JSON | JSON (extended) |
| **Signature Encoding** | Raw bytes | ASN.1 (Creator + Signature) |
| **Identity Size** | Large (~several KB) | Small (~32-64 bytes) |
| **Storage Overhead** | High | Low |

#### Audit Info Deserialization (Idemix and IdemixNym)

Audit info is JSON and can arrive from a counterparty (recipient registration, auditing
flows), so both `crypto.AuditInfo.FromBytes`
(`token/services/identity/idemix/crypto/audit.go`) and `nym.AuditInfo.FromBytes`
(`token/services/identity/idemixnym/nym/audit.go`) treat their input as untrusted and reject
malformed payloads with an error.

Both decode through the project's strict JSON wrapper
(`token/core/common/encoding/json`, which sets `DisallowUnknownFields`) — the same logical type
must not be parsed more leniently just because it arrived through a different entry point.
`nym.AuditInfo` additionally rejects a payload that carries none of the promoted
`crypto.AuditInfo` fields: `encoding/json` leaves the embedded pointer nil in that case, and
`FromBytes` returning success there would hand the caller a value whose promoted methods and
fields nil-dereference. Both strictness gaps were closed for
[#2073](https://github.com/LFDT-Panurus/panurus/issues/2073).

`crypto.AuditInfo.Validate` guarantees only the four `Attributes` entries the default schema
needs, while the schema string travels in the same payload and selects the positions
`schema.DefaultManager` indexes — up to `Attributes[27]` for `w3c-v0.0.1`. `EidNymAuditOpts` and
`RhNymAuditOpts` therefore bounds-check before indexing and return an error for an
attribute-count/schema mismatch, rather than relying on callers to overwrite `Schema` with a
trusted value first (which `idemixnym.KeyManager.DeserializeAuditInfo` does do today).

`EidNymAuditData` and `RhNymAuditData` embed `mathlib` curve elements, which JSON-encode as
a curve ID plus the raw element bytes:

```json
{"EidNymAuditData":{"Nym":{"curve":3,"element":"..."},"Rand":{...},"Attr":{...}}}
```

`mathlib`'s `UnmarshalJSON` uses that curve ID to index its internal curve table **without a
bounds check**, so an out-of-range ID raises an `index out of range` panic from inside
`encoding/json`. Both `FromBytes` implementations therefore run their decode through
`crypto.UnmarshalAuditInfo`, which recovers that panic and returns it as an ordinary error:

```go
return crypto.UnmarshalAuditInfo(func() error {
    return json.Unmarshal(raw, a)
})
```

The guard wraps the real decode rather than pre-validating the payload's curve IDs, because
`mathlib` runs *during* `encoding/json`'s traversal: a separate validation pass has to
reproduce that traversal exactly to see every curve element the decode reaches, including
ones that never appear in the decoded result (a duplicate key overwriting an earlier value,
input after the first JSON value, a curve element following a type error). The same defect
is contained the same way in `FromG1Proto`
(`token/core/zkatdlog/nogh/protos-go/utils/proto.go`).

Where curve IDs arrive as plain data rather than through a third-party unmarshaler, prefer an
explicit bounds check instead — see `curveAt` in
`token/core/common/encoding/asn1/asn1.go` and `PublicParams.Validate` in
`token/core/zkatdlog/nogh/v1/setup/setup.go`.

#### Multiple Idemix Issuers

When public parameters list multiple Idemix issuer public keys (`IdemixIssuerPublicKeys`), the
zkatdlog driver handles `idemix` and `idemixnym` according to when each scheme binds the issuer key:

*   For standard `idemix`, `DeserializeVerifier` validates the zero-knowledge proof immediately, so
    `TypedVerifierDeserializerMultiplex.DeserializeVerifier` keeps its first-success short-circuit
    and avoids verifying the same identity against the remaining issuer keys.
*   For `idemixnym`, `DeserializeVerifier` only sees the opaque `NymEID` commitment and cannot
    identify the issuing key until `Verify` inspects the signature. When more than one issuer key
    is configured, the driver registers a single multi-issuer `idemixnym` deserializer whose
    verifier accepts a signature valid under any configured issuer key and whose audit matcher
    checks remaining issuers lazily if the first does not match.
*   For audit info matching on `TypedVerifierDeserializerMultiplex`, `MatchIdentity` tries each
    registered deserializer in order and stops on the first match, while `GetAuditInfoMatcher`
    collects all matchers when more than one deserializer is registered (returning the single
    matcher directly on the single-issuer fast path).

Composite owners (`boolpolicy`, `multisig`, `htlc`) delegate component resolution to the same
multiplex, so they inherit multi-issuer verification and auditing automatically without embedding
issuer identifiers in on-chain outputs.

### Other Identity Types

The architecture supports specialized identity types for complex use cases:

#### Multisig
Located in `token/services/identity/multisig`.
*   **Concept**: An identity that wraps multiple sub-identities.
*   **Identity (Payload)**: An ASN.1 encoded `MultiIdentity` sequence.
    - `Identities` (array of `TypedIdentity` bytes): The constituent identities.
*   **Audit Info**: JSON-encoded `AuditInfo` structure.
    - `IdentityAuditInfos` (array of `IdentityAuditInfo`): A list of audit information blobs for each constituent identity.
*   **Enrollment ID**: When the audit-info deserializer is built with the parent multiplex deserializer (`multisig.NewAuditInfoDeserializer(inner)`), the multisig identity reports the enrollment ID shared by all members. The fabtoken and zkatdlog drivers register it this way. The enrollment ID is empty when members span enrollment IDs, a member has no enrollment ID of its own (e.g. a nested composite spanning enrollments), a member's audit info is missing (e.g. an identity not registered locally), or `inner` is nil. A member count mismatch, zero members, an invalid identity, a non-empty member audit info that `inner` cannot resolve, or exceeding the composite depth or fan-out limits is an error. The enrollment ID is not serialized; the revocation handle stays empty.
*   **Encoding**:
    - `TypedIdentity` payload: ASN.1.
    - Audit Info: JSON.
*   **Usage**: Useful for requiring multiple signatures or representing a group of parties.
*   **Auditability**: Aggregates audit information for all underlying identities.

#### PolicyIdentity (Boolean-Expression-Governed Ownership)
Located in `token/services/identity/boolpolicy`.
*   **Concept**: An identity whose ownership is governed by a boolean expression over a set of component identities, enabling OR-style (any one signer suffices) and AND-style (all signers required) multi-party control without a fixed M-of-N scheme.
*   **Policy Expression Syntax**: A string using `$N` slot references and the operators `AND`, `OR`, and parentheses:
    - `$0 OR $1` — either component identity 0 or 1 can satisfy ownership alone.
    - `$0 AND $1` — both component identity 0 and 1 must sign.
    - `($0 OR $1) AND $2` — one of the first two parties plus the third must sign.
*   **Identity (Payload)**: An ASN.1-encoded `PolicyIdentity` sequence:
    - `policy` (UTF8String): the boolean expression, e.g. `"$0 OR $1"`.
    - `identities` (SEQUENCE OF OCTET STRING): ordered list of raw component identity bytes; `$N` indexes into this list.
*   **Audit Info**: JSON-encoded `AuditInfo` structure.
    - `IdentityAuditInfos` (array of `IdentityAuditInfo`): per-component audit info blobs in the same order as `identities`.
*   **Enrollment ID**: When the audit-info deserializer is built with the parent multiplex deserializer (`NewAuditInfoDeserializer`), the policy identity reports the enrollment ID shared by all component identities. Components with no enrollment ID of their own (e.g. a nested composite spanning enrollments), components whose audit info is missing (e.g. an identity not registered locally), or disagreeing components yield an empty enrollment ID; a missing component audit info takes precedence over subtype resolution, so an unknown component identity type carrying no audit info also yields an empty enrollment ID. A non-empty component audit info that cannot be resolved, an invalid component identity, or a component count mismatch is an error.
*   **Encoding**:
    - `TypedIdentity` payload: ASN.1 DER.
    - Audit Info: JSON.
*   **Signature Representation**: An ASN.1 `PolicySignature` (`SEQUENCE OF OCTET STRING`) where each slot corresponds to one component identity. A slot may be nil/empty when that component does not need to sign (valid for OR branches).
*   **Verification**: `PolicyVerifier.Verify` rejects a `PolicySignature` whose slot count differs from `len(Verifiers)`, then walks the AST memoising each `$N`'s outcome so a repeated reference verifies at most once. Every `$N` is additionally bounds-checked against the signature slots, the memo and `Verifiers` at the point each is indexed, and a nil `Verifiers` entry fails the reference: an out-of-range or unset slot is an unsatisfied reference, never a panic, independently of the length check in `Verify`.
*   **Implementation**: `token/services/identity/boolpolicy`.

#### HTLC (Hashed Time Lock Contract)
Located in `token/services/identity/interop/htlc`.
*   **Concept**: A script-based identity used primarily for interoperability mechanisms like atomic swaps.
*   **Identity (Payload)**: A JSON-encoded `Script` structure defining the swap conditions.
    - `Sender` (bytes): The wrapped identity of the sender.
    - `Recipient` (bytes): The wrapped identity of the recipient.
    - `Deadline` (uint64): The timeout period.
    - `HashInfo`: Information about the hash lock.
*   **Audit Info**: A JSON-encoded `ScriptInfo` structure.
    - `Sender` (bytes): The audit info for the sender's identity.
    - `Recipient` (bytes): The audit info for the recipient's identity.
*   **Encoding**:
    - `TypedIdentity` payload: JSON.
    - Audit Info: JSON.
*   **Behavior**: Validation involves satisfying the script conditions (e.g., providing the hash preimage).
*   **Parsing strictness**: the `Script` in a `TypedIdentity`, the `ScriptInfo` audit info and the `ClaimSignature` are all parsed with the strict JSON wrapper (`DisallowUnknownFields`), in `validator.go` and `info.go` as well as in `deserializer.go` — the validator must not accept a payload the deserializer would reject.
*   **Preimage comparison**: `MetadataClaimKeyCheck` compares the claim's preimage against the action's metadata entry with `subtle.ConstantTimeCompare`. Not a practical timing oracle today (the same transaction reveals the preimage in the clear), but the property costs nothing to keep.

## Extending the Identity Service

The Identity Service is designed to be extensible through the driver interfaces
defined in Panurus. Custom identity implementations can be provided by
implementing the required identity and wallet interfaces.

Typical extension scenarios include:
- Supporting a new identity type by implementing a custom `KeyManager`
- Customizing signature generation or verification logic within a `KeyManager`
- Providing a custom `KeyManagerProvider` to plug new identity mechanisms into `LocalMembership`

### Step-by-Step Guide: Introducing a New Identity Type

The steps below describe how to add a new composite identity type end-to-end, based on the pattern used for **PolicyIdentity** (`token/services/identity/boolpolicy`).

#### Step 1 — Reserve a type tag

Add a new constant to `token/driver/wallet.go` alongside the existing tags:

```go
const (
    // ...existing tags...
    MyNewIdentityType       IdentityType = 7
    MyNewIdentityTypeString              = "mynew"
)
```

The integer must be unique across all registered identity types.

#### Step 2 — Define the wire format

Create a package (e.g. `token/services/identity/mynew/`) and define the identity struct. Use ASN.1 DER for structured binary data (as PolicyIdentity does) or JSON for human-readable payloads (as HTLC does):

```go
type MyNewIdentity struct {
    SomeField string `asn1:"utf8"`
    Parts     [][]byte
}

func (m *MyNewIdentity) Serialize() ([]byte, error) { return asn1.Marshal(*m) }
func (m *MyNewIdentity) Deserialize(raw []byte) error {
    // Never `_, err := asn1.Unmarshal(raw, m)`: discarding the "rest" return
    // accepts trailing garbage, which breaks the canonical encoding
    // requirement described under TypedIdentity above.
    return marshal.UnmarshalCanonicalDER(raw, m)
}
```

`UnmarshalCanonicalDER` separates the two ways a decode can fail. `ErrNonCanonical`, `ErrTrailingBytes`, `ErrNonMinimalLen` and `ErrNonMinimalInt` all mean *the bytes are wrong* and are the ones worth surfacing or counting as a rejected identity. `ErrInvalidDestination` means the destination pointer was nil — a caller bug, checked before the input is looked at, and never something a peer can provoke. Branch on the first group; treat the second as a programming error.

The destination is typed `*T`, not `any`, so passing a non-pointer or an untyped `nil` does not compile at all. Note also what `ErrNonCanonical` does and does not claim: the check is that the input is what `asn1.Marshal` emits for the destination type, which coincides with "canonical DER" only because the envelope types carry no `optional`, `omitempty` or `time.Time` fields. Do not point the helper at a type that does — the constraint is spelled out on the function and pinned by a test.

Expose `Wrap` / `Unwrap` helpers (see `boolpolicy.WrapPolicyIdentity` / `boolpolicy.Unwrap`) that embed the serialized struct inside a `TypedIdentity` envelope with the new type tag.

#### Step 3 — Implement signature verification

Add a `Verifier` that accepts the new signature format and a `Deserializer` that reconstructs a `Verifier` from raw identity bytes.  Register the deserializer via `des.AddTypedVerifierDeserializer(mynew.MyNewIdentityType, ...)` in each driver's `NewTokenService` (see `token/core/fabtoken/v1/driver/driver.go` and the zkatdlog equivalent).

#### Step 4 — Define the signature format

Define a struct for the signature produced over the token request (analogous to `PolicySignature` in `boolpolicy/sig.go`). Include ASN.1 or JSON encoding helpers and a `JoinSignatures` function if multiple parties contribute partial signatures.

#### Step 5 — Implement the `Authorization` checker

Create an `EscrowAuth` struct (see `token/services/ttx/boolpolicy/auth.go`) that implements the `Authorization` interface:

```go
type EscrowAuth struct{ WalletService driver.WalletService }
func (a *EscrowAuth) AmIAnAuditor() bool                                  { return false }
func (a *EscrowAuth) IsMine(ctx context.Context, tok *token.Token) (string, []string, bool) { ... }
func (a *EscrowAuth) Issued(_ context.Context, _ driver.Identity, _ *token.Token) bool { return false }
func (a *EscrowAuth) OwnerType(raw []byte) (driver.IdentityType, []byte, error)        { ... }
```

Register it in `common.NewStandardAuthorization` (`token/core/common/authorization.go`), the chain both drivers use. Order matters: the multiplexer is first-match-wins and `NewTMSAuthorization` resolves *any* identity bound to a wallet — including composite identities — so it would claim the token under the wrong wallet id and drop its ownership entries. Every type-gated authorization must therefore be registered **before** the trailing `NewTMSAuthorization` catch-all (regression: `TestAuthorizationOrder_BoundPolicyIdentity` in `token/services/ttx/boolpolicy/auth_test.go`).

```go
// token/core/common/authorization.go
func NewStandardAuthorization(logger logging.Logger, publicParameters driver.PublicParameters, walletService driver.WalletService) *AuthorizationMultiplexer {
	return NewAuthorizationMultiplexer(
		htlc.NewScriptAuth(walletService),
		multisig.NewEscrowAuth(walletService),
		boolpolicy.NewEscrowAuth(walletService),
		mynew.NewEscrowAuth(walletService), // ← add here, before the wallet-based catch-all
		NewTMSAuthorization(logger, publicParameters, walletService),
	)
}
```

#### Step 6 — Add a wallet wrapper

Create an `OwnerWallet` wrapper (see `token/services/ttx/boolpolicy/wallet.go`) that filters the unspent token list to tokens whose owner is the new identity type, and exposes domain-specific helpers (e.g. `VerifyApprover`).

#### Step 7 — Wire the recipient-negotiation protocol

If the new identity requires interactive negotiation between parties to assemble the composite identity before a transfer, add a `RequestMyNewIdentity` function following the pattern of `ttx.RequestPolicyIdentity` (`token/services/ttx/recipients.go`).  The function sends a typed request, each counterparty responds with its component data, and the initiator assembles the final composite identity.

#### Step 8 — Add integration views

Create initiator and responder views in the integration layer (e.g. `integration/token/fungible/views/mynew.go`) following the pattern in `boolpolicy.go`:

- **Lock view** — transfers tokens to a recipient with the new composite identity.
- **Spend view** — spends those tokens, optionally with restricted signer sets.
- **Balance view** — queries the policy-owned token balance (modelled on `PolicyOwnedBalanceView`).
- **Responder views** — ACK and endorse spend requests for AND-style policies.

Register all view factories and responders in the integration SDK (`integration/token/fungible/sdk/party/sdk.go`).

#### Step 9 — Add tests

- **Unit tests** for the verifier (`sig_test.go` pattern) and for `EscrowAuth.IsMine` (`auth_test.go` pattern).
- **Integration tests** in `integration/token/fungible/tests.go` + the relevant `dlog_test.go` `Describe` block, following `TestPolicyOR` / `TestPolicyAND`.

#### Summary checklist

| # | What | Where |
|:--|:-----|:------|
| 1 | Reserve type tag | `token/driver/wallet.go` |
| 2 | Wire format + Wrap/Unwrap | `token/services/identity/mynew/` |
| 3 | Verifier + Deserializer | same package; register in both drivers |
| 4 | Signature format + JoinSignatures | same package |
| 5 | EscrowAuth + register in drivers | `token/services/ttx/mynew/auth.go` |
| 6 | OwnerWallet wrapper | `token/services/ttx/mynew/wallet.go` |
| 7 | Recipient-negotiation protocol | `token/services/ttx/recipients.go` |
| 8 | Integration views + SDK registration | `integration/token/fungible/views/mynew.go` |
| 9 | Unit + integration tests | alongside each new file |
