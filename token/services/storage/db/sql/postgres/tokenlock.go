/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	common2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/postgres"

	"log/slog"

	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	common5 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	q "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query"
	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/cond"
	"github.com/LFDT-Panurus/panurus/token/services/utils/types/transaction"
	"github.com/LFDT-Panurus/panurus/token/token"
)

const (
	// maxBindParameters is the number of positional parameters a single statement may carry
	// over the Postgres extended query protocol: the wire format counts them in an int16, so
	// 65535 is a protocol limit and not a server setting an operator can raise.
	maxBindParameters = 65535
	// lockBatchFixedParameters is how many parameters claimCandidates binds besides the
	// candidates themselves: the consumer tx id, the creation timestamp, and the three
	// spendability flags.
	lockBatchFixedParameters = 5
	// MaxLockBatchCandidates is the largest batch LockBatch accepts. Each candidate binds its
	// (tx_id, idx) pair, so the statement carries 2n+lockBatchFixedParameters parameters and
	// the protocol bound above caps n here.
	//
	// It is exported because it is a precondition on the caller, not an internal detail: a
	// caller that needs more tokens than this must claim them in several windows, which is
	// what the selector's own, far smaller, window cap does (sherdlock.maxBatchWindow). A
	// batch over the bound is refused with a clear error rather than passed to the driver,
	// where it surfaces as an opaque protocol failure - and, on the selector's store-error
	// path, as a refetch that rebuilds the same oversized window and burns the retry budget.
	MaxLockBatchCandidates = (maxBindParameters - lockBatchFixedParameters) / 2
)

// tokenLockStore implements the token lock storage for Postgres.
type tokenLockStore struct {
	*common5.TokenLockStore

	writeDB  *sql.DB
	ci       common3.CondInterpreter
	lockID   int64
	strategy string

	// roundTrips counts every Lock and LockBatch call - each now issues exactly one query
	// under every strategy, so this is also the exact DB round-trip count, and is expected to
	// come out equal across strategies for a given workload: batching, not strategy choice, is
	// what saves round trips. uniqueViolations counts only Lock calls whose ErrTokenAlreadyLocked
	// came from a real server-side unique-constraint violation - possible solely via Lock under
	// LockStrategyInsert (LockBatch never issues a plain INSERT, and LockStrategyOnConflict/
	// LockStrategySkipLocked translate a lost race into a clean zero-row result instead), so it
	// is the real, hard count of the server-side errors that caused the stress log storm. Exists so
	// a benchmark can report both with real numbers rather than inferring them from conflict rate,
	// which does not move across strategies: see RoundTrips and UniqueViolations.
	roundTrips       atomic.Int64
	uniqueViolations atomic.Int64

	// cleanupLeaderFactory is bound at construction to an id derived from the fully-qualified
	// table name (not the prefix alone, which is not unique per TMS - see review discussion on
	// #1982), so it is unique per TMS - distinct from lockID (schema-creation
	// lock) and from other TMSes' cleanup locks on the same node. A single global constant here
	// was a real bug: it caused every TMS on a node to compete for the
	// exact same advisory lock, so only one TMS across the whole fleet
	// ever won cleanup on any tick. See #1798.
	cleanupLeaderFactory func(context.Context, common5.WriteDB) (driver.CleanupLeadership, bool, error)
}

// GetSchema overrides the base GetSchema to prefix with advisory lock
func (s *tokenLockStore) GetSchema() string {
	baseSchema := s.TokenLockStore.GetSchema()

	return prefixSchemaWithLock(baseSchema, s.lockID)
}

// CreateSchema overrides the base CreateSchema to ensure GetSchema is called on the correct receiver
func (s *tokenLockStore) CreateSchema() error {
	return common.InitSchema(s.writeDB, s.GetSchema())
}

// NewTokenLockStore returns the Postgres token lock store for the given RWDB and table names,
// using the default (insert) lock strategy. The store also has a LockBatch method, returning a
// driver.BatchLockOutcome, which the selector discovers by type assertion.
func NewTokenLockStore(dbs *common2.RWDB, tableNames common5.TableNames) (driver.TokenLockStore, error) {
	return newTokenLockStore(dbs, tableNames)
}

