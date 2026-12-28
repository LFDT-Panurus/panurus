# Upgradability in Panurus

This document provides a comprehensive guide to upgrading components within a Panurus application. Upgradability is essential for long-term maintenance, allowing for security patches, feature additions, and protocol migrations.

Panurus manages upgradability at three distinct layers:
1.  **Ledger Layer**: Upgrading existing tokens to new formats.
2.  **Driver Layer**: Managing compatibility between Panurus and underlying token implementations.
3.  **Storage Layer**: Handling local database schema evolutions.

---

## Token Upgradability (Ledger)

Panurus manages token upgrades using two distinct mechanisms: the **Atomic "Burn and Re-issue" protocol** for across-format migrations and **In-place Upgrades** for backward-compatible transitions.

### In-Place Upgrades

In-place upgrades allow Panurus to spend tokens from a previous driver version or format (e.g., Fabtoken) directly as if they were native to the current driver (e.g., ZKAT-DLOG), without requiring an explicit ledger transaction first.

#### Criteria for In-Place Upgrades:
The current driver determines compatibility based on several criteria:
1.  **Format Support**: The token's format must be included in the driver's `SupportedTokenFormats()`.
2.  **Precision Compatibility**: For Fabtoken to DLog upgrades, the original token's precision must be less than or equal to the current driver's maximum supported precision (e.g., 64-bit).
3.  **Automatic Commitment**: When the driver encounters a compatible legacy token (like Fabtoken), it automatically generates a Pedersen commitment and an **Upgrade Witness**. This witness allows the new driver to prove the validity of the original token while treating it as a zero-knowledge commitment in the new transaction.

#### Upgrading `DIRECT` tokens to `HASHED`

