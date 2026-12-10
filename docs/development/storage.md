# Storage

For an introduction into the concepts of Database, Persistence, Driver, Store, read [this documentation](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/platform/view/services/db-driver.md).

SQL is not written by hand in these layers: the stores build it with the query-builder
DSL documented in [SQL Query DSL](./sql-query-dsl.md), which also covers the pagination
strategies and their trade-offs. Where the two SQL backends behave differently -
the decorated write handle, time-offset rendering, and the delivery guarantees of
Postgres notifications - see [Backend-specific behaviour of the SQL
stores](#backend-specific-behaviour-of-the-sql-stores).

The project utilizes the following layers of abstraction on top of the database layer:
* `Store`: executes the SQL queries. A `Store` is only used from within the `StoreService` of the same kind.
* `StoreService`: extends the `Store` (of the same kind) by adding extra functionality (e.g. keeping maps, cache, or combining functionalities of the underlying store). A `StoreService` does not have any other dependency, but the `Store`.
* `Service`: combines `StoreService` and `Service` instances to provide more complete functionality that can be used by the application.
  Each domain has a `Store`, a `StoreService` and potentially a `Service`.

Panurus utilizes a robust data management system to ensure the secure and reliable tracking of all token-related activities.
This system leverages several stores, each with a specific purpose:

* **Transaction Store (`ttxdb`)**:
  This critical store serves as the central repository for all transaction records.
  It captures every token issuance, transfer, or redemption, providing a complete historical record of token activity within the network.
  The `ttxdb.StoreService` store is located under [`token/services/ttxdb`](./../../token/services/storage/ttxdb). It is accessible via the `ttx.Service`.

* **Token Store (`tokendb`)**:
  The `tokendb` acts as the registry for all tokens within the system.
  It stores detailed information about each token, including its unique identifier, denomination type (think currency or unique identifier), current ownership, and total quantity in circulation.
  By referencing the `tokendb`, developers and network participants can obtain a clear picture of the token landscape.
  The `tokendb.StoreService` is used by the `Token Selector`, to select the tokens to use in each transaction, and by the `Token Vault Service` to provide its services.
  The `tokendb.StoreService` service is located under [`token/services/tokendb`](./../../token/services/storage/tokendb). It is accessible via the `tokens.Service`.

* **Audit Store (`auditdb`)** (if applicable):
  For applications requiring enhanced auditability, the `auditdb` provides an additional layer of transparency.
  It meticulously stores audit records for transactions that have undergone the auditing process.
  This functionality is particularly valuable for scenarios where regulatory compliance or tamper-proof records are essential.
  The `auditdb.StoreService` is located under [`token/services/auditdb`](../../token/services/storage/auditdb). It is accessible via the `auditor.Service`.

* **Identity Store (`identitydb`) and Wallet Store (`walletdb`)**:
  The `identitydb` plays a crucial role in managing user identities and wallets within the network.
  It securely stores wallet configurations, identity-related audit information, and so on, enabling secure interactions with the token system.
  The `identitydb.StoreService` is located under [`token/services/identitydb`](./../../token/services/storage/identitydb).
  It also supports **Dynamic Identity Discovery** via the `IdentityNotifier`. This notifier allows services like `LocalMembership` to pro-actively subscribe to new identity configurations added to the database at runtime, ensuring Panurus can pick up new identities without a restart.

## Configuration

Panurus offers flexibility in deploying these databases. Developers can choose to:

* **Instantiate in Isolation:** Each database can operate independently, utilizing a distinct backend system for optimal performance and manageability.
  Here is an example of configuration
```yaml
token:
  tms:
    mytms: # unique name of this token management system
      network: default # the name of the network this TMS refers to (Fabric, etc)
      channel: testchannel # the name of the network's channel this TMS refers to, if applicable
      namespace: tns # the name of the channel's namespace this TMS refers to, if applicable
      # db specific driver
      tokendb:
        persistence: my_token_persistence
```

* **Shared Backend:** Alternatively, a single backend system can be shared by all databases, offering a more streamlined approach for deployments with simpler requirements.
```yaml
token:
  tms:
    mytms: # unique name of this token management system
      network: default # the name of the network this TMS refers to (Fabric, etc)
      channel: testchannel # the name of the network's channel this TMS refers to, if applicable
      namespace: tns # the name of the channel's namespace this TMS refers to, if applicable
```

The specific driver used by the application will ultimately determine the available deployment options.
Don't forget to import the driver that you are ultimately using with a blank import in your executable.

For the list of options to configure sql datasources, refer to the [Fabric Smart Client](https://github.com/hyperledger-labs/fabric-smart-client/) documentation.

## SQL Implementation and Data Criticality

Panurus stores data in several SQL tables. Understanding which tables are "source of truth" and which can be reconstructed from the ledger is vital for disaster recovery and migration planning.

### Table Schema Overview

| Store | Table Name | Primary Key | Description | Criticality |
| :--- | :--- | :--- | :--- | :--- |
| **Keystore** | `key_store` | `key` | Local private keys and secrets. | **Critical** |
| **Identity** | `id_cfgs` | `id, type, url` | Wallet and identity configurations. | **Critical** |
| | `id_info` | `identity_hash` | Audit info and metadata for identities. | **Critical** |
| | `id_signers` | `identity_hash` | Signer information for identities. | **Critical** |
| **Wallet** | `wallets` | `identity_hash, wallet_id, role_id` | Mapping of identities to wallets. | **Critical** |
| **Token** | `tokens` | `tx_id, idx` | Unspent and spent token records. | Recoverable |
| | `tkn_own` | `tx_id, idx, wallet_id` | Ownership relationship for tokens. | Recoverable |
| | `public_params` | `raw_hash` | Cached public parameters of the system. | Recoverable |
| | `tkn_crts` | `tx_id, idx` | Token certifications (for privacy drivers). | Recoverable |
| **TTX** | `requests` | `tx_id` | Full token requests and their statuses. | **Semi-Critical** |
| | `txs` | `id` (UUID) | Granular transaction records. | Recoverable |
| | `movements` | `id` (UUID) | Granular movement records (per enrollment ID). | Recoverable |
| | `req_vals` | `tx_id` | Validation metadata for requests. | Recoverable |
| | `tx_ends` | `id` (UUID) | Endorsement acknowledgments. | Recoverable |
| **Lock** | `tkn_locks` | `tx_id, idx` | Temporary locks for pending transactions. | Transient |

### Token Query Paths and Indexes

The `tokens` table is the one read on the hot path: the token selector queries a wallet's
spendable tokens on every transfer, and re-queries them on every retry. Its indexes are
therefore shaped around the predicates those queries use.

| Index | Columns | Partial predicate | Serves |
| :--- | :--- | :--- | :--- |
| `idx_spent_<t>` | `is_deleted, owner` | — | Owned/spent sweeps. |
| `idx_ski_cleanup_<t>` | `is_deleted, spent_at` | — | Keystore cleanup of deleted tokens. |
| `idx_owner_wallet_id_<t>` | `owner_wallet_id` | — | Lookups by owning wallet. |
| `idx_owner_wallet_part_<t>` | `owner_wallet_id, token_type` | `is_deleted = false AND owner = true` | Unspent tokens of a wallet and type. |
| `idx_issued_<t>` | `redeemed, token_type` | `issuer = true` | Issued/redeemed balances. |
| `idx_spendable_amount_<t>` | `owner_wallet_id, token_type, amount` | `is_deleted = false AND owner = true AND spendable = true` | Spendable tokens of a wallet and type, by amount. |
| `idx_wallet_id_<o>` (on the ownership table) | `wallet_id` | — | Full-history lookups by `ownership.wallet_id` (e.g. `QueryTokenDetails` with `IncludeDeleted`); the primary key `(tx_id, idx, wallet_id)` cannot serve that predicate. |
| `idx_wallet_unspent_<o>` (on the ownership table) | `wallet_id` | `spent = false` | Branch 2 of `UnspentTokensIteratorBy`, which filters `ownership.wallet_id` with a literal `spent = false` predicate (so the partial index stays eligible under PostgreSQL generic plans; the planner still chooses between it and `idx_wallet_id_<o>` by cost), allowing the planner to skip spent history when selected. |

`amount` is a `NUMERIC(78, 0)` mirror of the authoritative hex `quantity`, maintained on
write by `StoreToken`. `idx_spendable_amount_<t>` makes it usable as a range: with equality on
`owner_wallet_id` and `token_type`, an amount range and an ordering by amount are both
satisfied from the index, without a sort step.

#### Bounded spendable queries

`TokenStore` offers two ways to read a wallet's spendable tokens:

* `SpendableTokensIteratorBy(ctx, walletID, tokenType)` returns **all** of them, **ascending by
  amount** and unlimited. This is what the selector uses, and the order is load-bearing:
  sherdlock scans candidates smallest-first so a small payment does not lock a large token,
  and it shuffles only within runs of equal amount, so discarding the database's order would
  break both (see [selector](../services/selector.md), #2395). `idx_spendable_amount_<t>`
  supplies the order with no sort step.
* `QuerySpendableTokens(ctx, params)` takes a `SpendableTokensQuery` and adds amount bounds, an
  optional ordering and an optional limit, for a caller that needs only part of the set. The
  zero value is equivalent to `SpendableTokensIteratorBy` with an empty wallet and type, except
  that the iterator asks for `AmountAscending`.

Both exclude tokens that currently have a row in `TokenLocks`. The anti-join lives in the
query the two share, so a bounded caller never sees a candidate the unbounded one hides: a
selector that can already tell a token is held by another consumer does not start a race for
it (#2395). The row-level insert into `TokenLocks` remains the race-safe backstop for the
window between this read and that insert.

```go
// The three largest spendable TST tokens of alice's wallet worth at least 100.
it, err := store.QuerySpendableTokens(ctx, driver.SpendableTokensQuery{
    WalletID:  "alice",
    TokenType: "TST",
    MinAmount: big.NewInt(100),
    Order:     driver.AmountDescending,
    Limit:     3,
})
```

`MinAmount` and `MaxAmount` are inclusive, and are also available on
`QueryTokenDetailsParams`, so `QueryTokenDetails` can be restricted to an amount range.
`Balance` takes only a wallet and a type and so exposes no bounds, though the query it builds
honours them if a future caller of the internal balance path sets them.

Two properties are worth keeping in mind:

* **Ties are unordered.** Ordering is by `amount` alone, so that the index satisfies the sort.
  Tokens of equal amount are returned in unspecified order, which makes `Limit` a window
  rather than a page — there is deliberately no `Offset`, since offset pagination over
  unstable ties would skip and repeat rows.
* **SQLite is exact only up to `int64`.** SQLite gives a `NUMERIC` column NUMERIC affinity and
  converts an integer literal wider than `int64` to `REAL`. Amount comparisons on SQLite are
  therefore approximate beyond `int64`, which is the same limit that already applies to the
  values stored in the column. Postgres keeps full `NUMERIC(78, 0)` precision.

### Data Criticality Analysis

#### 1. Critical Data (Cannot be lost)
*   **Keys and Secrets (`Keystore`)**: If the private keys stored here are lost and not backed up elsewhere (e.g., in an HSM), any tokens owned by those keys become **permanently unspendable**.
*   **Identity and Wallet Metadata**: These tables contain the "glue" that connects cryptographic identities to user-friendly wallet IDs and provides the audit info required to prove ownership (especially in privacy-preserving drivers like ZKATDLog). Without this, Panurus might not be able to identify which tokens on the ledger belong to which local wallet.

#### 2. Recoverable Data (Can be reconstructed)
*   **Token and Transaction Records**: Most data in `tokendb` and `ttxdb` is derived from the ledger. If the local database is lost but the keys are preserved, Panurus can perform a **Vault Rescan**. During a rescan, Panurus iterates through the ledger history, uses the local keys to identify relevant transactions, and repopulates the local tables.
*   **Public Parameters**: These are typically broadcast on the ledger or provided by the network configuration.

#### 3. Semi-Critical Data
*   **Requests Metadata**: While the core transaction is on the ledger, the `requests` table may contain `application_metadata` (custom JSON provided by the app) that is not always stored on-chain. If your application relies on this local-only metadata, it must be backed up.
## Query timeout

The persistence option `queryTimeout` bounds the SQL statements of the Panurus stores, as it bounds those of the FSC stores.
The drivers copy it from the persistence configuration to the `RWDB` they pass to the store constructors, and each store keeps it.
Zero adds no deadline. A value below 100ms is rejected when the persistence is read, so write it with a unit, such as `30s`.

Each store call derives a context with the deadline, and releases it when the call returns:

* A call that runs one statement is bounded by it.
* A call that runs several statements, or a write transaction, has one deadline for the whole call: `DeleteTokens`, `RegisterIdentityDescriptor`, `RecordValidationFailure`, and the methods of a `TokenTransaction`, a `TransactionStoreTransaction` and an `EndorserStoreTransaction`.
  Those transactions are opened by `NewTokenDBTransaction` and its like, and their commit belongs to the caller: the deadline starts again at each method.
* An iterator holds the deadline until `Close`, so it covers reading the rows. A consumer that reads slower than the deadline fails with `context.DeadlineExceeded`.
* `KeyStore.Put`, `Delete` and `GetRaw` take no context, so they derive it from `context.Background()`.
* The acquisition of a leadership (the recovery and cleanup leaders, and `AcquireLeadership`) is bounded. The connection it returns outlives the deadline.
* The auditor EID locker follows the `queryTimeout` of the audit store, see [Auditor](../services/auditor.md).

The deadline does not cover the schema migration, the `LISTEN` connection of the notifiers, or the transactions that a caller opens with `NewTokenDBTransaction`, `NewTransactionStoreTransaction` and `NewEndorserStoreTransaction` between their statements.

## Schema versioning of the SQL stores

Every SQL store implements `migrate.Versioned` of FSC: `StoreName`, the primary table of the store, and `Steps`, its schema as ordered steps.
The drivers build the stores through `migrate.CreateSchema`, with the migration options of the persistence (`ConfigProvider.MigrateOptions`), so opening a store runs its pending steps, and with `skipCreateTable` it fails if any is pending.
With `token.storage.schemaManagement: external` (`common.StorageConfig.ExternalSchema`) `prepareSchema` returns without calling `migrate.CreateSchema`: the drivers run no DDL and neither read nor write the versions and openers tables, with or without `skipCreateTable`.
The audit store reports the mode through `ExternalSchema`, which the guard keeps visible, so the auditor EID locker skips its migration too.
`node migrate` skips the stores of such a node (`openAllStores`).
[Storage DB Schema Upgradability](../upgradability.md#storage-db-schema-upgradability) describes this for operators.
The FSC documents, [Schema versioning](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/platform/view/services/schema-versioning.md) and [Schema migrations](https://github.com/hyperledger-labs/fabric-smart-client/blob/main/docs/platform/view/services/schema-migrations.md), describe the framework.

The code is in `token/services/storage/db/sql/common/schema.go` and the `schema` method of each store.
A store lists:

1. its tables, as `CREATE TABLE IF NOT EXISTS` statements, in dependency order;
2. a Go function that adds the columns that older schemas lack, with `addMissingColumns`, or checks the columns that no step can add, with `requireColumn`;
3. its indexes, as `CREATE INDEX IF NOT EXISTS` statements.

`GetSchema` returns the tables and the indexes as one script, which the `CreateSchema` of each store runs.
`CreateSchema` does not add the columns of step 2 and does not record a version. The drivers do not call it; the tests that build a store by hand do.

To change the schema of a store after a release shipped it:

1. Append a step with the next version number, after the last step that `steps` in `schema.go` builds. Do not edit a released step, and so not its `CREATE TABLE` or `CREATE INDEX` statements: a database that applied it never runs it again, and the golden files fail when its hash changes.
   A new database runs the released steps, then the new one, so it gets the change from the new step.
   Use `addMissingColumns` for a column, so that the step accepts a table that already has it.
2. Make the same change in every store that creates the table. `Requests` is created by the token store and the transaction store, `TokenLocks` by the token store and the token lock store.
3. Run the tests with `FSC_UPDATE_STEPS=1` to record the new steps in `testdata/steps`, and check that the diff of the golden files only appends lines.

The stores with a notifier have the trigger step after the indexes on Postgres, so a step that follows it there has a number that SQLite does not use: record each dialect on its own.

A step must leave the store readable by the previous release, so it only adds: tables, columns, indexes and triggers.
A change that drops or rewrites what the previous release reads is a contract step, see the FSC document.

A table that references another store's table needs that store opened first.
`openAllStores` in `token/sdk/dig/stores.go` and the wallet provider of each driver keep that order.

On Postgres the stores with a notifier have a last step that installs the trigger.
The notifier does not install it at the first subscription any more.

### Where the steps are reported

* `sqlite.Schemas`, `postgres.Schemas` and the `Schemas` of the locker build the stores without a database.
  The SDK registers them with `migrate.RegisterSchemas` when it is built, so that `node version --json` lists them.
* The tests check them against `testdata/steps/<dialect>-<store>.steps`, one line per step: version, hash and name.
  A recorded line that changes fails the test.
  The hash covers the SQL of a step, and not its Go function, so the fixtures test the functions.
* The store opener entry, `newStoreOpenerEntry`, makes `node migrate` open the stores of every configured TMS.

### Upgrade fixtures

`token/services/storage/db/dbtest/testdata/upgrade/<release>` holds what a release created: `schema.sql`, which its stores ran, `data.sql`, the rows its stores wrote, and `db.sqlite`, the two scripts applied to a SQLite file.
`dbtest.UpgradeTest` opens the stores of such a database with the current code, reads the rows back, and writes through the columns that the release lacked.
The SQLite and the Postgres tests run it for every release in `dbtest.UpgradeReleases`.

To add a release, write its `data.sql` for the columns it has, add it to `UpgradeReleases`, and run `generate.sh <release>` from the fixture directory.
The script runs `dumpschema.go` in a checkout of the release tag, because it uses the API of that tag, and builds `db.sqlite`.

## Backend-specific behaviour of the SQL stores

The stores under [`token/services/storage/db/sql/common`](./../../token/services/storage/db/sql/common)
are backend-independent: they build a statement with the query DSL and run it
through a read handle and a write handle. The two SQL backends,
[`postgres`](./../../token/services/storage/db/sql/postgres) and
[`sqlite`](./../../token/services/storage/db/sql/sqlite), supply those handles and
a condition interpreter. The `memory` backend is the SQLite one pointed at
`file::memory:?cache=shared`, not a separate implementation, so everything below
about SQLite applies to it too.

The backends do not export their store types. A caller gets a store from the `Driver`
of a backend, as a `storage/db/driver` interface. The only store constructor that
postgres exports is `NewTokenLockStore`, and it returns a `driver.TokenLockStore`.
sqlite exports `NewTokenLockStore`, which also returns a `driver.TokenLockStore`, and
`NewTokenStore`. A capability that only one backend has, such as the `LockBatch` of the
Postgres token lock store, is found by a type assertion on an interface the caller
declares (#3011).

Two things differ per backend and are worth knowing before adding a store.

### The write handle may be decorated (`common.WriteDB`)

A store takes its write handle as `common.WriteDB` rather than `*sql.DB`, which
lets a backend wrap the write path. `*sql.DB` satisfies the interface, so
Postgres passes its pool straight through.

SQLite does not. Its write pool is opened with `maxOpenConns=1` and
`busy_timeout=5000`, so a statement that still comes back `SQLITE_BUSY` was
blocked by a *different* connection — another store on the same file, or another
store's pool on the shared-cache in-memory database — for more than five
seconds. The sqlite package wraps the pool (`newBusyRetryWriteDB`) so such a statement is
retried a bounded number of times with exponential, jittered backoff instead of
surfacing to the caller. Every SQLite store constructor wraps its handle; a test
asserts that, so a new store that forgets to will fail.

`Exec` and `ExecContext` are retried per statement, and `ExecTx` retries a
whole transaction callback under the same backoff policy. Direct `Begin` and
`BeginTx` calls still return a raw `*sql.Tx` whose statements go straight to
the driver, because retrying one statement of a transaction is not meaningful —
the whole transaction has to be replayed, and only the caller can decide to do
that.

Two consequences for new code:

* Take `common.WriteDB`, not `*sql.DB`, in a new store. If you need a dedicated
  connection (as Postgres advisory locks do), use its `Conn` method; do not
  reach for the concrete pool.
* If a SQLite code path must tolerate write contention and needs a transaction,
  handle the retry at the level of the whole transaction (for example via
  `ExecTx`).

### Time offsets are rendered by the interpreter

`cond.OlderThan` and friends do not bind a timestamp computed in Go; they render
an expression the database evaluates, so the comparison uses the database's
clock. Each interpreter renders it in its own dialect:

| Offset | Postgres | SQLite |
| :--- | :--- | :--- |
| none | `NOW()` | `datetime('now')` |
| whole seconds | `NOW() - INTERVAL '5 seconds'` | `datetime('now', '-5 seconds')` |
| fractional | `NOW() - INTERVAL '0.5 seconds'` | `strftime('%Y-%m-%d %H:%M:%f', 'now', '-0.5 seconds')` |

SQLite needs the third row because `datetime()` formats its result to whole
seconds and would drop the fraction even though it accepts one in the modifier.
Both SQLite forms produce a string that orders correctly against a stored
timestamp, which is what the comparison relies on: SQLite compares them as text.

Timestamp columns are declared `TIMESTAMPTZ` so that on Postgres both sides of
such a comparison are timezone-consistent.

### Postgres notifications are a hint, not a log

`postgres.Notifier` turns row changes into callbacks via a trigger, `pg_notify`
and `LISTEN`. It is a latency optimisation, not a change log, and a subscriber
must be written accordingly:

* **The callback runs inline on the listener goroutine.** One goroutine owns the
  channel's connection, reads notifications one at a time and calls every
  subscriber in turn. A callback that blocks stalls delivery of every later
  notification on that table, for every subscriber, and must not call back into
  the notifier. Hand slow work to a goroutine or a queue.
* **Notifications can be missed, so re-read rather than trust the payload.**
  Postgres queues a notification only for sessions already listening and never
  replays it. The first `Subscribe` waits for the listener to register `LISTEN`
  (the trigger exists already: a step of the store installed it), so a row
  written after it returns is delivered;
  but rows written before that point — by another process, or by this one during
  startup — are not. A dropped connection opens the same window again while it is
  re-established; `TransportError` reports those. Treat a notification as "this
  table changed, go look", which is what `identity/membership`'s subscriber
  already does.

## Store Contract Notes

These rules are part of the store interfaces, not of any one backend. A custom
store implementation must honour them; the SQL stores under
`token/services/storage/db/sql/common` are the reference implementation.

### Existence checks distinguish "absent" from "unknown"

`WalletStoreService.IdentityExists` returns `(bool, error)`. A non-nil error
means the lookup itself failed and the answer is unknown — it must not be
reported as `false`, which would make a transient connectivity problem
indistinguishable from a genuine non-membership.

Callers that cannot carry an error (`Registry.ContainsIdentity`, which backs the
public `driver.Wallet.Contains`) log the error before collapsing it to `false`.

### Idempotent writes

Several writes are replayed during normal operation — a node restart, a retried
view, a second replica handling the same request — and must succeed rather than
report a conflict:

*   `WalletStore.StoreIdentity` and `TokenStore.StorePublicParams` insert with
    `ON CONFLICT DO NOTHING`. A read followed by a write is not sufficient on its
    own: two callers can both observe "not present" and then race the insert, so
    without the conflict clause one of them surfaces a raw constraint violation.
    `StorePublicParams` does still read first, but for a different reason — the
    read is what detects a stored row whose `raw` and `raw_hash` disagree, which
    the insert would otherwise turn into an opaque primary-key error.
*   `KeystoreStore.Put` is idempotent only for a byte-identical value. Storing a
    *different* value under an existing key is a genuine data-integrity conflict
    and must be returned as an error, never silently accepted or ignored.

### Spendable-flag reconciliation

`TokenStoreTransaction.SetSpendableBySupportedTokenFormats` reconciles every
token's `spendable` flag against the set of ledger formats the node supports:
tokens with a supported format become spendable, all others become
non-spendable. An empty format list therefore makes *nothing* spendable.

Implementations should only write rows whose flag actually has to change. The
call runs on every format reconciliation, so clearing the whole table before
re-marking the supported rows costs a full-table rewrite — and the attendant
MVCC bloat on PostgreSQL — however little has changed.

### Driver errors are classified by code, never by message text

A store that maps a backend failure onto a meaningful sentinel error — say
`ttxDBError` turning a foreign-key violation into
`driver.ErrTokenRequestDoesNotExist` — must decide from the code the driver
reports through its own typed error, never from the text of the message.
Message wording is not part of any driver's contract and has changed across both
PostgreSQL and SQLite releases, so a match on it breaks silently at the next
dependency bump.

`token/services/storage/db/sql/common/sqlerrors.go` is the single place that does
this classification. It matches drivers through the narrow interfaces they
already satisfy — `SQLState() string` for `*pgconn.PgError`, `Code() int` for
modernc.org/sqlite's `*sqlite.Error` — so this technology-agnostic layer takes no
driver dependency, and it unwraps, so wrapping an error on the way up preserves
the classification.

A driver that exposes neither accessor is deliberately left unclassified: every
predicate reports `false` rather than falling back to a message match. Each
caller's `false` branch is the conservative one — the original error is returned
unmapped, and a cached prepared statement is left in place — whereas guessing
from message text risks mapping an unrelated failure onto a specific error that
callers act on.

Only codes a real backend can actually return belong in the table. A code the
driver resolves for itself is not a defensive extra branch, it is a branch no
deployment can reach: `SQLITE_SCHEMA` is left out for exactly this reason, since
`modernc.org/sqlite` prepares through `sqlite3_prepare_v2` and SQLite
re-prepares the statement transparently instead of returning the code.

FSC's per-driver `ErrorMapper` (`driver.SQLErrorWrapper`) classifies by code the
same way, and stores already inject it to recognise
`driver.UniqueKeyViolation`. The foreign-key table in `sqlerrors.go` is local only
because FSC has no `ForeignKeyViolation` sentinel to map onto yet; when it gains
one, prefer the injected wrapper over a second table here.