// newTokenLockStore is NewTokenLockStore returning the concrete store.
func newTokenLockStore(dbs *common2.RWDB, tableNames common5.TableNames) (*tokenLockStore, error) {
	return newTokenLockStoreWithStrategy(dbs, tableNames, common5.LockStrategyInsert)
}

// newTokenLockStoreWithStrategy is like newTokenLockStore, but lets the caller select the
// lock-acquisition strategy (see common5.ConfigKeyLockStrategy). strategy is validated by
// common5.LoadStorageConfig before it reaches here; an empty string is treated as the
// default insert strategy.
func newTokenLockStoreWithStrategy(dbs *common2.RWDB, tableNames common5.TableNames, strategy string) (*tokenLockStore, error) {
	if strategy == "" {
		strategy = common5.LockStrategyInsert
	}
	ci := NewConditionInterpreter()
	tldb, err := common5.NewTokenLockStore(dbs.ReadDB, dbs.WriteDB, tableNames, ci, &fscPostgres.ErrorMapper{}, common5.QueryTimeout(dbs.QueryTimeout))
	if err != nil {
		return nil, err
	}

	return &tokenLockStore{
		TokenLockStore:       tldb,
		writeDB:              dbs.WriteDB,
		ci:                   ci,
		lockID:               createTableLockID(tableNames.TokenLocks),
		cleanupLeaderFactory: NewCleanupLeaderFactoryForID(tokenLockCleanupLockID(tableNames)),
		strategy:             strategy,
	}, nil
}

// Lock locks the token for consumerTxID, using the configured strategy. The default
// (LockStrategyInsert) delegates unchanged to the embedded store: an INSERT that surfaces
// a lost race as a unique-constraint violation. LockStrategyOnConflict and
// LockStrategySkipLocked both use INSERT ... ON CONFLICT DO NOTHING RETURNING instead: a
// lost race is a normal zero-row result, not a server-side error. Note this overrides Lock,
// not LockAt: the embedded TokenLockStore.Lock calls LockAt on itself, not on this type (Go
// has no virtual dispatch), so overriding LockAt here would never be reached from callers
// that go through Lock.
func (db *tokenLockStore) Lock(ctx context.Context, tokenID *token.ID, consumerTxID transaction.ID, walletID string) error {
	db.roundTrips.Add(1)
	if db.strategy == common5.LockStrategyInsert {
		err := db.TokenLockStore.Lock(ctx, tokenID, consumerTxID, walletID)
		if errors.Is(err, driver.ErrTokenAlreadyLocked) {
			db.uniqueViolations.Add(1)
		}

		return err
	}

	outcome, err := db.tryInsertOnConflict(ctx, []*token.ID{tokenID}, consumerTxID, time.Now().UTC())
	if err != nil {
		return err
	}
	if len(outcome.Won) == 0 {
		// A claim this token is not in the winners of is either a lost race or a candidate
		// that is no longer spendable, and for a single token the two are worth telling
		// apart: a caller must retry the first and drop the second. claimCandidates
		// classifies them in the claim statement itself, so this costs no extra read and -
		// unlike a follow-up probe - reports the state the claim actually saw rather than a
		// later one.
		if len(outcome.Stale) > 0 {
			return errors.Wrapf(driver.ErrTokenNotSpendable, "token %s is no longer spendable", tokenID)
		}

		return errors.Wrapf(driver.ErrTokenAlreadyLocked, "token %s is already locked", tokenID)
	}

	return nil
}

// RoundTrips returns the number of Lock and LockBatch calls issued against this store
// instance since construction. Instrumentation only, for benchmarking Phase 6's lock
// strategies; not part of the driver.TokenLockStore contract.
func (db *tokenLockStore) RoundTrips() int64 {
	return db.roundTrips.Load()
}

// UniqueViolations returns the number of Lock calls that observed a real server-side
// unique-constraint violation, as opposed to a clean zero-row result - only possible under
// LockStrategyInsert. Instrumentation only, for benchmarking Phase 6's lock strategies; not
// part of the driver.TokenLockStore contract.
func (db *tokenLockStore) UniqueViolations() int64 {
	return db.uniqueViolations.Load()
}

