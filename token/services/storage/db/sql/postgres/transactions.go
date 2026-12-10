/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	scommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"

	tokensdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	q "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query"
	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/cond"
)

// auditTransactionStore wraps common.TransactionStore to add advisory lock to schema creation
type auditTransactionStore struct {
	*sqlcommon.TransactionStore
	writeDB *sql.DB
	lockID  int64
	claims  *recoveryClaimStore
	// skipCreateTable is the persistence config's SkipCreateTable flag.
	skipCreateTable bool
	// externalSchema is true when the DDL is managed outside Panurus; the auditor locker then
	// runs no DDL and checks no version for its lease table either.
	externalSchema bool
	// tablePrefix and migrateOptions are the table prefix and the migration options of the
	// persistence, which the auditor locker migrates its lease table with.
	tablePrefix    string
	migrateOptions []migrate.Option
}

// The auditor distributed locker (token/services/storage/auditdb/locker) finds these methods of
// the audit store by type assertion, through its WriteDBProvider, SkipCreateTableProvider,
// QueryTimeoutProvider, MigrationProvider and ExternalSchemaProvider interfaces. The assertion
// keeps a signature drift from silently disabling the postgres locker backend.
var _ interface {
	WriteDB() *sql.DB
	SkipCreateTable() bool
	QueryTimeout() time.Duration
	TablePrefix() string
	MigrateOptions() []migrate.Option
	ExternalSchema() bool
} = (*auditTransactionStore)(nil)

// TablePrefix returns the table prefix of the persistence this store was built from. It names the
// versions table, so the auditor distributed locker versions its lease table in the same one.
func (s *auditTransactionStore) TablePrefix() string { return s.tablePrefix }

// MigrateOptions returns the migration options of the persistence this store was built from,
// without the one that skipCreateTable adds.
func (s *auditTransactionStore) MigrateOptions() []migrate.Option { return s.migrateOptions }

// ExternalSchema reports whether the DDL is managed outside Panurus. The auditor distributed
// locker reads it so its lease table follows the same rule.
func (s *auditTransactionStore) ExternalSchema() bool { return s.externalSchema }

// WriteDB returns the underlying write *sql.DB.
// Used by the auditor distributed locker to share the connection pool.
func (s *auditTransactionStore) WriteDB() *sql.DB { return s.writeDB }

// QueryTimeout returns the queryTimeout of the persistence this store was built from; zero means
// none. The auditor distributed locker reads it so its statements follow the same bound.
func (s *auditTransactionStore) QueryTimeout() time.Duration { return time.Duration(s.claims.timeout) }

// SkipCreateTable reports whether the persistence config this store was built
// from disables schema creation. The auditor distributed locker reads it so its
// lease table follows the same rule.
func (s *auditTransactionStore) SkipCreateTable() bool { return s.skipCreateTable }

// GetSchema overrides the base GetSchema to prefix with advisory lock
func (s *auditTransactionStore) GetSchema() string {
	baseSchema := s.TransactionStore.GetSchema()

	return prefixSchemaWithLock(baseSchema, s.lockID)
}

// CreateSchema overrides the base CreateSchema to ensure GetSchema is called on the correct receiver
func (s *auditTransactionStore) CreateSchema() error {
	return common.InitSchema(s.writeDB, s.GetSchema())
}

// AcquireLeadership overrides the base no-op to take a real PostgreSQL advisory
// lock for lockID, independent of the recovery lock bound at construction.
func (s *auditTransactionStore) AcquireLeadership(ctx context.Context, lockID int64) (tokensdriver.RecoveryLeadership, bool, error) {
	ctx, cancel := s.claims.timeout.Context(ctx)
	defer cancel()

	return acquireLeadership(ctx, s.writeDB, lockID)
}

// transactionStore extends the common TransactionStore with PostgreSQL-specific atomic claim operations.
type transactionStore struct {
	*sqlcommon.TransactionStore
	writeDB *sql.DB
	lockID  int64
	claims  *recoveryClaimStore
	// notifier is the notifier of the Requests table; its trigger is installed by the last step.
	notifier *TransactionNotifier
}

// Steps returns the schema steps of the store: those of the base store, then the one that installs
// the notification trigger of the Requests table.
func (s *transactionStore) Steps() []migrate.Step {
	steps := s.TransactionStore.Steps()
	if s.notifier == nil {
		return steps
	}

	return append(steps, s.notifier.schemaStep(len(steps)+1))
}

