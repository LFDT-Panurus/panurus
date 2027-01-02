# Auditor Service

The **Auditor Service** (`token/services/auditor`) provides specialized tools and interfaces for nodes acting in an oversight or compliance role. 
It allows authorized auditors to inspect token transactions.

## Core Responsibilities

The Auditor Service is responsible for:
*   **Transaction Inspection**: De-obfuscating and verifying the contents of token requests (Issue and Transfer actions) using the auditor's cryptographic material.
*   **Compliance Verification**: Checking that transactions adhere to system-wide rules (e.g., maximum token values, authorized issuers).
*   **Audit Approval**: Providing the necessary signatures and proofs to authorize a transaction, which are often required by the ledger's validation logic for certain drivers (e.g., `zkatdlog`).
*   **Audit Storage**: Maintaining a separate **AuditDB** to store historical records of audited transactions for reporting and regulatory purposes.

## Interaction with TTX Service

The Auditor Service is typically invoked during the `CollectEndorsements` phase of a token transaction.

```mermaid
sequenceDiagram
    autonumber
    participant Initiator
    participant TTX as TTX Service
    participant Auditor as Auditor Service
    participant Network as Network Service

    box darkgreen Panurus Stack
        participant TTX
        participant Auditor
        participant Network
    end

    Note over Initiator: Transaction Assembly
    Initiator->>+TTX: CollectEndorsements
    TTX->>+Auditor: AuditApproveView

    Note over Auditor: 1. De-obfuscate Request
    Auditor->>+Auditor: Verify Validity
    Auditor->>+Auditor: Inspect Actions & Metadata

    Note over Auditor: 2. Sign & Store
    Auditor->>+Auditor: Generate Auditor Signature
    Auditor->>+Auditor: Update AuditDB

    Auditor-->>-TTX: Auditor Signature
    TTX->>+Network: Request Approval
    Network-->>-TTX: Request Approved
```

## Multiple TMSs on One Node

FSC keeps one responder per initiator view type, so a later registration replaces an earlier one.
`ttx.RegisterAuditorView` therefore adds the auditor view to one dispatcher that is registered once per node.
A local audit picks the view by the TMS ID of the transaction.
A remote audit reads the TMS ID from the first message, then runs the view of that TMS.
An exact TMS ID wins. An unset field of a registered ID is a wildcard, so a view registered without a TMS ID receives the request of any TMS.
The dispatcher does not check the node configuration: the view rejects a TMS that is not configured (`ReceiveTransaction` fails to get its management service).
A request that matches no auditor, or several, fails.

## Audit Management

Auditors use specialized wallets (Auditor Wallets) managed by the **Identity Service**. These wallets contain the cryptographic keys necessary to "open" the commitments and proofs found in privacy-preserving token transactions.

The service provides the `AuditApproveView`, which auditors use to respond to incoming audit requests. This view automates the verification and signing process, ensuring that the auditor only approves transactions that are fully compliant with the system's public parameters.

## Input Attribution

An audit record pairs every input and output with an enrollment ID. Inputs do not always carry one, so those left empty are resolved before the record is stored; the rest are untouched.

Each such input is resolved from its own spent token:

1. The spent token is read from the vault, yielding its owner, type, and quantity.
2. The owner is resolved to an enrollment ID and revocation handle through `WalletManager.GetEIDAndRH`, using the audit info attached to the input: the one the request metadata carries where present, the locally stored audit info of the spent token's owner otherwise. An owner the identity layer cannot decode counts as resolving to nothing; any other resolution failure — a storage error, a canceled context — fails the audit.

**Why the request wins.** `Request.extractTransferInputs` reads the input's enrollment ID, revocation handle and owner off the request's blob, so taking the audit info from elsewhere would leave them paired with a blob they were not read from. The local store serves the inputs carrying none, which are exactly an issue action's: `extractIssueInputs` records the token id alone, while a transfer input whose sender carries no audit info fails `GetEIDAndRH` before the record is assembled.