// LockBatch attempts to lock, in a single round trip, every token in tokenIDs on behalf of
// consumerTxID, and reports per candidate how the claim resolved: the tokens it won, and
// those it refused because they are no longer spendable (driver.BatchLockOutcome). It never
// claims a token outside tokenIDs, so callers remain responsible for supplying only
// candidates that are already known to be spendable: LockBatch itself applies no
// eligibility predicate beyond "not already locked". At most MaxLockBatchCandidates may be
// claimed per call, since the claim is one statement and the wire protocol bounds how many
// parameters one carries; a longer batch is refused outright, with nothing locked. Under LockStrategySkipLocked the claim uses FOR UPDATE SKIP LOCKED on
// the underlying Tokens rows, so a caller walks past rows a concurrent claimant is already
// processing instead of colliding with them; under LockStrategyOnConflict and
// LockStrategyInsert it issues the same multi-row INSERT ... ON CONFLICT DO NOTHING as
// tryInsertOnConflict's single-token callers, for the whole window in one round trip -
// only the plain LockStrategyInsert single-token Lock path (which must surface a lost race
// as a unique-constraint violation, not a zero-row result) does not go through this.
func (db *tokenLockStore) LockBatch(ctx context.Context, tokenIDs []*token.ID, consumerTxID transaction.ID, _ string) (driver.BatchLockOutcome, error) {
	if len(tokenIDs) == 0 {
		return driver.BatchLockOutcome{}, nil
	}
	if len(tokenIDs) > MaxLockBatchCandidates {
		// Refused before anything is bound, so no lock row is written: the whole batch is the
		// caller's to re-window. Reporting it as an error of its own, rather than letting the
		// driver fail on the parameter count, is what tells the caller what to do about it -
		// see MaxLockBatchCandidates.
		return driver.BatchLockOutcome{}, errors.Errorf(
			"batch of %d candidates exceeds the maximum of %d claimable in one statement, claim it in several windows",
			len(tokenIDs), MaxLockBatchCandidates,
		)
	}
	db.roundTrips.Add(1)
	createdAt := time.Now().UTC()
	if db.strategy != common5.LockStrategySkipLocked {
		return db.tryInsertOnConflict(ctx, tokenIDs, consumerTxID, createdAt)
	}

	return db.tryLockSkipLocked(ctx, tokenIDs, consumerTxID, createdAt)
}

// tryInsertOnConflict claims a batch of specific (tx_id, idx) candidates using
// INSERT ... ON CONFLICT DO NOTHING RETURNING, and returns those it actually won. Like
// tryLockSkipLocked it joins the candidates against the Tokens table and claims only the
// rows that are still spendable, so a candidate that was spent since the caller read it is
// never locked and so never returned to a consumer that could not load it (see
// common5.TokenLockStore.LockAt and #2395).
func (db *tokenLockStore) tryInsertOnConflict(ctx context.Context, tokenIDs []*token.ID, consumerTxID transaction.ID, createdAt time.Time) (driver.BatchLockOutcome, error) {
	return db.claimCandidates(ctx, tokenIDs, consumerTxID, createdAt, false)
}

// tryLockSkipLocked claims a covering window of candidate tokens in one statement: it joins
// the caller-supplied (tx_id, idx) pairs against the Tokens table under
// FOR UPDATE SKIP LOCKED, so a claimant skips past rows a concurrent claimant is already
// working on instead of blocking on or colliding with them, then inserts a lock row per
// surviving candidate with ON CONFLICT DO NOTHING as a correctness backstop (e.g. a
// mixed-strategy rolling deploy). It never touches a (tx_id, idx) pair outside tokenIDs.
func (db *tokenLockStore) tryLockSkipLocked(ctx context.Context, tokenIDs []*token.ID, consumerTxID transaction.ID, createdAt time.Time) (driver.BatchLockOutcome, error) {
	return db.claimCandidates(ctx, tokenIDs, consumerTxID, createdAt, true)
}