// recoveryClaimStore holds the PostgreSQL-specific recovery claim operations shared by the
// owner and audit transaction stores. Both stores keep their claim state in the same
// columns of their own requests table, so the SQL is identical and only the table differs.
//
// It is a named field rather than an embedded one on purpose: sqlcommon.TransactionStore
// already provides ClaimPendingTransactions and ReleaseRecoveryClaim, and embedding both at
// the same depth would make those selectors ambiguous. Go then drops them from the method
// set and the store silently stops satisfying driver.TransactionStore. Explicit forwarding
// keeps the override visible at the call site.
//
// Every statement here is a write, so the store only keeps the write pool.
type recoveryClaimStore struct {
	writeDB *sql.DB
	tables  sqlcommon.TableNames
	// timeout bounds each statement; zero adds no deadline.
	timeout sqlcommon.QueryTimeout
}

func newRecoveryClaimStore(dbs *scommon.RWDB, tableNames sqlcommon.TableNames) *recoveryClaimStore {
	return &recoveryClaimStore{
		writeDB: dbs.WriteDB,
		tables:  tableNames,
		timeout: sqlcommon.QueryTimeout(dbs.QueryTimeout),
	}
}

// ClaimPendingTransactions atomically claims a batch of pending transactions.
func (db *transactionStore) ClaimPendingTransactions(ctx context.Context, params tokensdriver.RecoveryClaimParams) ([]*tokensdriver.RecoveryClaim, error) {
	return db.claims.claimPending(ctx, params)
}

// ReleaseRecoveryClaim releases the recovery claim on a transaction.
func (db *transactionStore) ReleaseRecoveryClaim(ctx context.Context, txID string, owner string, message string) error {
	return db.claims.releaseClaim(ctx, txID, owner, message)
}

// CleanupExpiredClaims removes expired recovery claims. Returns the number of claims cleaned up.
func (db *transactionStore) CleanupExpiredClaims(ctx context.Context) (int, error) {
	return db.claims.cleanupExpired(ctx)
}

// ClaimPendingTransactions atomically claims a batch of pending audit transactions.
//
// Without this override the store inherits the permissive SELECT from
// sqlcommon.TransactionStore, which persists no claim at all: every replica selects the
// same pending rows on every sweep and processes all of them. The owner path has had the
// atomic claim since it was introduced; audit was simply never given it.
func (s *auditTransactionStore) ClaimPendingTransactions(ctx context.Context, params tokensdriver.RecoveryClaimParams) ([]*tokensdriver.RecoveryClaim, error) {
	return s.claims.claimPending(ctx, params)
}

// ReleaseRecoveryClaim releases the recovery claim on an audit transaction.
// The inherited implementation is a no-op, which would leave the claim set until its lease
// expired even after the sweep finished with the row.
//
// Deliberately drops the caller's message instead of forwarding it to status_message.
// recoverTransaction (recovery/manager.go) always releases with a claim-bookkeeping message
// ("recovered successfully", "recovery failed: %v"), not the tx's actual audit-trail reason:
// applyFinalityLogic (ttx/finality/recovery.go) already writes that reason via SetStatus
// *before* this release runs whenever a row's status genuinely changes, and returns nil
// without touching status for a still-Pending tx (Busy/Unknown), a case recoverTransaction
// cannot tell apart from success. Forwarding message here would overwrite a real ledger
// rejection reason with "recovered successfully", and would do so on every still-pending row
// on every sweep, exactly what an audit trail must not do. The owner path keeps forwarding
// the bookkeeping message; that behavior predates this PR and is unchanged here.
func (s *auditTransactionStore) ReleaseRecoveryClaim(ctx context.Context, txID string, owner string, _ string) error {
	return s.claims.releaseClaim(ctx, txID, owner, "")
}

// GetSchema overrides the base GetSchema to prefix with advisory lock
func (s *transactionStore) GetSchema() string {
	baseSchema := s.TransactionStore.GetSchema()

	return prefixSchemaWithLock(baseSchema, s.lockID)
}

// CreateSchema overrides the base CreateSchema to ensure GetSchema is called on the correct receiver
func (s *transactionStore) CreateSchema() error {
	return common.InitSchema(s.writeDB, s.GetSchema())
}

// AcquireLeadership overrides the base no-op to take a real PostgreSQL advisory
// lock for lockID, independent of the recovery lock bound at construction.
func (s *transactionStore) AcquireLeadership(ctx context.Context, lockID int64) (tokensdriver.RecoveryLeadership, bool, error) {
	ctx, cancel := s.claims.timeout.Context(ctx)
	defer cancel()

	return acquireLeadership(ctx, s.writeDB, lockID)
}