**Why a disagreement warns instead of failing.** Three reasons, none of which a failure would address:

- The two blobs can differ without either being wrong: a stale local registration, a re-registration under a different encoding, or a sender distributing audit info this node never registered. The comparison is on raw bytes, which nothing canonicalises — for a composite owner the sender's node *derives* the blob from its members (`multisig.TypedIdentityDeserializer.GetAuditInfo`) while the local one is whatever was stored, so two openings of the same identity need not be byte-equal.
- Failing would reject on the strength of the weaker side. The zkatdlog driver's `AuditorCheck` already matches the **carried** blob against the spent token's owner (`validateTransferInputs` → `InspectIdentity` → `MatchIdentity`); nothing in the request binds the local copy to it.
- The comparison cannot be a security boundary anyway: it is silent whenever the auditor holds no local audit info for the owner, the normal case for a counterparty and precisely the case a lying sender would be in.

For the same reason, a failed local lookup only warns when the input carries audit info: the local copy feeds nothing but this comparison. It fails the audit only for an input carrying none, where the local copy is the one the record uses.

Binding a sender's claimed identity and audit info to the spent token therefore belongs in the driver's audit check, where zkatdlog does it today and the fabtoken driver does not (its `TransferAuditValidate` compares counts, types and amounts only).

Across the built-in drivers, a **token upgrade** is the action whose metadata describes no sender for its inputs, and whose pre-upgrade owner often resolves to nothing: that identity predates the current driver and the request carries no audit info for it. Since an upgrade re-issues the spent tokens to the same party under a fresh identity, such an input takes the enrollment ID of the outputs issued by **its own action**, when every one of them resolves to the same party. The revocation handle comes from the same output, and is dropped when the outputs carry more than one. Without this the upgraded amount would be credited to the owner without ever being debited, doubling the holding. A composite owner issues one output row per member, all under one output index: members resolving to one enrollment ID attribute the input to it, while members spanning enrollment IDs fail the audit — a record keeps a single sender per action, and an unattributed input would credit the members without debiting anyone. Issued outputs that only partly resolve fail the audit for the same reason. When none resolve, or they resolve to more than one plain owner, the input falls back to the stored receive record described below.

Both halves of that rule read the **kind** of action an input or output belongs to, not just its index. Every input and output carries an `ActionType` (`ACTION_TYPE_ISSUE` or `ACTION_TYPE_TRANSFER`) alongside its `ActionIndex`, because a request numbers its issue actions `0..n-1` and its transfer actions `0..m-1` independently: an issue action and a transfer action of the same request routinely share an index, so only the pair names one action. An input is an upgrade input because it belongs to an issue action, and the outputs it falls back on are those of that same issue action — a transfer action sitting at the same index contributes none, whatever its outputs happen to carry. A redeem output is still dropped on its empty owner: nothing is issued to it to attribute an input from. An input that names no action kind at all fails the audit: every input the request produces names one, and attributing an input whose kind is unknown would mean guessing whether the upgrade fallback applies to it.

The enrollment ID of a transfer input comes from the sender in the request metadata, which the spender supplies. `AuditorCheck` (driver audit validation, run by `Validate`) binds it to the spent token in both drivers. The input metadata must name exactly one sender, equal to the spent token's owner (and to the owner of the auditor's stored copy of the token), with audit info that matches that owner. `AuditRecord` then resolves the enrollment ID and revocation handle again from the stored owner and the audit info it keeps. `Audit` and `AuditApproveView` do not run this check. The auditor view must call `Validate` before `Audit`, as the sample auditor views do.

### Spend-Time AuditInfo and `SpendAuditMatcher`

For anonymous credential schemes (such as `pqidemix`) that bind a revocation handle pseudonym into the spend signature (`sig.NymRH`):