// claimCandidates is the shared body of tryInsertOnConflict and tryLockSkipLocked: it joins
// the caller-supplied (tx_id, idx) pairs against the Tokens table, keeps only the rows that
// are still spendable, inserts a lock row per survivor with ON CONFLICT DO NOTHING, and
// reports back how each candidate resolved - won, or refused as no longer spendable, with
// "lost a race to another claimant" the remainder (driver.BatchLockOutcome). skipLocked
// additionally takes FOR UPDATE SKIP LOCKED on the joined Tokens rows, so a claimant walks
// past rows a concurrent claimant is already processing instead of blocking on or colliding
// with them. It never touches a (tx_id, idx) pair outside tokenIDs.
//
// The lock rows are inserted in (tx_id, idx) order, whatever order the caller listed the
// candidates in. Inserting a key another transaction has inserted but not yet committed waits
// for that transaction, and two claims that insert overlapping keys in different orders wait
// for each other: a deadlock, which Postgres only notices after deadlock_timeout (1 s by
// default), so a deadlocked claim costs a second and the selector then retries it. Without the
// ORDER BY the insert order is the order the claim's source yields rows, which is the
// planner's choice: the caller's list under a nested loop, the table under a hash join, and
// the plan flips with the table's size and the window's length. The candidates are shuffled
// within equal-amount runs on purpose (see bucketedIterator), so concurrent claimants do list
// overlapping windows in different orders. A fixed insert order makes every claim take the
// shared keys in the same sequence, so there is no cycle to detect. Under skipLocked the claim
// walks past rows another claimant holds instead of waiting for them, and the overlapping-claims
// test (TestTokenLockStore_LockBatch_OverlappingClaimsDoNotDeadlock) does not deadlock there
// with or without this ordering; it is applied to every strategy because it costs a sort of at
// most MaxLockBatchCandidates rows and keeps the three strategies' behaviour the same.
//
// Classifying costs no extra round trip: all three verdicts are read off one statement. The
// spendability verdict comes from its own CTE rather than from the claim's source, because
// under skipLocked those are not the same question - a row SKIP LOCKED walks past is a row
// another claimant holds, which is a lost race and not a stale candidate, and taking "absent
// from the claim source" to mean "not spendable" would report it as the latter. Both CTEs
// read the one statement snapshot, so the unlocked scan answers spendability for exactly the
// rows the locked one considered. See #2395.
func (db *tokenLockStore) claimCandidates(ctx context.Context, tokenIDs []*token.ID, consumerTxID transaction.ID, createdAt time.Time, skipLocked bool) (driver.BatchLockOutcome, error) {
	args := make([]any, 0, len(tokenIDs)*2+5)
	values := make([]string, 0, len(tokenIDs))
	for _, id := range tokenIDs {
		values = append(values, fmt.Sprintf("($%d, $%d::bigint)", len(args)+1, len(args)+2))
		args = append(args, id.TxId, id.Index)
	}
	consumerTxIDPlaceholder := fmt.Sprintf("$%d", len(args)+1)
	args = append(args, consumerTxID)
	createdAtPlaceholder := fmt.Sprintf("$%d", len(args)+1)
	args = append(args, createdAt)
	// The spendability flags are bound, not formatted in, like everywhere else. Each one
	// is appended to args exactly once even though, under skipLocked, the predicate text
	// that references it ends up in the query twice (see spendableCTE below): a Postgres
	// $N placeholder may be referenced any number of times in a statement and still
	// consumes a single positional argument, so the reuse must not be mirrored by a
	// second append - that would shift every later placeholder's number.
	notDeletedPlaceholder := fmt.Sprintf("$%d", len(args)+1)
	args = append(args, false)
	spendablePlaceholder := fmt.Sprintf("$%d", len(args)+1)
	args = append(args, true)
	ownedPlaceholder := fmt.Sprintf("$%d", len(args)+1)
	args = append(args, true)

	// spendable is the eligibility predicate on its own, with no row lock, and is what the
	// returned classification reads. Without skipLocked it is also the claim's source, since
	// there is then nothing else for eligibility to depend on.
	spendableCTE := "SELECT t.tx_id, t.idx FROM " + db.Table.Tokens + " t " +
		"JOIN candidates c ON c.tx_id = t.tx_id AND c.idx = t.idx " +
		"WHERE t.is_deleted = " + notDeletedPlaceholder +
		" AND t.spendable = " + spendablePlaceholder +
		" AND t.owner = " + ownedPlaceholder
	claimSource := "spendable"
	eligibleCTE := ""
	if skipLocked {
		// Same predicate, plus the row lock: this, not spendable, is what may actually be
		// claimed, so it is the insert's source while spendable stays the classifier.
		// Reusing the spendableCTE text puts its three flag placeholders in the query a
		// second time on purpose, and keeping them literally the same placeholders - rather
		// than binding a second copy of the flags - is what makes the two CTEs provably the
		// same predicate.
		eligibleCTE = "eligible AS (" + spendableCTE + " FOR UPDATE OF t SKIP LOCKED), "
		claimSource = "eligible"
	}

	// #nosec G202 -- db.Table.Tokens/TokenLocks are trusted table names derived from
	// this process's own config at construction time, never from request input; the
	// only per-request values (tokenIDs, consumerTxID, createdAt, the spendability
	// flags) are passed as placeholders in args, never concatenated into the query text.
	query := "WITH candidates(tx_id, idx) AS (VALUES " + strings.Join(values, ", ") + "), " +
		"spendable AS (" + spendableCTE + "), " +
		eligibleCTE +
		"claimed AS (" +
		"INSERT INTO " + db.Table.TokenLocks + " (consumer_tx_id, tx_id, idx, created_at) " +
		"SELECT " + consumerTxIDPlaceholder + ", tx_id, idx, " + createdAtPlaceholder + " FROM " + claimSource + " ORDER BY tx_id, idx " +
		"ON CONFLICT (tx_id, idx) DO NOTHING " +
		"RETURNING tx_id, idx" +
		") " +
		"SELECT c.tx_id, c.idx, (cl.tx_id IS NOT NULL) AS won, (s.tx_id IS NOT NULL) AS still_spendable " +
		"FROM candidates c " +
		"LEFT JOIN claimed cl ON cl.tx_id = c.tx_id AND cl.idx = c.idx " +
		"LEFT JOIN spendable s ON s.tx_id = c.tx_id AND s.idx = c.idx"
	db.Logger.Debug(query, args)

	ctx, cancel := db.Timeout.Context(ctx)
	defer cancel()
	rows, err := db.writeDB.QueryContext(ctx, query, args...)
	if err != nil {
		return driver.BatchLockOutcome{}, err
	}
	defer func() { _ = rows.Close() }()

	// outcome is returned even when the read below fails part-way. The claim is a single
	// statement that has already committed by the time the first row is read, so every row
	// read before the failure is an authoritative verdict on a lock this consumer tx now
	// holds, and the only way the caller can put those locks to use (or know to account for
	// them) is to be handed them. Dropping them instead would leave them held, unusable and
	// unreported, until the lease-expiry sweep. See #2395.
	var outcome driver.BatchLockOutcome
	for rows.Next() {
		var (
			id             token.ID
			won            bool
			stillSpendable bool
		)
		if err := rows.Scan(&id.TxId, &id.Index, &won, &stillSpendable); err != nil {
			return outcome, err
		}
		switch {
		case won:
			outcome.Won = append(outcome.Won, &id)
		case !stillSpendable:
			// Spent, marked non-spendable, not owned here, or gone from the Tokens table
			// altogether: in every case the candidate itself is stale, and no amount of
			// waiting brings it back.
			outcome.Stale = append(outcome.Stale, &id)
		}
		// Spendable but unwon: another claimant holds the lock row, or holds the row lock
		// under skipLocked. Left out of both sets, which is how the caller reads a lost race.
	}
	if err := rows.Err(); err != nil {
		return outcome, err
	}

	return outcome, nil
}