// newTransactionStoreWithNotifier creates a new transactionStore with the provided notifier and recovery support.
func newTransactionStoreWithNotifier(dbs *scommon.RWDB, tableNames sqlcommon.TableNames, notifier *TransactionNotifier) (*transactionStore, error) {
	// Derive the recovery lock id from the fully qualified requests table name, which already
	// carries the network, channel and namespace that tell one TMS from another. Deriving it from
	// the table prefix would not be enough: several TMSes normally share one persistence
	// configuration and are distinguished only by those params, so they would all land on the same
	// id and every TMS but one would skip its sweep. See #1798 for the same bug on the token locks.
	recoveryLeaderFactory := NewAdvisoryLockFactoryForID(recoveryLockID(tableNames))

	commonStore, err := sqlcommon.NewTransactionStoreWithNotifierAndRecovery(
		dbs.ReadDB,
		dbs.WriteDB,
		tableNames,
		NewConditionInterpreter(),
		NewPaginationInterpreter(),
		notifier,
		recoveryLeaderFactory,
		sqlcommon.QueryTimeout(dbs.QueryTimeout),
	)
	if err != nil {
		return nil, err
	}

	return &transactionStore{
		TransactionStore: commonStore,
		writeDB:          dbs.WriteDB,
		lockID:           createTableLockID("transactions"),
		claims:           newRecoveryClaimStore(dbs, tableNames),
		notifier:         notifier,
	}, nil
}

// newAuditTransactionStore creates a new auditTransactionStore.
func newAuditTransactionStore(dbs *scommon.RWDB, tableNames sqlcommon.TableNames) (*auditTransactionStore, error) {
	// Wire the same PostgreSQL advisory-lock leadership the owner store gets from
	// newTransactionStoreWithNotifier, rather than going through
	// sqlcommon.NewAuditTransactionStore, which leaves recoveryLeaderFactory nil.
	// Without a real factory, AcquireRecoveryLeadership falls back to a no-op that
	// always "wins" (see TransactionStore.AcquireRecoveryLeadership), so every
	// replica sharing this database runs the audit store's recovery and checks
	// sweeps in full instead of just one of them, multiplying ledger traffic and
	// letting a slower replica's ResolveFindingsNotSeenSince race a faster one's. The lock id is
	// derived the same way newTransactionStoreWithNotifier derives the owner store's, from this
	// store's own requests table name, so the two stores never collide on the same lock.
	recoveryLeaderFactory := NewAdvisoryLockFactoryForID(recoveryLockID(tableNames))

	baseStore, err := sqlcommon.NewTransactionStoreWithNotifierAndRecovery(
		dbs.ReadDB,
		dbs.WriteDB,
		tableNames,
		NewConditionInterpreter(),
		NewPaginationInterpreter(),
		nil,
		recoveryLeaderFactory,
		sqlcommon.QueryTimeout(dbs.QueryTimeout),
	)
	if err != nil {
		return nil, err
	}

	return &auditTransactionStore{
		TransactionStore: baseStore,
		writeDB:          dbs.WriteDB,
		lockID:           createTableLockID("audittx"),
		claims:           newRecoveryClaimStore(dbs, tableNames),
	}, nil
}

// claimPending atomically claims a batch of pending transactions using PostgreSQL's UPDATE...RETURNING.
// This ensures only one recovery instance can claim a specific transaction.
// All state we need lives on the requests table (tx_id PK + stored_at + status
// + recovery_claim_* lease columns); the transactions table is no longer
// touched. RETURNING tx_id, stored_at directly from the UPDATE removes the
// outer join the previous CTE used to recover the timestamp.
func (db *recoveryClaimStore) claimPending(ctx context.Context, params tokensdriver.RecoveryClaimParams) ([]*tokensdriver.RecoveryClaim, error) {
	logger.Debugf("Claiming pending transactions: owner=%s, olderThan=%s, limit=%d, lease=%s",
		params.Owner, params.OlderThan, params.Limit, params.LeaseDuration)

	// Single-table atomic claim:
	// 1. Find pending rows older than olderThan whose claim slot is free or
	//    already owned by us (FOR UPDATE SKIP LOCKED to avoid blocking peers).
	// 2. UPDATE sets the claim and RETURNINGs the columns the recovery loop
	//    consumes. ORDER BY is applied in the inner SELECT; the outer ordering
	//    is dropped because RETURNING from UPDATE does not preserve order
	//    deterministically anyway, and the recovery loop does not depend on it.
	// #nosec G201
	query := fmt.Sprintf(`
		UPDATE %s
		SET
			recovery_claimed_by = $1,
			recovery_claim_expires_at = NOW() + $2::INTERVAL
		WHERE tx_id IN (
			SELECT tx_id
			FROM %s
			WHERE status = $3
			  AND stored_at < $4
			  AND (
				  recovery_claimed_by IS NULL
				  OR recovery_claim_expires_at < NOW()
				  OR recovery_claimed_by = $1
			  )
			ORDER BY stored_at ASC
			LIMIT $5
			FOR UPDATE SKIP LOCKED
		)
		RETURNING tx_id, stored_at`,
		db.tables.Requests,
		db.tables.Requests,
	)

	// Convert lease duration to PostgreSQL interval format. Milliseconds, not seconds:
	// truncating a sub-second lease to "0 seconds" claims a row that is already expired.
	leaseInterval := fmt.Sprintf("%d milliseconds", params.LeaseDuration.Milliseconds())

	args := []any{
		params.Owner,
		leaseInterval,
		tokensdriver.Pending,
		params.OlderThan,
		params.Limit,
	}

	logger.Debug(query, args)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	// Write pool: a read-only replica rejects both the UPDATE and its FOR UPDATE (#2563).
	rows, err := db.writeDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to claim pending transactions")
	}

	// Parse results
	results := common.NewIterator(rows, func(r *tokensdriver.RecoveryClaim) error {
		return rows.Scan(&r.TxID, &r.StoredAt)
	})

	claimed, err := iterators.ReadAllPointers(results)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read claimed transactions")
	}

	logger.Debugf("Claimed %d pending transactions for owner %s", len(claimed), params.Owner)

	return claimed, nil
}