- **`driver.SpendAuditMatcher`**: Deserializers may implement `MatchSpendIdentity(ctx, id, auditInfo, signature)` to bind an input's spend-time audit info to its spend signature. During `AuditorCheck`, both the `fabtoken` and `zkatdlog` drivers extract the action's spend signatures from `TokenRequest.Signatures`, cryptographically verify each signature over `TokenRequest.MarshalToMessageToSign(anchor)` (including combined verifiers for `SameOwnerSignature` transfers), and invoke `MatchSpendIdentity`. Implementations that bind revocation handles into signatures fail closed when no signature is attached, while identity types without `SpendAuditMatcher` fall back to `MatchIdentity`.
- **Per-input `SpendAuditInfo`**: `TransferInputMetadata` carries an optional `SpendAuditInfo` (`spend_audit_info` in protobuf) for recovered UTXOs spent under a new credential/revocation handle. Signers implementing the optional `driver.SpendSigner` interface return `(signature, spendAuditInfo, err)` during signing (`CollectEndorsementsView` and `EndorseView`), which is attached via `Request.AppendSpendAuditInfo`. When `SpendAuditInfo` is present, both `Senders[0].AuditInfo` and `SpendAuditInfo` must match the owner and resolve to the same enrollment ID, and `AuditRecord` uses `SpendAuditInfo` (`EffectiveAuditInfo`) for enrollment ID and revocation handle attribution.

`AuditorCheck` first matches each action against its metadata (`Auditor.MatchActions`). The token IDs in the metadata are unsigned, so a metadata ID that differs from the action input is rejected before the auditor reads the vault with it.

A composite owner (multisig or boolpolicy) resolves to the enrollment ID **all its members share**, and to none when they span enrollment IDs, when a member has none, or when a member's audit info is missing. Multisig and boolpolicy follow the same rule, applied by their `AuditInfoDeserializer` through the parent enrollment-ID deserializer.

An input still without an enrollment ID — a transfer input whose owner resolves to none from the audit info at hand, or an upgrade input the issued outputs leave unattributed — is attributed from the **receive record** this auditor stored for the transaction that created the spent token, never from the audit info the spender supplied. The auditor rebuilds that request's outputs, takes the rows at the spent token's output index, and applies the rule the receive credited by: every row must carry the same non-empty enrollment ID. A plain owner also takes the row's revocation handle; a composite owner gets none. A stored record that fails to load, fails the store's integrity check, does not unmarshal, has outputs the current TMS cannot read, has no output at that index, or names an owner other than the vault's fails the audit. With no stored record, this auditor credited nothing for the token: the input stays unattributed and a warning is logged.

After a public-parameter rotation (for example new zkatdlog Pedersen generators), stored records written under the old parameters may no longer be readable. A spend that reaches such a record fails the audit, even when the receive credited nobody or only another output of the creating transaction is unreadable: the auditor cannot tell what was credited, and passing would leave it undebited. The spender avoids this by supplying complete audit info for the spent owner, so the stored record is never read.

An input the receive credited to no single enrollment ID — a composite owner whose members span enrollment IDs, or an owner this auditor never saw received and cannot resolve — stays **unattributed**, with an empty enrollment ID. Amount aggregations skip empty enrollment IDs, so an unattributed input is counted for nobody. Guessing instead, for instance from the first output, would in a payment attribute the payer's spending to the recipient and silently corrupt both balances.