// AcquireCleanupLeadership attempts to acquire a Postgres advisory lock so
// only one replica runs Cleanup per tick for this TMS; others skip the tick
// and release no held resources, so contention is limited to the acquire
// attempt itself. The lock id and factory are fixed at construction. Note
// the winner holds a dedicated connection off writeDB for the tick's
// duration (see NewAdvisoryLock). This lock, the recovery lock and the
// keystore-cleanup lock are all now derived per TMS rather than shared
// node-wide, and FSC keys connection pools by data source alone, so TMSes
// sharing one database share one *sql.DB. A node running N such TMSes can
// therefore have up to 3N connections pinned by lock holders at once, before
// counting the further connections winners need for their own work (e.g.
// recovery's ClaimPendingTransactions). Size writeDB's maxOpenConns against
// that floor, not a single spare connection. See #1798.
func (db *tokenLockStore) AcquireCleanupLeadership(ctx context.Context) (driver.CleanupLeadership, bool, error) {
	// The deadline bounds acquiring the leadership only: the connection it returns outlives ctx.
	ctx, cancel := db.Timeout.Context(ctx)
	defer cancel()

	return db.cleanupLeaderFactory(ctx, db.writeDB)
}

// Cleanup removes stale token locks that have expired. The deletion itself is the
// backend-independent one implemented by the embedded store; Postgres only adds the
// logging of the rows that are about to go.
func (db *tokenLockStore) Cleanup(ctx context.Context, leaseExpiry time.Duration) error {
	if err := db.logStaleLocks(ctx, leaseExpiry); err != nil {
		db.Logger.Warnf("Could not log stale locks: %v", err)
	}

	return db.TokenLockStore.Cleanup(ctx, leaseExpiry)
}