// releaseClaim releases the recovery claim on a transaction.
// This clears the claim metadata and optionally updates the status message.
func (db *recoveryClaimStore) releaseClaim(ctx context.Context, txID string, owner string, message string) error {
	logger.Debugf("Releasing recovery claim: txID=%s, owner=%s, message=%s", txID, owner, message)

	// Build the release query using query builder
	// Only release if the transaction is owned by the specified owner (safety check)
	var query string
	var args []any

	if message != "" {
		query, args = q.Update(db.tables.Requests).
			Set("recovery_claimed_by", nil).
			Set("recovery_claim_expires_at", nil).
			Set("status_message", message).
			Where(cond.And(
				cond.Eq("tx_id", txID),
				cond.Eq("recovery_claimed_by", owner),
			)).
			Format(NewConditionInterpreter())
	} else {
		query, args = q.Update(db.tables.Requests).
			Set("recovery_claimed_by", nil).
			Set("recovery_claim_expires_at", nil).
			Where(cond.And(
				cond.Eq("tx_id", txID),
				cond.Eq("recovery_claimed_by", owner),
			)).
			Format(NewConditionInterpreter())
	}

	logger.Debug(query, args)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	result, err := db.writeDB.ExecContext(ctx, query, args...)
	if err != nil {
		return errors.Wrapf(err, "failed to release recovery claim for tx %s", txID)
	}

	// Check if any rows were affected
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return errors.Wrapf(err, "failed to get rows affected for tx %s", txID)
	}

	if rowsAffected == 0 {
		logger.Warnf("No recovery claim released for tx %s (not owned by %s or already released)", txID, owner)
	} else {
		logger.Debugf("Released recovery claim for tx %s", txID)
	}

	return nil
}

// cleanupExpired removes expired recovery claims.
// Returns the number of claims cleaned up.
func (db *recoveryClaimStore) cleanupExpired(ctx context.Context) (int, error) {
	logger.Debug("Cleaning up expired recovery claims")

	query, args := q.Update(db.tables.Requests).
		Set("recovery_claimed_by", nil).
		Set("recovery_claim_expires_at", nil).
		Where(cond.Lt("recovery_claim_expires_at", common3.FieldName("NOW()"))).
		Format(NewConditionInterpreter())

	logger.Debug(query, args)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	result, err := db.writeDB.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to cleanup expired recovery claims")
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return 0, errors.Wrapf(err, "failed to get rows affected during cleanup")
	}

	logger.Debugf("Cleaned up %d expired recovery claims", rowsAffected)

	return int(rowsAffected), nil
}

// TransactionNotifier handles notifications for transaction status changes.
type TransactionNotifier struct {
	*Notifier
}

// NewTransactionNotifier returns a new TransactionNotifier for the given RWDB and table names.
func NewTransactionNotifier(dbs *scommon.RWDB, tableNames sqlcommon.TableNames, dataSource string) (*TransactionNotifier, error) {
	return &TransactionNotifier{
		Notifier: NewNotifier(
			dbs.WriteDB,
			tableNames.Requests,
			dataSource,
			[]tokensdriver.Operation{tokensdriver.Update}, // Only listen to UPDATE operations for status changes
			*NewSimplePrimaryKey("tx_id"),
		),
	}, nil
}

// Subscribe registers a callback function to be called when a transaction request status is updated.
func (n *TransactionNotifier) Subscribe(callback func(tokensdriver.Operation, tokensdriver.TransactionRecordReference)) error {
	return n.Notifier.Subscribe(func(operation tokensdriver.Operation, m map[tokensdriver.ColumnKey]string) {
		callback(operation, tokensdriver.TransactionRecordReference{
			TxID: m["tx_id"],
		})
	})
}