Holdings stay consistent across the receive and the spend of a composite-owned token because the receive credits by the same rule (see [Composite Owners](storage/ttxdb.md#composite-owners)): a composite whose members share an enrollment ID is credited to it on receive and debited from it on spend, and a composite whose members span enrollment IDs is credited to and debited from nobody. A member's audit info missing at spend time does not break this: the spend falls back to the stored receive record, so it debits the enrollment ID the receive credited. AuditDB rows stored before this rule are not rewritten.

An action can spend tokens of **at most one** enrollment ID. A transaction record keeps a single sender per action, so a multi-sender transaction must use separate actions in the same request. Each check below fails with `token.ErrMultipleSenderEIDs`, and skips inputs whose enrollment ID does not resolve.

- `Request.Transfer` and `Request.Redeem` check the sender metadata the transfer service generates, before they append the action. This covers explicit `WithTokenIDs` inputs, selected inputs, and composite owners with synthesized audit info.
- `Request.Upgrade` (zkatdlog) checks the tokens to upgrade. It uses the local audit info of each owner. When the audit info is missing, or the owner fails the trust check, it reads the enrollment ID from the X.509 owner certificate. Other owners without local audit info are skipped.
- `Audit` checks the attributed record again. This catches hand-crafted actions and inputs whose enrollment IDs resolve only at audit time.

Attribution runs in `Audit`, before the enrollment IDs are collected, so the EID locking described below covers the enrollment ID each input is finally booked under. `Append` reuses the record `Audit` attributed and stores it as it stands, so an input `Audit` left unattributed stays unattributed.

**Whatever attributes a record locks it.** `Append` attributes the record itself whenever it has none to reuse — called on its own after `Validate`, retried after a failed `Append`, or called after an explicit `Release`, both of which drop the record `Audit` cached along with its locks — and in that case it acquires the locks covering the enrollment IDs its own attribution books the record under, before the write, and releases them with the deferred `Release`. Without that, a re-attribution would run with the locks of the audit already gone and could store an enrollment ID that was never locked, against holdings that may have moved since they were checked. The rule holds on every path: no enrollment ID outside the locked set can reach the store.

## Distributed EID Locking

When multiple auditor replicas share the same AuditDB (PostgreSQL), concurrent processing of the same enrollment IDs (EIDs) must be serialized. The **auditor locker** (`token/services/storage/auditdb/locker`) coordinates exclusive access to EIDs during audit record writes.

### Architecture

| Package | Role |
|---------|------|
| `auditdb/locker/memory` | In-process semaphores for single-replica deployments |
| `auditdb/locker/postgres` | Lease-table locking backed by PostgreSQL |
| `auditdb/locker` | Factory, configuration, and DI wiring |

The locker is injected into `auditdb.StoreService` at startup. Before appending audit records, the store calls `AssertLocksHeld` to verify leases are still valid.

Both backends implement the same contract, defined on the `Locker` interface, because the backend is chosen from configuration — a behavioural difference between them would be a correctness difference between two deployments running the same code. The shared expectations are exercised against every backend by `locker/conformance_test.go`.

**`AssertLocksHeld` detects lost locks, not absent ones.** It fails only when a lease this replica held has since expired or been taken over. An anchor that holds nothing succeeds — a request that yields no enrollment IDs locks nothing, and acquiring an empty set is a successful acquisition of nothing. An auditor may also call `Validate` (which takes no locks) and then `Append`, as the dvp and nft sample views do; that `Append` takes the locks for the record it attributes itself, so the write is not an unlocked one.

**`AcquireLocks` is all-or-nothing, and never gives up ground.** A failed call holds none of the EIDs it had reached for, and leaves untouched whatever the anchor already held from an earlier successful call. Acquiring an *empty* set is a successful acquisition of nothing — it must not, and does not, release what the anchor is already holding.

**Re-acquiring a live anchor may shrink its EID set, never grow it.** A refresh keeps the EIDs still named and releases the ones dropped from the set; naming an EID the anchor does not already hold fails with `ErrLockSetWidened`. That restriction is what keeps the lockers deadlock-free. Deadlock freedom rests on every caller taking shared EIDs in one canonical order, and that order can only be imposed over the EIDs of a single call — an anchor that keeps earlier locks while waiting for new ones is holding locks outside it, so two anchors widening into each other's EIDs wait on each other indefinitely. `Audit` acquires once per anchor and releases when done, and the `Append` that attributes its own record acquires once and releases through the same deferred `Release`, so no caller needs to widen. A second request object sharing an anchor with a live audit is the one caller that can reach for a different set: its `Append` cannot reuse the cached record, so it re-attributes. Naming the same EIDs, or a subset of them, is a refresh and the write proceeds under the locks the anchor already holds; a subset also releases the EIDs dropped from the set, while the audit that took them is still running. Either way the deferred `Release` then drops that audit's locks and its cached record — as it did before `Append` locked anything. Only an EID the anchor does not already hold is refused, with `ErrLockSetWidened`.

**Each backend bounds its own waiting.** A caller that passes no deadline still gets an answer: the Postgres backend stops after `acquireDeadline`, and the in-memory backend after its own `acquireDeadline`. Without a budget of its own a backend could only ever stop when the caller's context did, and could never report `ErrLockAcquireTimeout` — the signal `auditor.Service` reads to tell "already waited in full" from "worth another attempt".

**Release always runs.** `ReleaseLocks` is idempotent, safe on an anchor that never acquired anything, and safe to `defer`. Its statement is deliberately detached from the caller's context, since the usual case is a deferred release on a context that is already cancelled and a skipped release would leave the EIDs locked against every replica until the lease TTL expired. It carries its own short internal deadline so a stuck release cannot outlive the call that issued it.

### Error classification

Callers act on the outcome of a failed acquisition, so both backends classify it the same way:

| Outcome | Sentinels | Meaning |
|---------|-----------|---------|
| Another anchor holds an EID and the waiting budget ran out | `ErrLockContention` + `ErrLockAcquireTimeout` | A real conflict, already waited out in full; retrying only adds delay |
| Another anchor holds an EID, but a transient failure or a cancelled caller ended the wait | `ErrLockContention` | A real conflict, not yet waited out; a later attempt may succeed |
| The caller cancelled or ran out of time while nothing held the EIDs | neither (plain context error) | Not a conflict, and not counted as one |
| The backend's own waiting budget elapsed while nothing held the EIDs | neither (plain context error) | Not a conflict; worth retrying while the caller's context is still live |
| The anchor asked for an EID it does not already hold | `ErrLockSetWidened` | A caller error, not a conflict: every attempt reproduces it |
| The database failed | neither; the underlying error is preserved | An infrastructure fault, reported as itself rather than as contention |

The distinction is drawn from whether an attempt actually lost a race for an EID — not from which context expired first. `acquireDeadline` defaults to a minute, so a request-scoped caller context is almost always the shorter of the two, and keying off it would mean the Postgres backend hardly ever reported contention in production.

Only the two `ErrLockContention` rows count towards `auditor_audit_lock_conflicts_total`. The rows that are not conflicts are not counted as ones, so a graceful-shutdown cancellation or a database outage does not inflate the metric operators alert on for contention.

Whether another attempt is worth making is read from the caller's context rather than from the error, because the two rows carrying a plain context error are indistinguishable by the error alone: the caller having given up is final, whereas the backend's own budget elapsing is exactly the transient case `auditor.lock` exists to retry. See `isRetriableLockError`.

### Configuration

Configure under `token.tms.<name>.auditor.locker` (see [Configuration](../configuration.md#optional-tokentmsauditorlocker)):

```yaml
token:
  tms:
    mytms:
      auditor:
        locker:
          backend: postgres   # use "memory" (default) for single replica
          postgres:
            ttl: 30s
            acquireBackoff: 100ms     # initial wait; grows exponentially, jittered
            acquireMaxBackoff: 2s     # cap on that growth
            acquireDeadline: 1m       # whole budget for waiting out contention
            heartbeat: 10s
            owner:            # required; defaults to the FSC node ID
```

**Backend selection:**

| Backend | Use case | Database |
|---------|----------|----------|
| `memory` | Single replica | Any |
| `postgres` | Multi-replica | PostgreSQL only |

The Postgres backend creates an `eid_leases` table (prefixed per TMS persistence settings) and uses lease rows with heartbeat renewal.

**Schema migration (`skipCreateTable`):** the lease table is versioned like the tables of the stores, and the locker follows the persistence config of the audit store: its `skipCreateTable`, its `tablePrefix` and its `queryTimeout`. The table has two steps, create the table and create its indexes, recorded in the `<prefix>_schema_versions` table of the persistence under the name of the lease table. `node migrate` creates it when it opens the audit store of a TMS whose `auditor.locker.backend` is `postgres`. When `skipCreateTable` is set, the locker runs no DDL and fails to start if the table has pending steps, which includes a table that was created by hand and has no version row. With `token.storage.schemaManagement: external` the locker runs no DDL, reads no version row and does not check the table: the DBA creates it. See [Storage DB Schema Upgradability](../upgradability.md#storage-db-schema-upgradability). `<table>` is the `eid_leases` short code formatted with the audit store's prefix and params: `fsc_eid_leases_<prefix>_<params>` by default (see [Short Code Reference](storage.md#short-code-reference)). A `tableNames.eid_leases` override has no effect on this name. The two steps run:

```sql
CREATE TABLE IF NOT EXISTS <table> (
    eid         TEXT        PRIMARY KEY,
    anchor      TEXT        NOT NULL,
    owner       TEXT        NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS <table>_anchor_idx     ON <table> (anchor);
CREATE INDEX IF NOT EXISTS <table>_expires_at_idx ON <table> (expires_at);
```

The `queryTimeout` bounds each statement of the locker, so a database that stops answering fails an acquisition at the `queryTimeout` and not at `acquireDeadline`.

**Lease ownership:** each row is keyed by EID and carries the holding replica (`owner`) plus the request it was taken for (`anchor`). An acquisition may only take over an existing row when the lease has expired, or when the row is the same replica's lease for the *same* anchor — a re-acquisition, which just refreshes the deadline. Two different anchors therefore never hold the same EID at once, including two concurrent audits on a single replica; the second one is contended and retried until `acquireDeadline`.

### Waiting under contention

`acquireDeadline` is the **entire** budget for waiting out a contended EID, and one layer does the waiting. Within it, the locker retries the atomic acquisition starting at `acquireBackoff`, doubling up to `acquireMaxBackoff`, with jitter on every sleep. The jitter matters as much as the growth: a fixed interval is identical on every replica, so contenders retry in lockstep and keep colliding, and at the defaults it also costs one round trip per interval for the whole deadline — hundreds per acquisition.

`auditor.Service` wraps `AcquireLocks` in its own retry (`token.tms.<name>.auditor.lock`) for transient failures, but it does **not** retry an error carrying `ErrLockAcquireTimeout`: the locker reporting one means it already spent `acquireDeadline`, so calling it again would spend that deadline afresh rather than improve the odds. Worst-case blocking for one audit is therefore about `acquireDeadline`, not `maxRetries × acquireDeadline`.

### Replica owner identity

Every lease row carries an `owner` column, and each replica scopes all of its lease
queries by it — the acquire upsert, the release, the heartbeat renewal, and
`AssertLocksHeld`. The owner must therefore be **non-empty and unique per replica**.

Resolution order:

1. `token.tms.<name>.auditor.locker.postgres.owner`, when set.
2. Otherwise the FSC node ID (`fsc.id`, via the config provider's `ID()`).

If both are empty or blank, the locker **fails to start** with
`auditor locker owner is required`, and the audit store for that TMS is never
created. This is deliberate: a shared empty owner would make every owner-scoped
lease predicate match on rows belonging to *other* replicas, so a replica could
release or renew leases it does not hold and `AssertLocksHeld` could be satisfied
by another replica's row — silently removing mutual exclusion across the whole
cluster. Failing at startup surfaces the misconfiguration instead.

A common way to hit this is a templated or cloned node configuration where `fsc.id`
was left unset. Note that no owner is synthesized as a fallback: an owner that
changed on every restart would leave a restarted replica unable to renew or release
the leases it still holds in the table.

The `memory` backend has no owner concept and is unaffected.