// logStaleLocks logs the token locks that are about to be deleted.
// NOW() returns timestamptz; created_at is also TIMESTAMPTZ, so both sides of
// the age comparison are timezone-consistent.
func (db *tokenLockStore) logStaleLocks(ctx context.Context, leaseExpiry time.Duration) error {
	if !db.Logger.IsEnabledFor(slog.LevelInfo) {
		return nil
	}
	tokenLocks, tokenRequests := q.Table(db.Table.TokenLocks), q.Table(db.Table.Requests)

	query, args := q.Select().
		Fields(
			tokenLocks.Field("consumer_tx_id"), tokenLocks.Field("tx_id"), tokenLocks.Field("idx"),
			tokenRequests.Field("status"), tokenLocks.Field("created_at"), common3.FieldName("NOW() AS now"),
		).
		From(tokenLocks.Join(tokenRequests, cond.Cmp(tokenLocks.Field("consumer_tx_id"), "=", tokenRequests.Field("tx_id")))).
		Where(common5.IsExpiredToken(tokenRequests, tokenLocks, leaseExpiry)).Format(db.ci)
	db.Logger.Debug(query, args)

	ctx, cancel := db.Timeout.Context(ctx)
	defer cancel()
	rows, err := db.ReadDB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}

	it := common.NewIterator(rows, func(entry *lockEntry) error {
		entry.LeaseExpiry = leaseExpiry

		return rows.Scan(&entry.ConsumerTxID, &entry.TokenID.TxId, &entry.TokenID.Index, &entry.Status, &entry.CreatedAt, &entry.Now)
	})
	lockEntries, err := iterators.ReadAllValues(it)
	if err != nil {
		return err
	}

	db.Logger.Debugf("Found following entries ready for deletion: [%v]", lockEntries)

	return nil
}

type lockEntry struct {
	ConsumerTxID string
	TokenID      token.ID
	Status       *driver.TxStatus
	CreatedAt    time.Time
	Now          time.Time
	LeaseExpiry  time.Duration
}

func (e lockEntry) Expired() bool {
	return e.CreatedAt.Add(e.LeaseExpiry).Before(e.Now)
}

func (e lockEntry) String() string {
	if expired := e.Expired(); e.Status == nil && expired {
		return fmt.Sprintf("Expired lock created at [%v] for token [%s] consumed by [%s]", e.CreatedAt, e.TokenID, e.ConsumerTxID)
	} else if e.Status != nil && *e.Status == driver.Deleted && !expired {
		return fmt.Sprintf("Lock created at [%v] of spent token [%s] consumed by [%s]", e.CreatedAt, e.TokenID, e.ConsumerTxID)
	} else {
		return fmt.Sprintf("Invalid token lock state: [%s] created at [%v], expired [%v], status: [%v]", e.TokenID, e.CreatedAt, expired, e.Status)
	}
}