ZKAT-DLOG opens new commitments in `HASHED` mode by default: the blinding factor is `y = H(type, value, r)`, so it is bound to the type and value of the token.
Tokens created before have metadata in `DIRECT` mode, where `y` is free. See [Blinding Factor Modes](services/tokens.md#blinding-factor-modes-of-commitment-tokens).
The mode is a property of the metadata, so only the openers of a commitment care about it: the owner, the auditor, and the issuer when redeeming.
The ledger does not know it.

**Upgrade flow**
1. Alice owns a token whose metadata is in `DIRECT` mode. Nothing changes on the ledger.
2. Alice spends it in a normal transfer. The input is opened with `y` from the metadata, as before.
3. The transfer creates its outputs with fresh randomness `r` and `y = H(type, value, r)`. The output metadata is in `HASHED` mode.
4. The recipient and the auditor read the mode and derive `y` from `r`. The value is now bound to the commitment.

There is no upgrade transaction, no issuer involvement, and no new token format. A token is upgraded when it is spent, and not before.
The old token in `DIRECT` mode stays as binding as it was: an adversary that breaks the discrete logarithm can still open it to other values until it is spent.
To shorten that window, owners can spend their tokens to themselves.

**Compatibility**
*   **Ledger**: token bytes, token formats, and action wire format are unchanged. `DIRECT` and `HASHED` tokens are indistinguishable on the ledger.
*   **Existing metadata**: it has no mode field, so it reads as `DIRECT`. Stored data and test vectors stay valid.
*   **Unknown modes**: a reader rejects a mode it does not know. It never falls back to `DIRECT`.
*   **Hash ID**: `TokenMetadata.hash_id` names the hash that derives `y` in `HASHED` mode. Absent means SHA2-256, so existing metadata stay valid. A reader rejects an unknown `hash_id`, and any `hash_id` in `DIRECT` mode. See [Hash Agility](drivers/dlogwogh-hash-agility.md#blinding-factor-hash).
*   **Mixed versions**: a node without this change ignores the mode and reads `r` as `y`. The opening check then fails. It fails safe, but the error is not specific: `output does not match provided opening` (`ErrTokenMismatch`).
    An upgraded node always writes `HASHED` metadata when it issues or transfers, and no setting turns this off.

    **Rollout order**:
    1. Upgrade every node that opens commitments: owners (recipients) and auditors.
    2. Then upgrade the nodes that issue or transfer.

    If you upgrade an issuer or sender first, the recipients and auditors without this change reject its issues, transfers and audits.
    An owner node usually also sends. So in practice, upgrade all owner and auditor nodes before any upgraded node issues or transfers.
*   **Fabtoken upgrade**: the commitment made when a fabtoken input is upgraded is transient and is not stored. The upgrade witness carries its blinding factor `y` directly, and the validator recomputes the commitment from it.

**Enforcement**
Only openers can enforce the binding, by checking the mode of the metadata they receive. The validator cannot, because the mode is not on the ledger.
The current code does not reject `DIRECT` metadata. A policy that does so is future work.
The zero-knowledge proofs are unchanged: they do not prove `y = H(type, value, r)`.

### The "Burn and Re-issue" Mechanism

When in-place upgrade is not possible (e.g., moving to a completely incompatible cryptographic curve or increasing precision beyond limits), Panurus implements an atomic "Burn and Re-issue" protocol.

Two disjoint families of formats reach this path:

*   **Fabtoken outputs above `maxPrecision`** — cleartext outputs whose value range the current driver cannot represent.
*   **ZKAT-DLOG outputs created under earlier public parameters** — see [Upgrading DLog tokens whose format changed](#upgrading-dlog-tokens-whose-format-changed) below.

> [!NOTE]
> **Eligibility is the complement of in-place support, by design.** For Fabtoken-to-DLog upgrades, a token's precision is either `<= maxPrecision` (in-place support, criterion 2 above — no issuer needed) or `> maxPrecision` (this path — issuer sign-off required because the value cannot be safely reinterpreted in a lower-precision format). These two ranges must never overlap: a driver that also accepted `<= maxPrecision` tokens into the Burn-and-Re-issue eligibility list would leave no token that ever needs this path, since every upgrade-eligible token would already be directly spendable. Whichever family a format belongs to, a format the driver already reports in `SupportedTokenFormats()` is always rejected here: burning a token that is perfectly spendable and minting a replacement would be pure loss. See the `Service` doc comment in `token/core/zkatdlog/nogh/v1/crypto/upgrade/service.go` for the implementation-level invariant.

#### Step-by-Step Flow:
1.  **Identification**: The owner identifies tokens that are no longer supported.
2.  **Challenge-Response**: The owner requests a "challenge" from an authorized issuer.
3.  **Proof Generation**: The owner generates an "upgrade proof" showing they own the old tokens and that the values match the intended new tokens.
4.  **Atomic Transaction**: The issuer verifies the proof and submits a transaction that consumes the old tokens and issues new ones.

### Upgrading DLog tokens whose format changed

A ZKAT-DLOG output is a Pedersen commitment, and its `token.Format` is a digest that covers the
Pedersen generators of the public parameters that produced it (`SupportedTokenFormat` in
`token/core/zkatdlog/nogh/v1/token/service.go`). Regenerating the public parameters with different
generators — or on a different curve — therefore **renames every token created before**: the driver
no longer lists those formats in `SupportedTokenFormats()`, transfers skip the tokens, and they show
up as unspendable even though they are perfectly safe and unspent on the ledger.

Such a token cannot be reinterpreted in place: its commitment only opens under the bases of the
generation that created it. It goes through the issuer-mediated path instead, and the issuer needs
those old bases to learn what to re-issue.

#### Protocol

1.  The owner lists its unsupported tokens (`UnsupportedTokensIteratorBy`). For a DLog token, the
    ledger entry it gets back carries both the **commitment** (`LedgerToken.Token`) and its
    **opening** — type, value, blinding factor — in `LedgerToken.TokenMetadata`.
2.  The owner resolves the **generation of public parameters** that produced the token's format by
    matching the format against the public parameters it has stored locally
    (`upgrade.PublicParamsHistory.ByFormat`), and puts that hash in the upgrade proof
    (`Proof.PublicParamsHashes`, one entry per token, empty for Fabtoken entries).
3.  The issuer looks the hash up in its own store (`PublicParamsByHash`), **re-checks that those
    public parameters actually generate the format the token was recorded with**, and only then
    opens the commitment with their Pedersen bases (`upgrade.PublicParamsHistory.ByHashAndFormat`
    followed by `Token.ToClear`). This recovers the type and the value to re-issue. If the issuer
    does not store that generation at all, it falls back to resolving the generation by format
    (`ByFormat`); a generation it *does* store but which does not generate the token's format is
    still refused. The opening is validated against the curve of the retrieved public parameters
    before any commitment arithmetic runs.
4.  The issuer assembles the usual upgrade transaction (`ttx.Transaction.Upgrade`). The ledger side
    is format-agnostic: the issue action's inputs must exist and are deleted atomically with the new
    issuance, so no old-format validation logic is needed on the ledger.

The declared hash is only a lookup hint that saves the issuer a scan — it is never trusted on its
own. Because the format digest is recomputed from the retrieved public parameters and compared with
the format recorded on the ledger, the only bases the issuer will ever use are the ones that
demonstrably produced that token; and because the opening must match the commitment, the owner
cannot inflate the type or the value it gets back.

An upgrade request is processed before its signatures are verified, so its size is bounded: at most
`upgrade.MaxUpgradeRequestTokens` (256, matching `token.DefaultResourceLimits().MaxInputs`) tokens
per request, and each distinct format is resolved once per request rather than once per token.

#### Tracing a token back to its public parameters

Panurus records the public parameters in two places, and both matter for this flow:

*   **`PublicParams` table (TokenDB)** — every generation of public parameters the node ever
    observed. `StorePublicParams` never overwrites an existing row, so the table is a history, and
    `PublicParamsByHash` / `PublicParamsHashes` expose it (surfaced to drivers through
    `driver.QueryEngine`). This is what makes the upgrade possible at all.
*   **`Requests.pp_hash` (TTXDB / AuditDB)** — the hash of the public parameters in force when each
    transaction was recorded, i.e. a per-`txID` trace of which generation created a token.

> [!IMPORTANT]
> **The issuer must retain the old public parameters.** An issuer whose `PublicParams` table no
> longer holds the generation that created a token cannot open its commitment and will refuse the
> upgrade (`failed to resolve the public parameters of token …`). Never prune that table, and when
> rebuilding an issuer's TokenDB from scratch, re-import every historical public parameters version
> before running upgrades. A node that joined the network after a regeneration only has the
> generations published since it joined.

> [!WARNING]
> **Regenerate public parameters deliberately.** The default Pedersen generators are derived
> deterministically from a fixed label and the curve (`PublicParams.GeneratePedersenParameters`).
> They do not depend on the driver name or version. For `zkatdlognogh` with the default label and an
> unchanged `GeneratorDomain`, re-running `tokengen` for the same curve reproduces the same bases and
> formats, also after a driver version bump. Public parameters generated before this change with a driver
> version other than 1 used a version-specific label: regenerating them now yields different generators
> and token formats. Formats change when the curve, the `GeneratorDomain` or the generation procedure itself
> changes. Setting `--generator-domain` on `tokengen gen zkatdlognogh.v1` rotates every generator on
> purpose. Before publishing new public parameters, compare `SupportedTokenFormats()` before and after:
> if the set changes, every existing token needs this upgrade path, and owners must be online to run it.

### Code Example: Identifying Unsupported Tokens

Developers can use the `tokens` service to find tokens that require an upgrade.

```go
// Get the tokens service for a specific TMS
tms, _ := token.GetManagementService(context, token.WithTMSID(myTMSID))
tokensService, _ := tokens.GetService(context, tms.ID())

// Iterate over tokens of type "USD" that the current driver cannot spend
it, err := tokensService.UnsupportedTokensIteratorBy(
    context.Context(), 
    myWalletID, 
    "USD",
)
if err != nil {
    return err
}
defer it.Close()

var toUpgrade []token.LedgerToken
for {
    tok, _ := it.Next()
    if tok == nil { break }
    toUpgrade = append(toUpgrade, *tok)
}
```

### Code Example: The Upgrade Transaction (Issuer Side)

The issuer uses the `ttx` package to wrap the upgrade logic.

```go
// Inside a Responder View
tx, err := ttx.NewTransaction(context, nil, ttx.WithTMSID(upgradeRequest.TMSID))

// The Upgrade call consumes old tokens and issues new ones in one atomic step
err = tx.Upgrade(
    context.Context(),
    issuerWallet,
    upgradeRequest.RecipientIdentity,
    upgradeRequest.Challenge,
    upgradeRequest.Tokens, // Old tokens from ledger
    upgradeRequest.Proof,  // ZK-Proof or Signature
)
```

### Recovery Runbook: Tokens Stranded by a Public Parameters Regeneration

Symptom: a wallet's balance still counts tokens, but transfers silently leave them behind, and they
are reported as unspendable. The tokens are safe and unspent on the ledger — the driver simply no
longer recognises their format. Recover them as follows.

**Step 1 — Confirm the diagnosis.** Compare the formats the driver supports now with the format
recorded on a stranded token. If the token's format is absent from `SupportedTokenFormats()`, and
the public parameters were regenerated (or the curve or driver version changed), this is the case
this runbook covers. `UnsupportedTokensIteratorBy` (see
[Identifying Unsupported Tokens](#code-example-identifying-unsupported-tokens)) lists exactly the
affected tokens for a wallet and token type.

**Step 2 — Pre-flight: check that both sides still hold the old generation.** The upgrade cannot
succeed if the `PublicParams` table no longer contains the generation that created the tokens, and
this applies to the owner and to the issuer, for different reasons and with different error
messages:

*   **Issuer.** It opens the commitments, so without those bases it refuses the upgrade with
    `failed to resolve the public parameters of token …`.
*   **Owner.** It has to name the generation in the proof, so it cannot even build the request:
    `GenUpgradeProof` fails with `unsupported token format …: no stored public parameters generate
    token format …`. There is no fallback — nothing resolves the generation from the ledger or from
    the counterparty on the owner's behalf.

Verify on both nodes before starting: list the stored hashes with `QueryEngine.PublicParamsHashes`
and confirm that one of them produces the stranded format. If a generation is missing, re-import it
first (Step 5). An owner's node usually has it, because it observed those public parameters while
the tokens were being created — but a rebuilt owner database, or a wallet restored onto a node that
joined after the regeneration, is in exactly the same position as a pruned issuer.

**Step 3 — Owner side: request the upgrade.** This is the step that starts the protocol. The owner
sends the stranded tokens to the issuer and then acts as the recipient of the replacement
transaction:

```go
// Inside the owner's initiator view
tms, err := token.GetManagementService(context, token.WithTMSID(myTMSID))
wallet, err := tms.WalletManager().OwnerWallet(context.Context(), myWalletID)
tokensService, err := tokens.GetService(context, tms.ID())

// the stranded tokens, from Step 1
it, err := tokensService.UnsupportedTokensIteratorBy(context.Context(), wallet.ID(), "USD")
stranded, err := collections.ReadAll(it)

// ask the issuer to burn them and re-issue the equivalent value
recipient, session, err := ttx.RequestTokensUpgrade(
    context,
    issuerIdentity,
    myWalletID,
    stranded,
    false, // notAnonymous
    token.WithTMSID(tms.ID()),
)
if err != nil {
    return nil, err
}

// the owner now becomes the responder: receive the transaction the issuer assembled,
// check that it pays the recipient identity above, accept it, and wait for finality
return context.RunView(nil, view.AsResponder(session), view.WithViewCall(
    func(context view.Context) (any, error) {
        tx, err := ttx.ReceiveTransaction(context)
        if err != nil {
            return nil, err
        }
        outputs, err := tx.Outputs(context.Context())
        if err != nil {
            return nil, err
        }
        if outputs.ByRecipient(recipient).Count() == 0 {
            return nil, errors.Errorf("no output assigned to [%s]", recipient)
        }
        if _, err := context.RunView(ttx.NewAcceptView(tx)); err != nil {
            return nil, err
        }
        _, err = context.RunView(ttx.NewFinalityView(tx, ttx.WithTimeout(1*time.Minute)))

        return tx.ID(), nil
    },
))
```

Use `ttx.RequestTokensUpgradeForRecipient` instead when the owner already holds the recipient data
and has registered it with `wallet.RegisterRecipient`.

**Step 4 — Issuer side: respond.** The issuer receives the request with
`ttx.ReceiveTokensUpgradeRequest(context)`, then assembles the atomic burn-and-re-issue transaction
as shown in
[The Upgrade Transaction (Issuer Side)](#code-example-the-upgrade-transaction-issuer-side). The
issuer verifies the proof, opens each commitment with the bases of the generation that produced it,
and re-issues the recovered type and value.

**Step 5 — If a TokenDB was rebuilt, re-import the history first.** This applies to whichever node
is missing the generation, owner or issuer; the procedure is the same on both. A node only learns
the *current* generation of public parameters from the ledger, so older generations must be restored
from an operator-held copy — the `tokengen` output, or a backup of the previous public parameters
file. Store each historical generation before running any upgrade:

```go
tokensService, err := tokens.GetService(context, tms.ID())
for _, raw := range historicalPublicParams { // oldest first
    if err := tokensService.StorePublicParams(context.Context(), raw); err != nil {
        return err
    }
}
```

`StorePublicParams` never overwrites an existing row, so re-importing a generation the node already
has is harmless and the call is safe to repeat. After re-importing, re-run the Step 2 check: the
stranded format must now be produced by one of the stored hashes.

**Step 6 — Verify.** The upgraded tokens carry a format the driver supports, so they leave
`UnsupportedTokensIteratorBy` and become transferable; the balance for the wallet is unchanged,
because the re-issued outputs carry the same type and value. Re-run Step 1 and expect an empty
iterator.

> [!NOTE]
> **After a node restart or a database rebuild, re-run the Step 2 check before anything else.** The
> whole flow depends on the `PublicParams` table still holding every generation the node observed;
> a table restored from a partial backup, or a node that joined the network after the regeneration,
> silently lacks the bases needed to open older commitments.

### Test Coverage

The commitment upgrade path is covered at two levels.

*   **Unit** — `token/core/zkatdlog/nogh/v1/crypto/upgrade/service_comm_test.go` covers the driver
    side: the round trip, an issuer that dropped the historical parameters, proof tampering (wrong
    hash, no hash, bad opening), an already-supported format, batches mixing fabtoken and dlog
    inputs, and tokens from several generations in one request. The format derivation the path
    depends on is pinned in `token/core/zkatdlog/nogh/v1/token/service_formats_test.go`.
*   **Integration** — `fungible.TestDLogTokensUpgrade`, wired as label `T4` of the `update` suite
    (`make integration-tests-update-t4`), runs the whole flow on a real Fabric network: tokens are
    issued under one generation of public parameters, the parameters are regenerated with different
    Pedersen bases, the tokens become unspendable exactly as described in Step 1 of the runbook
    above, the issuer-mediated upgrade recovers them, and they are transferred again afterwards. It
    also covers a wallet that holds a stranded token next to a current one, so only the stranded one
    is upgraded.

### Recommendations for Token Upgrades
*   **Batching**: Upgrade tokens in batches (e.g., 10-20 at a time). Large upgrades can exceed the maximum transaction or block size limits of the underlying ledger (e.g., Fabric's 10MB limit). A single request is also capped at `upgrade.MaxUpgradeRequestTokens` (256) tokens, but that ceiling is a denial-of-service bound, not a batch size to aim for: the ledger limits bite first.
*   **Offline Owners**: Owners must be online to initiate an upgrade. Consider providing a UI notification when "Unspendable" tokens are detected.
*   **Verification**: Always verify the `PublicParameters` of the new driver before initiating a mass upgrade to ensure the target format is correct.

---

## Driver Upgradability

Panurus handles driver transitions gracefully during its startup sequence.

### Automatic Spendability Management

When the `Token Management Service (TMS)` initializes, it performs a `PostInit` sequence. It compares the formats of all tokens in the local database against the `SupportedTokenFormats()` reported by the currently loaded driver.

*   **Unsupported Formats**: Tokens with formats not recognized by the driver are marked `spendable = false` in the local DB.
*   **Supported Formats**: Tokens matching the current driver are marked `spendable = true`.

### How Drivers Define Formats

Drivers like `fabtoken` or `zkatdlog` derive their format string from their `PublicParameters` (e.g., precision, identity types).

```go
// Example of how a driver might calculate its format
func SupportedTokenFormat(precision uint64) (token.Format, error) {
    hasher := sha256.New()
    hasher.Write([]byte("zkatdlog"))
    hasher.Write([]byte(fmt.Sprintf("%d", precision)))
    return token.Format(hex.EncodeToString(hasher.Sum(nil))), nil
}
```

For more information on how token formats are used in Panurus's token service, see the [Tokens Service documentation](./services/tokens.md).

### Public Parameters Upgrade Process

Panurus provides a structured approach for upgrading public parameters across the network. 
This process ensures that all participants can smoothly transition to new cryptographic parameters while maintaining compatibility.

```mermaid
sequenceDiagram
    autonumber

    actor Admin as Administrator<br/>(or Issuer)
    participant Fabric as Ledger<br/>(Fabric/Chaguar/etc)

    box darkgreen Panurus Stack
        participant Network as Network Service
        participant Provider as TMS Provider
        participant TMS as Token Management<br/>Service
        participant Driver as Driver API
    end

    Admin->>+Fabric: Generate & Publish<br/>New Public Parameters
    Fabric->>+Network: Ledger Update<br/>Notification
    deactivate Fabric

    Network->>+Provider: GetManagementServiceProvider
    Provider->>+TMS: Update/Create TMS<br/>(with new PP)
    TMS->>+Driver: Set Public Parameters

    Driver-->>-TMS: Ready for Token Operations
    TMS-->>-Provider: TMS Instance
    Provider-->>-Network: TMS Response
    Network-->>-Admin: Update Complete<br/>(Optional Notification)
```

#### Process Overview

1. **Generation**: New public parameters are created using tools like [tokengen](./development/tokengen.md) or custom processes
2. **Publishing**: Parameters are distributed to the network backend (for Fabric: via chaincode transactions or configuration updates)
3. **Detection**: The Network Service monitors the ledger for public parameter updates
4. **Fetching**: Panurus retrieves new parameters through the `PublicParamsFetcher` interface
5. **Update**: The `TokenManagerServiceProvider` compares new vs existing parameters and updates the TMS if changed
6. **Propagation**: All subsequent token operations use the upgraded public parameters

#### Verification

After the upgrade process completes, administrators can verify that all nodes are synchronized by retrieving the public parameters using the Token API's PublicParametersManager. This ensures that the new parameters have been successfully propagated throughout the network.

```go
// Get the TMS for verification
tms, err := token.GetManagementService(context, token.WithTMSID(myTMSID))
if err != nil {
    return err
}

// Get the Public Parameters Manager
ppm := tms.PublicParametersManager()

// Retrieve the current public parameters
currentPP := ppm.PublicParameters()
if currentPP == nil {
    return errors.New("public parameters not available")
}

// Verify the parameters match the expected values
// (Implementation-specific validation would go here)
```

#### Key References

- See [Public Parameters Documentation](./public_parameters.md) for PP structure details
- See [Driver API](./driverapi.md) for driver-PP interaction mechanisms
- See [Tokens Service](./services/tokens.md) for how tokens service utilizes PP

### Recommendations for Driver Upgrades
*   **Side-by-Side Migration**: If possible, deploy the new driver version on a subset of nodes first to verify transaction validation before a full network rollout.
*   **Monitor "Spendable" Balance**: Use the `Balance` API to monitor the ratio of spendable vs. unspendable tokens. A sudden drop in spendable balance indicates a driver mismatch.

---

## Storage DB Schema Upgradability

Panurus versions the schema of its SQL stores with the [Fabric Smart Client (FSC) migration framework](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/platform/view/services/schema-versioning.md).
`node migrate`, `node migrate --check` and `node version --json` cover the Panurus stores, as they cover the FSC stores.
The operator guide of FSC, [Schema migrations](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/platform/view/services/schema-migrations.md), describes the commands, the exit codes and the database roles.
This section describes what Panurus adds.

### How a store is versioned

Each store lists its schema as ordered steps (`migrate.Versioned`: `StoreName` and `Steps`).
A node that opens a store runs the steps that are pending, under a migration lock, and records the version in `<prefix>_schema_versions`.
The table is the one of the FSC stores: `<prefix>` is the `tablePrefix` of the persistence, or `fsc` when it is empty.
A row is named after the primary table of the store, so a TMS has one row per store.

| Store                   | Row (primary table)                | Steps on SQLite | Steps on Postgres |
| ----------------------- | ---------------------------------- | --------------- | ----------------- |
| Token store             | `Tokens`                           | 3               | 4                 |
| Token lock store        | `TokenLocks`                       | 3               | 3                 |
| Owner transaction store | `Transactions`                     | 3               | 4                 |
| Audit transaction store | `Transactions` of the audit tables | 3               | 3                 |
| Identity store          | `IdentityConfigurations`           | 3               | 4                 |
| Wallet store            | `Wallets`                          | 3               | 3                 |
| Key store               | `KeyStore`                         | 1               | 1                 |
| Endorser store          | `Validations`                      | 3               | 3                 |
| Auditor EID locker      | the lease table                    | -               | 2                 |

The steps of a store are, in this order:

1. **Create the tables** that do not exist, with `CREATE TABLE IF NOT EXISTS`.
   A database that an earlier release created keeps the tables it has. This step creates the tables that release lacked.
2. **Add the columns that older schemas lack.** Each column is added only if it is missing. The columns are listed below.
3. **Create the indexes** that do not exist, with `CREATE INDEX IF NOT EXISTS`. This includes the indexes that no manual migration ever listed, such as `idx_recovery_expiry_*`.
4. **Install the notification trigger** (Postgres only), for the stores with a notifier: the token, the owner transaction and the identity store.
   The function and the trigger are created with `CREATE OR REPLACE`. A node no longer installs them when something first subscribes.

The columns that step 2 adds when a table lacks them:

| Table                                                           | Column                                                   |
| --------------------------------------------------------------- | -------------------------------------------------------- |
| `Tokens`                                                        | `ledger_metadata BYTEA NOT NULL DEFAULT ''`              |
| `Tokens`                                                        | `redeemed BOOL NOT NULL DEFAULT false`                   |
| `Ownership`                                                     | `spent BOOLEAN NOT NULL DEFAULT false`                   |
| `Requests` (owner and audit)                                    | `recovery_claimed_by TEXT`, `recovery_claim_expires_at TIMESTAMP` |
| Validations (endorser)                                          | `rejected BOOL NOT NULL DEFAULT false`, `reason TEXT NOT NULL DEFAULT ''` |

Step 2 also converts `TokenLocks.created_at` from `TIMESTAMP` to `TIMESTAMPTZ` on Postgres, reading the stored values as UTC.
SQLite has nothing to convert.
The conversion rewrites the table and takes an `ACCESS EXCLUSIVE` lock on it until the step commits.
Replicas of the previous release keep working on the converted column, but their statements on `TokenLocks` wait for the lock while the step waits for the transactions that hold the table.
The step waits 5 seconds at most (`lock_timeout`). Then it fails with `lock timeout`, rolls back and leaves the column as it was, and the next open or `node migrate` retries it.
The table is normally small. Run `node migrate` when no long transaction touches it.

Two tables are created by more than one store: `Requests` by the token store and the transaction store, and `TokenLocks` by the token store and the token lock store.
Each store lists the same idempotent statements for them, so no store depends on the order in which the others open.
A change to such a table must be added to the steps of every store that creates it.

Two schemas reference the tables of another store, so the node opens the other store first: `TokenLocks` references `Tokens`, and `Wallets` references `IdentityConfigurations`.
`node migrate` opens the stores of a TMS in that order.
Opening the token lock store on an empty Postgres database before the token store fails.

### Existing databases

A database that a release without versioning created has no version rows.
The first node that opens it with the current release finds every step pending, runs them, and records the versions.
Step 1 creates the tables the database lacks, step 2 adds the columns it lacks, and step 3 creates the indexes it lacks. Each step leaves what exists unchanged.
The fixtures under `token/services/storage/db/dbtest/testdata/upgrade` are the databases of v0.21.0 and v0.29.0: schema and rows.
The tests open each with the current code, read the rows back, and write through the added columns, on SQLite and on Postgres.

A node with `skipCreateTable: true` does not adopt such a database: it fails to open the stores until `node migrate` has run the steps.
A database that a DBA keeps on purpose, outside Panurus, uses [`schemaManagement: external`](#schema-managed-outside-panurus) instead.

Two columns cannot be added by a step: `IdentityConfigurations.conf_id` and `Wallets.conf_id`.
The values of the second one are not recorded in the old schema, and SQLite cannot add the `NOT NULL`, `UNIQUE` and `FOREIGN KEY` constraints to an existing table.
If a table lacks the column, step 2 of the identity or the wallet store fails, rolls back, and names the table.
Migrate the table by hand, as below, and start the node again.
Every release from v0.21.0 on has the columns.

```sql
-- 1. Add the column to IdentityConfigurations first (FK target).
ALTER TABLE fsc_identity_configurations ADD COLUMN IF NOT EXISTS conf_id TEXT;
-- Backfill: conf_id = base64(sha256(id || '@' || type || '@' || url)), matching
-- IdentityConfiguration.UniqueID(). Run this from application code (or a one-off
-- script using the same hash function) rather than in pure SQL.
ALTER TABLE fsc_identity_configurations ALTER COLUMN conf_id SET NOT NULL;
ALTER TABLE fsc_identity_configurations ADD CONSTRAINT uq_identity_configurations_conf_id UNIQUE (conf_id);

-- 2. Add the column to Wallets and backfill it from the matching configuration
--    (join on however the wallet's owning configuration is known, e.g. wallet_id/id).
ALTER TABLE fsc_wallets ADD COLUMN IF NOT EXISTS conf_id TEXT;
-- Backfill fsc_wallets.conf_id from fsc_identity_configurations.conf_id here.
ALTER TABLE fsc_wallets ALTER COLUMN conf_id SET NOT NULL;
ALTER TABLE fsc_wallets ADD CONSTRAINT fk_wallets_conf_id
    FOREIGN KEY (conf_id) REFERENCES fsc_identity_configurations (conf_id);
```

On SQLite, add the columns nullable, backfill, then rebuild the table (`CREATE TABLE ... AS SELECT` and rename) to add the constraints.

A step adds `Ownership.spent` with the default `false`, and does not backfill it.
The old rows stay correct, because the queries also filter on `Tokens.is_deleted`, but the partial index `idx_wallet_unspent_*` does not skip them.
To let the index skip the spent rows of the history, run once:

```sql
UPDATE <ownership_table> o
SET spent = true
FROM <tokens_table> t
WHERE o.tx_id = t.tx_id
  AND o.idx = t.idx
  AND t.is_deleted = true
  AND o.spent = false;
```

The statement rewrites rows, so run it in a maintenance window on a large table.

### Running the migration apart from the node

A deployment where the node account has no DDL rights sets `skipCreateTable: true` on the persistence and runs `node migrate` from a job with the same `core.yaml` and keys.
The job opens the stores of every configured TMS: token, token lock, owner transaction, audit transaction, identity, wallet, key and endorser, and the lease table of the auditor locker when `auditor.locker.backend` is `postgres`.
It opens the endorser store also on a node that is not an endorser, so that `--check` reports a complete schema.

With `skipCreateTable: true` no Panurus component runs DDL, the auditor EID locker included.
A store whose schema is missing or stale fails to open, and the node fails to start, with the pending steps in the error:

```text
store [fsc_n__c__ns_tokens] is at version 0, binary expects 3; pending: step 1 [create tables], step 2 [add the columns that older schemas lack], step 3 [create indexes]: schema migration pending; run node migrate
```

The notification triggers on Postgres are steps too, so a node with `skipCreateTable: true` installs none and needs no DDL right to subscribe.
`node version --json` lists the steps of the Panurus stores with their hashes, without a configuration.

The roles are those of [Database roles on Postgres](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/platform/view/services/schema-migrations.md#database-roles-on-postgres).
The migration role creates the Panurus tables, indexes, functions and triggers, so it must own them.
The node role needs `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the Panurus tables, and the access to the versions and openers tables that FSC describes.

### Schema managed outside Panurus

A deployment where a DBA owns the schema sets `token.storage.schemaManagement: external` (see [token.storage.schemaManagement](configuration.md#optional-tokenstorageschemamanagement)).
Panurus then runs no DDL, writes no row in `<prefix>_schema_versions` or `<prefix>_schema_openers`, and does not check the version.
The node role needs `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the Panurus tables, and nothing else.
`node migrate` and `node migrate --check` skip the Panurus stores and log it, so both succeed for them.

This differs from `skipCreateTable: true`, which keeps the version check: a node with `skipCreateTable` fails to start while a step is pending.

The DBA must create what the steps of the release create, and keep it in step with the release:

- Take the DDL from the steps. `node version --json` lists them with their hashes, and the golden files under `token/services/storage/db/sql/{sqlite,postgres}/testdata/steps` hold their text.
- Create the notification triggers on Postgres for the token, owner transaction and identity stores. A node installs none in this mode, so without them no subscriber is notified.
- Create the lease table of the auditor locker when `auditor.locker.backend` is `postgres`.
- Apply the steps of a new release before its binaries start. A node that finds a missing table or column fails on the first statement that uses it, not at startup.

The node cannot tell a stale schema from a current one in this mode, and `node migrate --check` cannot help: a schema without version rows has every step pending.
Compare the database with the DDL of the release instead.

### Rolling upgrades

Every step creates, or adds what a replica of the previous release ignores, so replicas of the previous release keep working on a migrated database.
The one change of a type, `TokenLocks.created_at`, brings the column to what v0.21.0 to v0.29.0 declare.
The steps are expand-only: Panurus has no contract step.
The type change is the one step that rewrites data, and it takes the lock described under [Existing databases](#existing-databases).

### Changing a schema

To change the schema of a store, append a step.
Do not edit, reorder or remove a released step: a database that applied it does not run it again.
The tests keep the hash of every step in `testdata/steps/<dialect>-<store>.steps`, and fail when a recorded step changes.
Record a new step by running the test with `FSC_UPDATE_STEPS=1`.
See [Storage](development/storage.md#schema-versioning-of-the-sql-stores) for the rules.

---

## Serialization and Protocol Stability

Panurus relies heavily on **Protocol Buffers (Protobuf)** for serializing all core objects, including Public Parameters, Token Requests, and individual Actions. This choice is fundamental to Panurus's ability to evolve over time while maintaining compatibility between nodes running different software versions.

### The Role of Protobuf in Upgradability

Protobuf provides a binary serialization format that is both efficient and highly extensible. Panurus leverages several Protobuf features to ensure long-term stability:

1.  **Field Numbering and Compatibility**: 
    - **Backward Compatibility**: Newer versions of Panurus can add new fields to messages (e.g., adding an optional `Priority` field to a `TokenRequest`). Older nodes receiving these messages will simply ignore the unknown fields and continue processing the data they recognize.
    - **Forward Compatibility**: Newer nodes can receive messages from older nodes. Any missing fields in the older message are assigned their default values (e.g., `0` for integers, `""` for strings), allowing the new logic to handle them gracefully.

2.  **Opaque "Raw" Envelopes**: 
    Panurus uses a "wrapper" pattern for driver-specific data. For example, the `PublicParameters` message at the driver API level looks like this:
    ```protobuf
    message PublicParameters {
      string identifier = 1; // e.g., "zkatdlognogh/v1"
      bytes raw = 2;        // Opaque driver-specific bytes
    }
    ```
    This allows the core SDK to handle the delivery and storage of public parameters without needing to understand their internal structure. The `raw` bytes are only unmarshalled by the specific driver version identified by the `identifier`.

For more details on the specific Protobuf messages used by each driver, see:
- [**FabToken Protobuf Messages**](drivers/fabtoken.md#protobuf-messages)
- [**DLog (NOGH) Protobuf Messages**](drivers/dlogwogh.md#107-protobuf-message-definitions)

3.  **Extensible Metadata**: 
    Most core messages (like `IssueMetadata` or `PublicParameters`) include a `map<string, bytes> extra_data` or `application` field. This allows developers to attach arbitrary information to transactions or configurations without modifying the underlying `.proto` definitions, avoiding the need for a full protocol migration for application-specific changes.

### Recommendations for Protocol Changes
*   **Never Reuse Field Numbers**: Once a field number is assigned in a `.proto` file, it must never be reassigned to a different field, even if the original field is deprecated.
*   **Prefer Optional Fields**: Use `proto3` defaults or explicitly check for presence to ensure that missing fields from older clients don't cause crashes.
*   **Versioned Packages**: For major, breaking changes in a driver's internal logic, create a new protobuf package (e.g., `package panurus.token.zkatdlog.v2;`). This allows both the old and new unmarshallers to coexist in the same codebase.

### Package Names and File Paths

All Panurus protos use the `panurus.` package prefix (for example `panurus.token.driver.v1`).
`buf.yaml` declares one module at the repository root, so each file registers under its
repository-relative path (for example `token/driver/protos/v1/common.proto`). Imports use
the same paths. This keeps Panurus descriptors unique in the global protobuf registry, so a
binary can also link other modules that use bare file names such as `common.proto`.
Package names and file paths are not part of the binary wire format.
Changing them is still a `buf breaking` (`FILE`) violation, and it renames the generated
Go `File_<path>_proto` descriptor variables. Treat such a change as a one-time exception.

### Automated Enforcement (`buf breaking`)

These recommendations are enforced automatically. `buf.yaml` declares a `breaking:`
ruleset (`FILE`), and the `proto-breaking` job in
[`.github/workflows/tests.yml`](../.github/workflows/tests.yml) runs `buf breaking`
against the pull request's base branch on every PR. On a PR into a `release-X.Y` branch, it
also runs against the last `vX.Y.Z` tag, or the branch tip before `vX.Y.0` exists.
Wire-incompatible changes — changing a field's type, reusing or renumbering a field, deleting a message, and so on — fail CI
before they can merge.

To run the same check locally against your `main` branch (or any other base ref):

```bash
make protos-breaking                                    # diff against local 'main' (on release-X.Y: last vX.Y.Z tag)
make protos-breaking BUF_BREAKING_AGAINST=".git#ref=origin/main"
```

This is intentionally separate from `make checks`: a breaking-change check is comparative
(it needs a base ref to diff against), so it only runs on pull requests and not on a plain
push.

---

## SDK API Changes (Go)

Panurus is a `v0.x` module (`github.com/LFDT-Panurus/panurus`), so under
[SemVer](development/versioning.md) its exported Go API is not yet frozen and may change
between minor releases. Even so, source-level breaking changes to exported symbols are
called out here so downstream code that imports the SDK can adapt during an upgrade.

### `role.Registry.GetWalletID` return type (issue #2063)

> [!WARNING]
> **Breaking change**: `(*Registry).GetWalletID` in
> `token/services/identity/role` changed its return type from `(string, error)` to the
> new `WalletIDResolution` struct. Code that calls this method directly on a
> `*role.Registry` will not compile until it is updated. Nothing inside the SDK breaks
> (the only in-tree callers are `Registry.Lookup` and the package's own tests; the
> `wallet.RoleRegistry` interface does not include `GetWalletID`), so this affects only
> downstream code that holds a concrete `*Registry` and calls `.GetWalletID` itself.

**Why it changed.** The old signature swallowed *every* storage error and returned
`("", nil)`, which callers read as *"no wallet is bound to this identity yet."* A
transient storage failure (timeout, connection reset) therefore masqueraded as an
unregistered identity and fell through the lookup chain to **create a duplicate wallet**
for an identity that already had one. The `(string, error)` shape was ambiguous by
design — `("", nil)`, `("", err)` and `("id", nil)` each mean something different and the
difference was easy to get wrong. `WalletIDResolution` makes the three outcomes explicit
so the "not found" vs "could not check" distinction is decided once and cannot collapse
into a silent miss.

Note that any downstream caller was already getting the **buggy** behaviour on the error
path (`("", nil)` instead of a real error); the new type is what surfaces that error
honestly.

**Migration.** Replace the `(string, error)` destructuring with an explicit branch on the
resolution's state. Treat anything that is neither `Bound()` nor `Unbound()` — i.e.
`Failed()`, or a zero-value resolution — as "binding unknown, do not fall through to
creation":

```go
// Before
wID, err := reg.GetWalletID(ctx, identity)
if err != nil {
    return err // NOTE: pre-fix this was unreachable — storage errors were swallowed
}
if len(wID) != 0 {
    use(wID) // a wallet is bound
}

// After
res := reg.GetWalletID(ctx, identity)
switch {
case res.Bound():
    use(res.WalletID) // a wallet is bound
case res.Unbound():
    // authoritative miss: safe to fall through and, ultimately, create a wallet
default: // res.Failed(), or a non-authoritative zero value
    return res.Err // storage failure — must NOT be treated as "no binding"
}
```

`WalletIDResolution` exposes `Bound()`, `Unbound()` and `Failed()` predicates; read
`WalletID` only when `Bound()` is true and `Err` only when `Failed()` is true. See the
type's Godoc in `token/services/identity/role/registry.go` for the full contract.

### `IsMe` / `AreMe` gained an `error` return (issue #2066)

> [!WARNING]
> **Breaking change**: the ownership-check methods `IsMe` and `AreMe` changed their return
> types to add a trailing `error`. Every direct caller must be updated before it compiles:
>
> | Symbol | Before | After |
> | :--- | :--- | :--- |
> | `driver.IdentityProvider.IsMe` | `IsMe(ctx, id) bool` | `IsMe(ctx, id) (bool, error)` |
> | `driver.IdentityProvider.AreMe` | `AreMe(ctx, ids...) []string` | `AreMe(ctx, ids...) ([]string, error)` |
> | `token.SignatureService.IsMe` / `.AreMe` | same | same |
> | `role.LocalMembership.IsMe` | `IsMe(ctx, id) bool` | `IsMe(ctx, id) (bool, error)` |
> | `membership.LocalMembership.IsMe` | `IsMe(ctx, id) bool` | `IsMe(ctx, id) (bool, error)` |
> | `ttx/dep.SignatureService.IsMe` | `IsMe(ctx, id) bool` | `IsMe(ctx, id) (bool, error)` |
>
> `token.SignatureService` is the public facade, so `tms.SigService().IsMe(...)` /
> `.AreMe(...)` call sites in downstream code are the most likely to break.

**Why it changed.** The old signatures had no way to report *"I could not check"*. A storage
failure while resolving ownership was swallowed and flattened into a confident `false` (for
`IsMe`) or a cache-only partial slice (for `AreMe`). A caller then treated an owned identity
as **not** owned — for example dropping an owned token from the vault during a restart when
the signer cache is cold and the backing store briefly errors. The `error` return makes the
"couldn't check" outcome explicit so it can no longer masquerade as an authoritative
"not mine".

**Migration.** Destructure the new `error` and stop on it rather than trusting the boolean or
slice. On error, the boolean must be ignored and the slice is `nil` (not a partial answer):

```go
// Before
if sigService.IsMe(ctx, id) {
    use(id)
}

// After
mine, err := sigService.IsMe(ctx, id)
if err != nil {
    return err // could not check — do NOT treat as "not mine"
}
if mine {
    use(id)
}
```

The error distinguishes a caller-driven abort (a cancelled or deadline-exceeded context —
`errors.Is(err, context.Canceled)` / `context.DeadlineExceeded`) from a genuine storage
failure, so a cancellation is not misread as a broken backend.

### `GetSigner` no longer answers for multisig and policy identities (issue #2817)

> [!WARNING]
> **Behaviour change**: `SigService().GetSigner(id)` now fails when `id` is a composite multisig
> or policy identity. `IsMe(id)` is unaffected.

**Why it changed.** No deserializer can rebuild a signer from a composite identity; the only thing
that ever answered those calls was the provider's signer cache, which is gone. The old behaviour
held only while the entry survived that 50-entry cache, so it was already unreliable.

**Migration.** Unwrap first and sign per component, as the SDK's own signing path does
(`ttx/collectendorsements.go`): `multisig.Unwrap(id)` or `boolpolicy.Unwrap(id)`, then `GetSigner`
on each component identity.

**Removed exported symbols.** The cache and its knob took these with them:

| Removed | Replacement |
|---|---|
| `identity.SignerEntry` | none; signers are held as `driver.Signer` |
| `identity.DefaultSignerCacheSize` | none |
| `identity.ProviderOption`, `identity.WithSignerCacheSize` | none; `NewProvider` no longer takes options |
| `config.Wallets.SignerCacheSize`, `(*IdentityConfig).SignerCacheSize()` | none |

`identity.NewProvider` lost its trailing `opts ...ProviderOption` parameter, so a call that passed
options no longer compiles; drop them. A `core.yaml` that still sets
`token.tms.<tms>.wallets.signerCacheSize` keeps loading — unknown keys are ignored — so no
configuration has to change.

---

### The token API no longer references the Fabric Smart Client (issue #2890)

`token`, `token/token` and `token/driver` carry no Fabric Smart Client (FSC) reference,
directly or transitively, so an application can depend on the Token API without
inheriting FSC. See [Token API](tokenapi.md#no-fabric-smart-client-in-the-token-api) for
the contract. What breaks downstream:

| Was | Now | What to do |
|---|---|---|
| `driver.Identity` = FSC's `view.Identity` | its own `[]byte` type, same methods | convert single values for free; for slices use `ttx.ToTokenIdentities` / `ttx.ToViewIdentities`. Wallet lookups are unaffected (`driver.AsIdentity`) |
| `logging.Logger` alias | `token.Logger` interface (`Debugf`, `DebugfContext`, `Infof`, `Warnf`) | nothing — the logger you pass already satisfies it |
| a `nil` logger panicked on first use | **behaviour change:** a `nil` logger is replaced with one that discards | nothing, but a component that relied on the panic to catch a missing logger now runs silently |
| `NewManagementServiceProvider(tmsProvider, ...)` | takes a `token.LoggerFactory` first | pass a factory, or `nil` to discard. It is called with each TMS's `"<network>.<channel>.<namespace>"`, and with `"tms"` for the provider itself. The SDK's factory, `logging.TokenAPILogger`, keeps the TMS logger names `panurus.<network>.<channel>.<namespace>`. The provider logs under `panurus.tms`, was `panurus`; a `panurus` spec entry still covers it. A custom factory chooses its own names |
| `ServiceOptions.Initiator`, `token.WithInitiator` | removed | nothing — they had no caller |
| FSC iterator / reducer aliases | `driver.Iterator[V]`, `token.Reducer[V, S]` | nothing — identical shape, values flow both ways |
| `token.ErrTMSNotFound` | `driver.ErrTMSNotFound`, re-exported from `token` and `token/core` | nothing — `errors.Is` works against either name |
| FSC's `errors` pass-through inside the three packages | the standard library: `errors.New`, `fmt.Errorf` with `%w` | nothing — `errors.Is` and `errors.As` still match; errors no longer carry a stack trace |
| `IsEnabledFor(zapcore.Level)` as the debug probe | optional `token.DebugEnabler` (`DebugEnabled() bool`) | a logger handed to `token` directly must implement it to keep the debug-only self-checks (e.g. `VerifyTransfer`); the SDK's logger already does; wrap an FSC logger in `logging.DebugLogger` to get it. Without it they are skipped |
| `driver.ResourceLimits`, `ResourceLimitsProvider`, `StaticResourceLimits`, `DefaultResourceLimits` | moved to `token/token`; `services/utils` also exposes them as aliases | change `driver.X` to `token.X` (package `token/token`) or `utils.X`. A reflect or `%T` type-name match changes from `driver.` to `token.` |
| `driver.WithIdentityNestingLimits`, `EnterCompositeIdentity`, `MaxIdentityComponentsFrom`, `ErrIdentityNestingTooDeep`, `ErrTooManyIdentityComponents` | moved to `token/services/identity/driver` | change the import path; the names are unchanged |
| `driver.CheckSingleSenderEID`, `driver.ErrMultipleSenderEIDs` | moved to `token` | change `driver.X` to `token.X` |
| `ToProtoIdentitySlice`, `FromProtoIdentitySlice`, `ToProtoAuditableIdentitySlice`, `FromProtoAuditableIdentitySlice` in `token/driver` | removed | nothing — they had no caller. Convert with a loop over `driver.Identity` |
| `driver.TypedAction` | its own struct with the same fields (`Type`, `Raw`) | nothing — composite literals and field access still compile |
| `integrity.ErrEmptyIdentity` | same value as `driver.ErrEmptyIdentity` | nothing — `errors.Is` matches either |

## Reporting Versions

During an upgrade, check which Panurus version and protocols a binary speaks. `node`, `tokengen`, `tokendiag` and `skicleanup` have a `version` command. `--json` prints one JSON object. The package `token/services/buildinfo` computes the values.

| Field | Meaning |
|---|---|
| `panurus_version` | Version of the Panurus root module in the binary. A module replaced by a local directory, as in a build from the repository, reports `(devel)`. `unknown` means the binary does not link the module. |
| `protocol_version` | `driver.ProtocolV1`, the version of the token request format. |
| `envelope_version` | `CurrentVersion` of the session envelope. A node rejects an envelope of another version. |
| `drivers` | Token driver identifiers, for example `fabtoken.v1`. |

`tokengen`, `tokendiag` and `skicleanup` add `program`, `vcs_revision`, `vcs_modified`, `go_version`, `os` and `arch`.

`node version` prints the FSC output and then a `Panurus:` line. `node version --json` keeps the FSC fields and adds the four fields above in a `panurus` object. The FSC `stores` list includes the Panurus SQL stores, which the token SDK registers when it is loaded. The `components` list has no Panurus entries: Panurus registers no wire component.

A node logs the same values at info level each time it builds a token management service, which includes a rebuild after a public parameters update: `tms [<id>] started: panurus [...] protocol [...] envelope [...] drivers [...]`.

## Fabric Smart Client Upgrades

Panurus nodes run on [Fabric Smart Client](https://github.com/hyperledger-labs/fabric-smart-client)
(FSC), so an FSC bump can change how a node starts and stores data. This section lists only what
affects operators; FSC's own upgrade guides have the full details. Each section covers one FSC
minor release. To upgrade across several, follow the sections in order.

### FSC v0.26 to v0.27

- **Back up every database first.** On first start the vault state table and the KVS table
  reorder their primary key from `(pkey, ns)` to `(ns, pkey)`, once. On Postgres the database user
  must own those tables, or startup fails. On SQLite a replica that waits on the rebuild past
  `busy_timeout` fails with `SQLITE_BUSY` and finds the table reordered on restart.
- **Persistence names** may contain only letters, digits, `_` and `-`; any other name fails
  startup.
- **Environment configuration**: only variables that start with `CORE_` are read, and `__` in a
  variable name maps to a literal `_` in the key.
- **SQLite**: the `cache_size=1000000000` default is dropped. Set it in the `dataSource` if you
  rely on it.
- **Postgres**: opening a database now waits for it; see
  [Postgres Startup Connection Timeout](services/storage.md#postgres-startup-connection-timeout).
- **P2P**: a node answers a view it does not host with `unknown_view: <view>`, and an overloaded
  node prefixes its rejection with `busy: `. Upgrade nodes that talk to each other together.

See FSC's
[v0.26 to v0.27 upgrade guide](https://github.com/hyperledger-labs/fabric-smart-client/blob/v0.27.0/docs/upgrade/v0.26-to-v0.27.md).

### FSC v0.27 to v0.28

- **Panurus stores are versioned.** They use FSC's migration framework: `node migrate`, `node migrate --check`
  and `node version --json` cover them. See [Storage DB Schema Upgradability](#storage-db-schema-upgradability)
  (issue #2636).
- **`skipCreateTable: true` now checks the Panurus schema.** Before, it ran no DDL and checked nothing. Now a
  Panurus store whose schema has a pending step fails to open with `schema migration pending`, and the node
  does not start. That includes tables a DBA created by hand, which have no version row. Run `node migrate`
  first, from a role that owns the tables. A deployment that keeps the DDL outside Panurus sets
  `token.storage.schemaManagement: external` instead, see
  [Schema managed outside Panurus](#schema-managed-outside-panurus).
- **`queryTimeout` applies to Panurus tables.** A persistence's `queryTimeout` bounds the statements of the Panurus
  stores and of the auditor EID locker, as it bounds those of the FSC stores (issue #2695). The deadline of an
  iterator lasts until `Close`. A node with no `queryTimeout` keeps unbounded statements.
- **`schema_openers` grants.** Every FSC and Panurus store records its open in `<prefix>_schema_openers`. A node
  with `skipCreateTable: true` needs `SELECT`, `INSERT` and `UPDATE` on that table, or its FSC
  stores fail to open and the node does not start. With `skipCreateTable: true`, an FSC store with a
  pending step fails to open with `schema migration pending`: run `node migrate` first.
- **`/readyz` reason `migrating`** also reports the migrations of the Panurus stores: a node that runs their
  steps is not ready until they finish.
- **Shutdown.** On SIGTERM, SIGINT or `Node.Stop` the node drains before it stops, for up to
  `fsc.shutdown.drainTimeout` plus `fsc.shutdown.teardownTimeout`, 30s each by default. Set the
  Kubernetes `terminationGracePeriodSeconds` to at least the `preStop` sleep plus both timeouts plus
  5s (70s with a 5s `preStop` and the defaults). A view still running at the drain deadline is
  cancelled and its client gets gRPC `Aborted` (HTTP 409): it may have had effects, so check its
  outcome instead of retrying it. A new view-API command gets `Unavailable` (HTTP 503): retry it on
  another replica. A Panurus finality wait lasts longer than the default drain (5 minutes for
  `ttx.NewFinalityView`, 10 minutes for `ttx.NewOrderingAndFinalityView`, longer when the network's
  own finality timeout is longer), so a transfer in its finality wait is cancelled at the drain
  deadline, and Panurus reports that as a finality timeout (issue #2639). Check the transaction
  status before you retry it.
- **Channel key.** FSC sends a transaction to another node only once the node has read block 0 of
  the channel (the channel key). Until then the send, and so the endorsement, fails; there is no
  sentinel error. A node that has just started, or has not received block 0, retries the call.
- **Binding store.** FSC's `Bind` keeps the first owner of an identity, and bindings that an earlier
  release stored were not checked. Audit `fsc_default_bind` once for planted rows, as FSC's guide
  describes (a row whose `bound_to` belongs to a different node than `long_term`), and delete them
  while the node is stopped. Alert on `binding_refused`, `binding_conflict` and `store_conflict` in
  `fsc_view_services_security_rejections{kind}` (see #2645 and #2646).
- **libp2p**: upgrade replicas that share a peer ID together, or drain the v0.27 replicas first.
  Otherwise a v0.27 replica can be handed a session that a v0.28 replica negotiated at version 2,
  and it cannot decode it.
- **Roll back**: until contract step 2 has run on the endorse-tx store and the vault, a v0.28 node
  can go back to v0.27. After `node migrate --contract` has run, rolling back needs a backup taken
  before it (see [FSC v0.29 to v0.30](#fsc-v029-to-v030)).

See FSC's
[v0.27 to v0.28 upgrade guide](https://github.com/hyperledger-labs/fabric-smart-client/blob/v0.28.0/docs/upgrade/v0.27-to-v0.28.md).

### FSC v0.28 to v0.29

- **Stop all replicas of a node before upgrading it**: v0.28 and v0.29 replicas cannot run side by
  side. Organizations still upgrade independently; upgrades within v0.29 (v0.29.0 to v0.29.2) are rolling.
- **No schema step**: roll back by running v0.28 on the same database. `node migrate --contract`
  is not required for v0.29, but it is required before v0.30 on a database that FSC v0.27 or older
  created (see [FSC v0.29 to v0.30](#fsc-v029-to-v030)).
- **WebSocket P2P TLS**: under `fsc.p2p.opts.websocket.tls`, `enabled`/`clientAuth*: false` or a
  cert other than the `fsc.identity` keypair now fails startup; remove those keys.
  `serverNameOverride` now takes effect.
- **Readiness**: alert on the `/readyz` reason `grpc server stopped` (`/healthz` stays 200) and
  restart the node.
- **Logging**: `logging.otel.sanitize: true` now applies to the span events of every logger. Their
  names start with `[nonprintable]` and a space when characters were removed. Update the trace
  queries and alerts that match event names.
- **Ordering**: a Fabric node whose `fabric.<network>.ordering.connectionPoolSize` is `0` or
  negative logs `invalid ordering.connectionPoolSize` and uses the default, 10. Set a positive
  value or remove the key.
- **Chaguar**: the ledger retries an `Unavailable` call once on another committer.
- **Chaguar recovery (v0.29.2)**: the ledger reports "tx not found" only when the committer answers
  `NotFound`. An unreachable committer no longer marks a committed transaction `Orphan`; recovery
  retries it on the next sweep.

See FSC's
[v0.28 to v0.29 upgrade guide](https://github.com/hyperledger-labs/fabric-smart-client/blob/v0.29.2/docs/upgrade/v0.28-to-v0.29.md).

### FSC v0.29 to v0.30

- **Run `node migrate --contract` before the upgrade** on a database that FSC v0.27 or older
  created and on which it never ran. v0.30 refuses to start on the endorse-tx store or the vault of
  such a database, with an error that ends in
  `required contract step has not run; run node migrate --contract`. Run the command with v0.28,
  v0.29 or v0.30. It exits 12 while the openers table records a binary that lacks the step; add
  `--forget-opener <fsc.id>` for each listed node that has no v0.27 or older replica left. On a
  large store, run it in a maintenance window. A store that v0.28 or v0.29 created already ran the
  step. The command does not touch Panurus stores (see [FSC v0.27 to v0.28](#fsc-v027-to-v028)).
- **Wire format v2 only.** Every peer must run FSC v0.28 or later. v0.30 and a node of v0.27 or
  older refuse each other's sessions, for every view.
- **Logging**: a node with an invalid `logging.spec` or `logging.format` fails to start with an error
  that names the key. v0.29 panicked. With the libp2p comm driver, libp2p's lines go through FSC
  logging under the logger `libp2p` and follow `logging.spec`; add `libp2p=warn` unless you want
  its Info and Debug lines. Alerts that match FSC log text, such as the delivery and comm lines,
  need updating: see FSC's guide.
- **Tracing**: a node with tracing on samples a request its caller did not sample by
  `fsc.tracing.sampling.ratio`. Upgrade the nodes with tracing on first to keep their traces.

See FSC's
[v0.29 to v0.30 upgrade guide](https://github.com/hyperledger-labs/fabric-smart-client/blob/v0.30.0/docs/upgrade/v0.29-to-v0.30.md).

### FSC v0.30 to v0.31

- **Chaguar: upgrade all nodes of the network together.** A v0.31 endorser refuses a transaction
  whose txID is not `ComputeTxID(nonce, creator)` over the creator as the signature header carries
  it, and a v0.30 node derives it over the full serialized identity for an X.509 creator. A
  partial upgrade shows up as warn lines and `fsc_view_services_security_rejections{kind="invalid_tx"}`
  on the upgraded endorsers. Fabric networks are not affected.
- **Chaguar platform name.** A v0.31 node reads `chaguar` as the platform name in envelopes, finality
  requests and the session preamble, and still writes `fabricx`. `core.yaml` keeps `driver: fabricx`.
  A v0.30 node does not read `chaguar`.
- **idemix v0.4.0.** A node that verifies an idemix signature with a revocation public key now
  rejects an identity whose revocation epoch public key signature is invalid, with an error that
  ends in `revocation epoch public key: epochPKSig invalid`. This happens when the revocation key
  was regenerated without reissuing the credentials.

See FSC's
[v0.30 to v0.31 upgrade guide](https://github.com/hyperledger-labs/fabric-smart-client/blob/v0.31.0/docs/upgrade/v0.30-to-v0.31.md).

### FSC v0.31 to v0.32

- **Chaguar platform name and driver.** A v0.32 node writes `chaguar` on the wire and in stores,
  and still reads `fabricx` from v0.31 peers and older stores. Reach v0.32 from v0.31, not from
  v0.30. Set `driver: chaguar` in `core.yaml` only once the node runs v0.32 for good (`driver:
  fabricx` stays supported with a deprecation warning).
- **Fabric driver name.** `driver: fabric` selects the Fabric driver (`driver: generic` stays
  supported with a deprecation warning). Set `driver: fabric` only once the node runs v0.32 for
  good.
- **Endorse-tx contract step 3.** On an existing SQL endorse-tx store, step 3 stays pending while
  v0.31 replicas run. Once no replica runs v0.31, run `node migrate --contract` with v0.32 (with
  `--forget-opener <fsc.id>` for retired v0.31 replicas).
- **Renamed loggers, metrics, and tracers.** Update `logging.spec` entries, dashboards, and alerts
  for the moved view, Fabric, and Chaguar packages (for example `fsc.platform.fabricx` →
  `fsc.platform.chaguar`, `fabricx_notification` / `fabricx_query` → `chaguar_notification` /
  `chaguar_query`, and the removed `fsc_fabric_core_generic_committer_notify_status` histogram).
- **Exit code of `node peers --check`.** Exits `14` instead of `11` on incompatible peers.
- **Shutdown.** A second SIGTERM/SIGINT, or `fsc.shutdown.teardownTimeout: 0`, skips the remaining
  drain and teardown waits.
- **Empty transaction creator.** `RequestApprovalView` and `SetupPublicParamsView` fail with
  `transaction creator is empty` when `TxID.Creator` is empty. When the TMS ID names no network,
  FSC v0.32's `endorser.NewTransaction` substitutes the default identity; when it names one,
  Panurus's `EndorserService.NewTransactionForNetwork` keeps the creator empty. In both cases the
  transaction ID would differ from the one the caller computed.
- **State queries take a context.** `lookup.ChannelStateQuerier.QueryStates` takes a
  `context.Context` as its first argument and runs the chaincode query under it, so cancelling a
  lookup cancels its query.
- **Composing a node.** Wrap the composed FSC modules with `tokensdk.NewFrom` and put application
  modules on top; do not pass `tokensdk.Module` to `viewsdk.Compose` or NWO's `AddModules`. See
  [Building a node](tokensdk.md#building-a-node).

See FSC's
[v0.31 to v0.32 upgrade guide](https://github.com/hyperledger-labs/fabric-smart-client/blob/v0.32.0/docs/upgrade/v0.31-to-v0.32.md).

### FSC v0.32 to v0.33

- **Reach v0.33 through v0.32.** v0.32 and v0.33 nodes work together, so nodes can be upgraded
  one at a time. A v0.31 node cannot talk to a v0.33 node.
- **Endorse-tx contract step 3 first.** v0.33 refuses to open a SQL endorse-tx store on which step
  3 has not run. Run `node migrate --contract` with v0.32 before the first replica of a node runs
  v0.33 (see [FSC v0.31 to v0.32](#fsc-v031-to-v032)).
- **Endorse-tx contract step 4.** v0.33 writes `fabric` instead of `generic` as the Fabric platform
  name, and its step 4 renames the stored `generic` rows. On an existing store the step stays
  pending while v0.32 replicas run. Once none runs, run `node migrate --contract` with v0.33. A
  store that v0.33 creates cannot be opened by v0.32, so rolling back means restoring a backup.
- **`driver: fabricx` is refused.** A node whose `core.yaml` names it fails to start. Set `driver:
  chaguar` while the node still runs v0.32.
- **Chaguar networks need a `driver` key.** A network without one gets the Fabric driver: a node
  with only the Chaguar driver fails to start, and a node with both runs the network as Fabric.
  Set `driver: chaguar`.
- **Channels open at start.** The node opens every configured channel when it starts. A channel
  that fails to open fails the start, and `/healthz` does not answer until the vault migrations
  are done.
- **Discovery cache.** Discovery results stay cached for `discovery.ttl` (default 5 minutes),
  which `discovery.timeout` no longer sets. A cached answer can miss a peer that just
  restarted until it expires. Set `discovery.ttl` where results must expire sooner.
- **Chaguar query metrics.** The `chaguar_query` series of `fsc_connection_state` and related
  metrics have an empty `channel` label. Drop `channel` from their selectors and alerts.
- **Duplicate driver names.** A node that registers two storage, KMS or Fabric platform drivers
  under one name fails to start. This affects custom node builds that add their own drivers.

See FSC's
[v0.32 to v0.33 upgrade guide](https://github.com/hyperledger-labs/fabric-smart-client/blob/v0.33.0/docs/upgrade/v0.32-to-v0.33.md).

---

## Configuration Changes

### FSC endorsement policy type

`services.network.fabric.fsc_endorsement.policy.type` accepts `1outn`, `all` or `namespace`,
ignoring case and surrounding whitespace. An empty value means `all`.

- Any other value, such as a typo, meant `all` up to v0.29. Since v0.30.0 the endorsement
  service fails to load with `unsupported endorsement policy type`. Set `all` to keep the
  behaviour of v0.29.
- A value such as `1OutN` or `Namespace` also meant `all` up to v0.29 and was rejected in
  v0.30.0. It is now accepted as the policy it names. Set `all` if you want to contact every
  endorser.

---

## Summary of Upgradability Responsibilities

| Component | Responsibility | Mechanism |
| :--- | :--- | :--- |
| **Tokens** | Owner / Issuer | `ttx.Transaction.Upgrade` (Burn & Re-issue) |
| **Driver** | Admin / SDK | `PostInit` (Automatic Spendability Toggle) |
| **Schema** | Developer / Admin | Manual SQL `ALTER` or Database Re-sync |
| **SDK API (Go)** | Downstream Developer | Update call sites per release notes (e.g. `Registry.GetWalletID` → `WalletIDResolution`; `IsMe`/`AreMe` → trailing `error`; `driver.Identity` no longer an FSC alias) |
