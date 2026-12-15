/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"database/sql"
	"encoding/json"
	errors2 "errors"
	"fmt"
	"math/big"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	driver2 "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	q "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query"
	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/cond"
	_select "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/select"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/google/uuid"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/collections/iterators"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	driver3 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/migrate"
)

// maxAmountBits is the maximum bit length supported by NUMERIC(78, 0).
// NUMERIC(78, 0) stores up to 10^78 values, fitting in ~259 bits.
// 255 is used as a conservative safe upper bound.
const maxAmountBits = 255

// validateAmount reports whether amount can be stored in an amount column without loss.
// Callers must run it before inserting, so that a value the column cannot hold surfaces as
// an error instead of a row whose amount disagrees with its quantity.
//
// The check is on magnitude only: movement and transaction amounts are signed by design, a
// negative one meaning tokens left the wallet (see dbdriver.MovementRecord.Amount). Callers
// storing an amount that mirrors an unsigned token quantity must use validateTokenAmount.
func validateAmount(amount *big.Int) error {
	if amount == nil {
		return dbdriver.ErrAmountMissing
	}
	if amount.BitLen() > maxAmountBits {
		return errors.WithMessagef(dbdriver.ErrAmountOutOfRange, "amount [%s] does not fit in %d bits", amount, maxAmountBits)
	}

	return nil
}

// validateTokenAmount is validateAmount for an amount that mirrors a token's quantity, which
// is unsigned. big.Int.BitLen is defined on the absolute value, so validateAmount alone would
// accept a negative amount of small magnitude; rejecting the sign here keeps the invariant
// enforced at the write instead of relying on every caller going through token.ToQuantity.
func validateTokenAmount(amount *big.Int) error {
	if err := validateAmount(amount); err != nil {
		return err
	}
	if amount.Sign() < 0 {
		return errors.WithMessagef(dbdriver.ErrAmountNegative, "amount [%s] is negative", amount)
	}

	return nil
}

type transactionTables struct {
	Movements             string
	Transactions          string
	Requests              string
	TransactionEndorseAck string
	Findings              string
}

type TransactionStore struct {
	readDB                *sql.DB
	writeDB               WriteDB
	table                 transactionTables
	tablePrefix           string
	tableParams           []string
	skipPrefix            bool
	ci                    common3.CondInterpreter
	pi                    common3.PagInterpreter
	notifier              dbdriver.TransactionNotifier
	recoveryLeaderFactory func(context.Context, WriteDB) (dbdriver.RecoveryLeadership, bool, error)
	// timeout bounds each statement of the store; zero adds no deadline.
	timeout QueryTimeout

	// getStatusStmt caches the single prepared statement for GetStatus.
	// Unlike the token-store queries, this query has exactly one shape
	// (tx_id = ?, always present), so the holder always uses the same
	// constant key.
	getStatusStmt PreparedStmtHolder[string]

	// getTokenRequestStmt caches the single prepared statement for
	// GetTokenRequest, same single-shape reasoning as getStatusStmt.
	getTokenRequestStmt PreparedStmtHolder[string]

	// limits bounds GetTokenRequests; see limits.go.
	limits Limits
}

func newTransactionStore(
	readDB *sql.DB,
	writeDB WriteDB,
	tablePrefix string,
	tableParams []string,
	skipPrefix bool,
	tables transactionTables,
	ci common3.CondInterpreter,
	pi common3.PagInterpreter,
	notifier dbdriver.TransactionNotifier,
	recoveryLeaderFactory func(context.Context, WriteDB) (dbdriver.RecoveryLeadership, bool, error),
	timeout QueryTimeout,
) *TransactionStore {
	ts := &TransactionStore{
		readDB:                readDB,
		writeDB:               writeDB,
		table:                 tables,
		tablePrefix:           tablePrefix,
		tableParams:           tableParams,
		skipPrefix:            skipPrefix,
		ci:                    ci,
		pi:                    pi,
		notifier:              notifier,
		recoveryLeaderFactory: recoveryLeaderFactory,
		timeout:               timeout,
		limits:                DefaultLimits(),
	}
	ts.getStatusStmt = newPreparedStmtHolder[string]()
	ts.getTokenRequestStmt = newPreparedStmtHolder[string]()

	return ts
}

// ApplyLimits implements LimitsConfigurable; see limits.go.
func (db *TransactionStore) ApplyLimits(l Limits) { db.limits = l }

// PrefixedTableName returns the formatted table name for the given logical name.
// It falls back to the unformatted name if the prefix or the table parameters
// cannot produce a valid identifier, rather than panicking: the store is already
// constructed at this point and a crash here would take the node down.
func (s *TransactionStore) PrefixedTableName(name string) string {
	nc, err := ncProvider.GetFormatter(s.tablePrefix)
	if err != nil {
		return name
	}
	format := nc.Format
	if s.skipPrefix {
		format = nc.FormatWithoutPrefix
	}
	formatted, err := format(name, s.tableParams...)
	if err != nil {
		logger.Warnf("failed to format table name [%s]: %v — using it unformatted", name, err)

		return name
	}

	return formatted
}

// NewAuditTransactionStore returns the TransactionStore of an auditor. timeout bounds each statement; zero adds no deadline.
func NewAuditTransactionStore(readDB *sql.DB, writeDB WriteDB, tables TableNames, ci common3.CondInterpreter, pi common3.PagInterpreter, timeout QueryTimeout) (*TransactionStore, error) {
	return NewOwnerTransactionStore(readDB, writeDB, tables, ci, pi, timeout)
}

// NewOwnerTransactionStore returns the TransactionStore of an owner. timeout bounds each statement; zero adds no deadline.
func NewOwnerTransactionStore(readDB *sql.DB, writeDB WriteDB, tables TableNames, ci common3.CondInterpreter, pi common3.PagInterpreter, timeout QueryTimeout) (*TransactionStore, error) {
	return newTransactionStore(readDB, writeDB, tables.Prefix, tables.Params, tables.skipPrefix, transactionTables{
		Movements:             tables.Movements,
		Transactions:          tables.Transactions,
		Requests:              tables.Requests,
		TransactionEndorseAck: tables.TransactionEndorseAck,
		Findings:              tables.Findings,
	}, ci, pi, nil, nil, timeout), nil
}

func NewTransactionStoreWithNotifierAndRecovery(
	readDB *sql.DB,
	writeDB WriteDB,
	tables TableNames,
	ci common3.CondInterpreter,
	pi common3.PagInterpreter,
	notifier dbdriver.TransactionNotifier,
	recoveryLeaderFactory func(context.Context, WriteDB) (dbdriver.RecoveryLeadership, bool, error),
	timeout QueryTimeout,
) (*TransactionStore, error) {
	return newTransactionStore(readDB, writeDB, tables.Prefix, tables.Params, tables.skipPrefix, transactionTables{
		Movements:             tables.Movements,
		Transactions:          tables.Transactions,
		Requests:              tables.Requests,
		TransactionEndorseAck: tables.TransactionEndorseAck,
		Findings:              tables.Findings,
	}, ci, pi, notifier, recoveryLeaderFactory, timeout), nil
}

func (db *TransactionStore) CreateSchema(ctx context.Context) error {
	return sqlstore.InitSchema(ctx, db.writeDB, db.GetSchema())
}

func (db *TransactionStore) GetTokenRequest(ctx context.Context, txID string) ([]byte, error) {
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	rows, err := db.getTokenRequestStmt.Execute(ctx, db.readDB, "", func() (string, []any, error) {
		query, args := q.Select().
			FieldsByName("request").
			From(q.Table(db.table.Requests)).
			Where(cond.Eq("tx_id", txID)).
			Format(db.ci)

		return query, args, nil
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		// Missing tx id - see GetTokenRequests' doc comment: callers should
		// treat this identically to a present-but-nil result.
		return nil, rows.Err()
	}
	var request []byte
	if err := rows.Scan(&request); err != nil {
		return nil, err
	}

	return request, nil
}

// GetTokenRequests fetches the token requests for the given tx ids in a
// single SELECT. Missing tx ids are absent from the returned map — callers
// should treat a missing key identically to GetTokenRequest returning nil.
// Empty input returns an empty map without querying.
func (db *TransactionStore) GetTokenRequests(ctx context.Context, txIDs []string) (map[string][]byte, error) {
	if len(txIDs) == 0 {
		return map[string][]byte{}, nil
	}
	// Cap the id input; this also bounds the result (keyed by tx id).
	if err := db.limits.checkIDCount("GetTokenRequests", len(txIDs)); err != nil {
		return nil, err
	}
	query, args := q.Select().
		FieldsByName("tx_id", "request").
		From(q.Table(db.table.Requests)).
		Where(cond.In("tx_id", txIDs...)).
		Format(db.ci)

	logging.Debug(logger, query, args)
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer Close(rows)

	result := make(map[string][]byte, len(txIDs))
	for rows.Next() {
		var txID string
		var request []byte
		if err := rows.Scan(&txID, &request); err != nil {
			return nil, err
		}
		result[txID] = request
	}

	return result, rows.Err()
}

func (db *TransactionStore) QueryMovements(ctx context.Context, params dbdriver.QueryMovementsParams) (res []*dbdriver.MovementRecord, err error) {
	if params.NumRecords < 0 {
		return nil, errors.Errorf("QueryMovements numRecords must be non-negative, got %d", params.NumRecords)
	}
	if err := db.limits.checkIDCount("QueryMovements.EnrollmentIDs", len(params.EnrollmentIDs)); err != nil {
		return nil, err
	}
	if err := db.limits.checkIDCount("QueryMovements.TokenTypes", len(params.TokenTypes)); err != nil {
		return nil, err
	}
	if err := db.limits.checkIDCount("QueryMovements.TxStatuses", len(params.TxStatuses)); err != nil {
		return nil, err
	}
	limit := params.NumRecords
	if limit > 0 {
		if err := db.limits.checkResultRows("QueryMovements", limit); err != nil {
			return nil, err
		}
	}
	boundedByCap := false
	if limit == 0 {
		if rowCap := db.limits.resultRowCap(); rowCap > 0 {
			limit = rowCap
			boundedByCap = true
		}
	}

	movementsTable, requestsTable := q.Table(db.table.Movements), q.Table(db.table.Requests)
	query, args := q.Select().
		Fields(
			movementsTable.Field("tx_id"), common3.FieldName("enrollment_id"), common3.FieldName("token_type"),
			common3.FieldName("amount"), requestsTable.Field("status"),
		).
		From(movementsTable.Join(requestsTable,
			cond.Cmp(movementsTable.Field("tx_id"), "=", requestsTable.Field("tx_id"))),
		).
		Where(HasMovementsParams(params)).
		OrderBy(orderBy(movementsTable.Field("stored_at"), params.SearchDirection)).
		Limit(limit).
		Format(db.ci)

	logging.Debug(logger, query, args)
	ctx, cancel := db.timeout.Context(ctx)
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		cancel()

		return nil, err
	}

	it := newCancelIterator(rows, func(r *dbdriver.MovementRecord) error {
		var amount BigInt
		if err := rows.Scan(&r.TxID, &r.EnrollmentID, &r.TokenType, &amount, &r.Status); err != nil {
			return err
		}
		r.Amount = amount.Int
		logger.DebugfContext(ctx, "movement [%s:%s:%s]", r.TxID, r.Status, r.Amount)

		return nil
	}, cancel)

	records, err := iterators.ReadAllPointers(it)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if boundedByCap {
		if err := db.limits.checkResultRows("QueryMovements", len(records)); err != nil {
			return nil, err
		}
	}

	return records, nil
}

func (db *TransactionStore) QueryTransactions(ctx context.Context, params dbdriver.QueryTransactionsParams, pagination driver3.Pagination) (*driver3.PageIterator[*dbdriver.TransactionRecord], error) {
	if err := db.limits.checkIDCount("QueryTransactions.IDs", len(params.IDs)); err != nil {
		return nil, err
	}
	if err := db.limits.checkIDCount("QueryTransactions.TokenTypes", len(params.TokenTypes)); err != nil {
		return nil, err
	}
	if err := db.limits.checkIDCount("QueryTransactions.Statuses", len(params.Statuses)); err != nil {
		return nil, err
	}
	if err := db.limits.checkIDCount("QueryTransactions.ActionTypes", len(params.ActionTypes)); err != nil {
		return nil, err
	}
	transactionsTable, requestsTable := q.Table(db.table.Transactions), q.Table(db.table.Requests)
	query, args := q.Select().
		Fields(
			transactionsTable.Field("tx_id"), common3.FieldName("action_type"), common3.FieldName("sender_eid"),
			common3.FieldName("recipient_eid"), common3.FieldName("token_type"), common3.FieldName("amount"),
			requestsTable.Field("status"), requestsTable.Field("application_metadata"),
			requestsTable.Field("public_metadata"), transactionsTable.Field("stored_at"),
		).
		From(transactionsTable.Join(requestsTable,
			cond.Cmp(transactionsTable.Field("tx_id"), "=", requestsTable.Field("tx_id"))),
		).
		Where(HasTransactionParams(params, transactionsTable)).
		// tx_id breaks ties deterministically, so every movement row of a given
		// transaction is contiguous in the ordering (and thus never split across a
		// page boundary) even when several share the same stored_at value.
		// walkTransactions relies on this to dedupe transactions in O(1) memory
		// instead of tracking every distinct tx_id seen across the whole walk.
		OrderBy(
			orderBy(transactionsTable.Field("stored_at"), params.SearchDirection),
			orderBy(transactionsTable.Field("tx_id"), params.SearchDirection),
		).
		Paginated(pagination).
		FormatPaginated(db.ci, db.pi)

	logging.Debug(logger, query, args)
	ctx, cancel := db.timeout.Context(ctx)
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		cancel()

		return nil, err
	}

	results := newCancelIterator(rows, func(r *dbdriver.TransactionRecord) error {
		var amount BigInt
		var appMeta []byte
		var pubMeta []byte
		if err := rows.Scan(&r.TxID, &r.ActionType, &r.SenderEID, &r.RecipientEID, &r.TokenType, &amount, &r.Status, &appMeta, &pubMeta, &r.Timestamp); err != nil {
			return err
		}
		r.Amount = amount.Int

		return errors2.Join(
			unmarshal(appMeta, &r.ApplicationMetadata),
			unmarshal(pubMeta, &r.PublicMetadata),
		)
	}, cancel)

	return &driver3.PageIterator[*dbdriver.TransactionRecord]{
		Items:      results,
		Pagination: pagination,
	}, nil
}

func (db *TransactionStore) GetStatus(ctx context.Context, txID string) (dbdriver.TxStatus, string, error) {
	var status dbdriver.TxStatus
	var statusMessage string

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	rows, err := db.getStatusStmt.Execute(ctx, db.readDB, "", func() (string, []any, error) {
		query, args := q.Select().
			FieldsByName("status", "status_message").
			From(q.Table(db.table.Requests)).
			Where(cond.Eq("tx_id", txID)).
			Format(db.ci)

		return query, args, nil
	})
	if err != nil {
		return dbdriver.Unknown, "", errors.Wrapf(err, "error querying db")
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return dbdriver.Unknown, "", errors.Wrapf(err, "error querying db")
		}
		logger.DebugfContext(ctx, "tried to get status for non-existent tx [%s], returning unknown", txID)

		return dbdriver.Unknown, "", nil
	}
	if err := rows.Scan(&status, &statusMessage); err != nil {
		return dbdriver.Unknown, "", errors.Wrapf(err, "error querying db")
	}

	return status, statusMessage, nil
}

// GetStatuses fetches the status for the given tx ids in a single SELECT.
// Missing tx ids are absent from the returned map — callers should treat a
// missing key identically to GetStatus returning Unknown. Empty input
// returns an empty map without querying.
func (db *TransactionStore) GetStatuses(ctx context.Context, txIDs []string) (map[string]dbdriver.TxStatus, error) {
	if len(txIDs) == 0 {
		return map[string]dbdriver.TxStatus{}, nil
	}
	if err := db.limits.checkIDCount("GetStatuses", len(txIDs)); err != nil {
		return nil, err
	}
	query, args := q.Select().
		FieldsByName("tx_id", "status").
		From(q.Table(db.table.Requests)).
		Where(cond.In("tx_id", txIDs...)).
		Format(db.ci)

	logging.Debug(logger, query, args)
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer Close(rows)

	result := make(map[string]dbdriver.TxStatus, len(txIDs))
	for rows.Next() {
		var txID string
		var status dbdriver.TxStatus
		if err := rows.Scan(&txID, &status); err != nil {
			return nil, err
		}
		result[txID] = status
	}

	return result, rows.Err()
}

func (db *TransactionStore) Notifier() (dbdriver.TransactionNotifier, error) {
	if db.notifier == nil {
		return nil, storage.ErrNotSupported
	}

	return db.notifier, nil
}

// QueryTokenRequests returns an iterator over the token requests matching the passed params.
func (db *TransactionStore) QueryTokenRequests(ctx context.Context, params dbdriver.QueryTokenRequestsParams) (dbdriver.TokenRequestIterator, error) {
	query, args := q.Select().
		FieldsByName("tx_id", "request", "status").
		From(q.Table(db.table.Requests)).
		Where(cond.In("status", params.Statuses...)).
		Format(db.ci)

	logging.Debug(logger, query, args)
	ctx, cancel := db.timeout.Context(ctx)
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		cancel()

		return nil, err
	}
	// TODO: AF remove r.TokenRequest. Not used

	return newCancelIterator(rows, func(r *dbdriver.TokenRequestRecord) error { return rows.Scan(&r.TxID, &r.TokenRequest, &r.Status) }, cancel), nil
}

// AcquireRecoveryLeadership returns a leadership handle for recovery sweeping.
// When no leader factory is configured, leadership is granted locally.
func (db *TransactionStore) AcquireRecoveryLeadership(ctx context.Context) (dbdriver.RecoveryLeadership, bool, error) {
	if db.recoveryLeaderFactory == nil {
		return noopRecoveryLeadership{}, true, nil
	}

	// The deadline bounds acquiring the leadership only: the connection it returns outlives ctx.
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()

	return db.recoveryLeaderFactory(ctx, db.writeDB)
}

// AcquireLeadership returns a leadership handle for an arbitrary caller-chosen
// lockID, independent of the recovery lock bound at construction. It exists for
// callers that need their own leader election - such as the ledger drift checks
// sweep - so they never contend with the recovery sweep for the same lock.
// The default implementation grants leadership locally: backends that support
// real distributed locking (e.g. postgres) override it.
func (db *TransactionStore) AcquireLeadership(context.Context, int64) (dbdriver.RecoveryLeadership, bool, error) {
	return noopRecoveryLeadership{}, true, nil
}

// ClaimPendingTransactions returns a claimed batch of Pending transactions.
// The default SQL implementation is permissive and does not persist recovery claims.
// tx_id and stored_at are projected directly from the requests table — the
// transactions table is no longer joined since it carries no information
// the recovery loop needs and adding it would re-introduce a fan-out by
// movement/output that the caller would have to dedupe by tx_id.
func (db *TransactionStore) ClaimPendingTransactions(ctx context.Context, params dbdriver.RecoveryClaimParams) ([]*dbdriver.RecoveryClaim, error) {
	query, args := q.Select().
		FieldsByName("tx_id", "stored_at").
		From(q.Table(db.table.Requests)).
		Where(cond.And(
			cond.Eq("status", dbdriver.Pending),
			cond.Lt("stored_at", params.OlderThan),
		)).
		OrderBy(q.Asc(common3.FieldName("stored_at"))).
		Limit(params.Limit).
		Format(db.ci)

	logging.Debug(logger, query, args)
	ctx, cancel := db.timeout.Context(ctx)
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		cancel()

		return nil, err
	}

	results := newCancelIterator(rows, func(r *dbdriver.RecoveryClaim) error {
		return rows.Scan(&r.TxID, &r.StoredAt)
	}, cancel)

	return iterators.ReadAllPointers(results)
}

// ReleaseRecoveryClaim clears persisted recovery claim metadata and stores the recovery message.
// The default SQL implementation is a no-op.
func (db *TransactionStore) ReleaseRecoveryClaim(context.Context, string, string, string) error {
	return nil
}

// AddTransactionEndorsementAck records the signature of endorser over the
// payload it was sent for txID.
//
// Verification: the signature cannot be verified here — the payload it was
// produced over is not persisted, so the caller is the last holder of it. This
// layer refuses a vacuous acknowledgement: one with no endorser identity, which
// would collide with every other such row when read back into a map keyed by
// endorser, or no signature, which would be indistinguishable from a genuine
// acknowledgement to every consumer.
func (db *TransactionStore) AddTransactionEndorsementAck(ctx context.Context, txID string, endorser token.Identity, sigma []byte) (err error) {
	logger.DebugfContext(ctx, "adding transaction endorse ack record [%s]", txID)

	if txID == "" {
		return errors.WithMessage(integrity.ErrEmptyTxID, "refusing to add endorsement ack")
	}
	if err := integrity.CheckEndorsementAck(endorser, sigma); err != nil {
		return errors.WithMessagef(err, "refusing to add endorsement ack for txid [%s]", txID)
	}

	now := time.Now().UTC()
	u, err := uuid.NewRandom()
	if err != nil {
		return errors.Wrapf(err, "error generating uuid")
	}
	id := u.String()
	query, args := q.InsertInto(db.table.TransactionEndorseAck).
		Fields("id", "tx_id", "endorser", "sigma", "stored_at").
		Row(id, txID, endorser, sigma, now).
		Format()

	logging.Debug(logger, query, txID, fmt.Sprintf("(%d bytes)", len(endorser)), fmt.Sprintf("(%d bytes)", len(sigma)), now)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	if _, err = db.writeDB.ExecContext(ctx, query, args...); err != nil {
		return ttxDBError(err)
	}

	return
}

func (db *TransactionStore) GetTransactionEndorsementAcks(ctx context.Context, txID string) (map[string][]byte, error) {
	query, args := q.Select().
		FieldsByName("endorser", "sigma").
		From(q.Table(db.table.TransactionEndorseAck)).
		Where(cond.Eq("tx_id", txID)).
		Format(db.ci)
	logging.Debug(logger, query, txID)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to query")
	}
	defer Close(rows)
	acks := make(map[string][]byte)
	for rows.Next() {
		var endorser []byte
		var sigma []byte
		if err := rows.Scan(&endorser, &sigma); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				// not an error for compatibility with badger.
				logger.DebugfContext(ctx, "tried to get status for non-existent tx [%s], returning unknown", txID)

				continue
			}

			return nil, errors.Wrapf(err, "error querying db")
		}
		acks[token.Identity(endorser).String()] = sigma
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	return acks, nil
}

func (db *TransactionStore) Close() error {
	_ = db.getStatusStmt.Close()
	_ = db.getTokenRequestStmt.Close()

	return CloseRWDB(db.readDB, db.writeDB)
}

func (db *TransactionStore) SetStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) error {
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	var err error
	if len(message) != 0 {
		query, args := q.Update(db.table.Requests).
			Set("status", status).
			Set("status_message", message).
			Where(cond.Eq("tx_id", txID)).
			Format(db.ci)

		logging.Debug(logger, query, args)
		_, err = db.writeDB.ExecContext(ctx, query, args...)
	} else {
		query, args := q.Update(db.table.Requests).
			Set("status", status).
			Where(cond.Eq("tx_id", txID)).
			Format(db.ci)

		logging.Debug(logger, query, args)
		_, err = db.writeDB.ExecContext(ctx, query, args...)
	}
	if err != nil {
		return errors.Wrapf(err, "error updating tx [%s]", txID)
	}

	return nil
}

// SetStatusIfPending atomically updates the status of txID only when its current
// status is Pending. It returns true when the row was updated and false when
// the row does not exist or has already transitioned away from Pending.
func (db *TransactionStore) SetStatusIfPending(ctx context.Context, txID string, status dbdriver.TxStatus, message string) (bool, error) {
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	upd := q.Update(db.table.Requests).
		Set("status", status)
	if len(message) != 0 {
		upd = upd.Set("status_message", message)
	}
	query, args := upd.
		Where(cond.And(
			cond.Eq("tx_id", txID),
			cond.Eq("status", dbdriver.Pending),
		)).
		Format(db.ci)
	logging.Debug(logger, query, args)

	res, err := db.writeDB.ExecContext(ctx, query, args...)
	if err != nil {
		return false, errors.Wrapf(err, "error conditionally updating tx [%s]", txID)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, errors.Wrapf(err, "error reading rows affected for tx [%s]", txID)
	}

	return n > 0, nil
}

// transactionSchema returns the DDL of the transaction store: the Requests, Transactions,
// Movements, TransactionEndorseAck and Findings tables. Requests is shared with the token
// store, which creates it with the same definition, see requestsSchema.
func (db *TransactionStore) transactionSchema() schema {
	t := db.table
	requestsTables, requestsIndexes, requestsColumns := requestsSchema(t.Requests)

	tables := append([]string{}, requestsTables...)
	tables = append(tables,
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL REFERENCES %s,
			action_type INT NOT NULL,
			sender_eid TEXT NOT NULL,
			recipient_eid TEXT NOT NULL,
			token_type TEXT NOT NULL,
			amount NUMERIC(78, 0) NOT NULL,
			stored_at TIMESTAMP NOT NULL
		)`, t.Transactions, t.Requests),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL REFERENCES %s,
			enrollment_id TEXT NOT NULL,
			token_type TEXT NOT NULL,
			amount NUMERIC(78, 0) NOT NULL,
			stored_at TIMESTAMP NOT NULL
		)`, t.Movements, t.Requests),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL,
			endorser BYTEA NOT NULL,
			sigma BYTEA NOT NULL,
			stored_at TIMESTAMP NOT NULL
		)`, t.TransactionEndorseAck),
	)
	findingsTables, findingsIndexes := db.findingsSchema()
	tables = append(tables, findingsTables...)

	indexes := append([]string{}, requestsIndexes...)
	indexes = append(indexes,
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_tx_id_%s ON %s ( tx_id )", t.Transactions, t.Transactions),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_storedat_%s ON %s ( stored_at DESC )", t.Transactions, t.Transactions),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_sender_eid_storedat_%s ON %s ( sender_eid, stored_at DESC )", t.Transactions, t.Transactions),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_recipient_eid_storedat_%s ON %s ( recipient_eid, stored_at DESC )", t.Transactions, t.Transactions),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_tx_id_%s ON %s ( tx_id )", t.Movements, t.Movements),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_eid_storedat_%s ON %s ( enrollment_id, stored_at )", t.Movements, t.Movements),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_tx_id_%s ON %s ( tx_id )", t.TransactionEndorseAck, t.TransactionEndorseAck),
	)
	indexes = append(indexes, findingsIndexes...)

	return schema{
		tables:  tables,
		columns: requestsColumns,
		indexes: indexes,
	}
}

// GetSchema returns the SQL script that creates the tables and the indexes of the store. It does
// not add the columns that databases of older releases lack: Steps does.
func (db *TransactionStore) GetSchema() string { return db.transactionSchema().script() }

// StoreName returns the name of the Transactions table. It identifies the store in the versions
// table.
func (db *TransactionStore) StoreName() string { return db.table.Transactions }

// Steps returns the schema steps of the store, see schema.steps.
func (db *TransactionStore) Steps() []migrate.Step { return db.transactionSchema().steps() }

func (db *TransactionStore) NewTransactionStoreTransaction() (dbdriver.TransactionStoreTransaction, error) {
	txn, err := db.writeDB.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}

	return &TransactionStoreTransaction{
		txn:     txn,
		table:   &db.table,
		ci:      db.ci,
		timeout: db.timeout,
	}, nil
}

type TransactionStoreTransaction struct {
	txn   *sql.Tx
	table *transactionTables
	ci    common3.CondInterpreter
	// timeout bounds each method call that runs statements on txn; zero adds no deadline.
	timeout QueryTimeout
}

func (w *TransactionStoreTransaction) Impl() dbdriver.TransactionImpl {
	return w.txn
}

func (w *TransactionStoreTransaction) Commit() error {
	if w.txn == nil {
		return errors.New("no db transaction in progress")
	}
	if err := w.txn.Commit(); err != nil {
		return errors.Wrap(err, "could not commit transaction")
	}
	w.txn = nil

	return nil
}

func (w *TransactionStoreTransaction) Rollback() {
	if w.txn == nil {
		logging.Debug(logger, "nothing to roll back")

		return
	}
	if err := w.txn.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		logger.Errorf("error rolling back (ignoring...): %s", err.Error())
	}
	w.txn = nil
}

func (w *TransactionStoreTransaction) AddTransaction(ctx context.Context, rs ...dbdriver.TransactionRecord) error {
	ctx, cancel := w.timeout.Context(ctx)
	defer cancel()

	if w.txn == nil {
		return errors.New("no db transaction in progress")
	}
	if len(rs) == 0 {
		return nil
	}
	rows := make([]common3.Tuple, len(rs))
	for i, r := range rs {
		logger.DebugfContext(ctx, "adding transaction record [%s:%d,%s:%s:%s:%s]", r.TxID, r.ActionType, r.TokenType, r.SenderEID, r.RecipientEID, r.Amount)
		u, err := uuid.NewRandom()
		if err != nil {
			return errors.Wrapf(err, "error generating uuid")
		}
		id := u.String()
		if err := validateAmount(r.Amount); err != nil {
			return errors.WithMessagef(err, "invalid amount for record [%s]", r.TxID)
		}
		rows[i] = common3.Tuple{id, r.TxID, int(r.ActionType), r.SenderEID, r.RecipientEID, r.TokenType, r.Amount.String(), r.Timestamp.UTC()}
	}

	query, args := q.InsertInto(w.table.Transactions).
		Fields("id", "tx_id", "action_type", "sender_eid", "recipient_eid", "token_type", "amount", "stored_at").
		Rows(rows).
		Format()
	logging.Debug(logger, query, args)

	_, err := w.txn.ExecContext(ctx, query, args...)

	return ttxDBError(err)
}

// AddTokenRequest binds txID to the serialized token request tr.
//
// Verification: this layer is a byte store and does not interpret tr — the
// wire-format and anchor checks live in the ttxdb and auditdb services, which
// know which of the two token request formats they hold. What is refused here
// is a row that no later check could act on: an empty transaction id, empty
// request bytes, or an empty public parameters hash. See
// docs/security/store_integrity_verification.md.
func (w *TransactionStoreTransaction) AddTokenRequest(ctx context.Context, txID string, tr []byte, applicationMetadata, publicMetadata map[string][]byte, ppHash driver2.PPHash) error {
	ctx, cancel := w.timeout.Context(ctx)
	defer cancel()

	logger.DebugfContext(ctx, "adding token request [%s]", txID)
	if w.txn == nil {
		return errors.New("no db transaction in progress")
	}
	if err := integrity.CheckTokenRequestForStorage(txID, tr, ppHash); err != nil {
		return errors.WithMessagef(err, "refusing to add token request for txid [%s]", txID)
	}
	if applicationMetadata == nil {
		applicationMetadata = make(map[string][]byte)
	}
	ja, err := marshal(applicationMetadata)
	if err != nil {
		return errors.New("error marshaling application metadata")
	}
	if publicMetadata == nil {
		publicMetadata = make(map[string][]byte)
	}
	jp, err := marshal(publicMetadata)
	if err != nil {
		return errors.New("error marshaling public metadata")
	}

	query, args := q.InsertInto(w.table.Requests).
		Fields("tx_id", "request", "status", "status_message", "application_metadata", "public_metadata", "pp_hash", "stored_at").
		Row(txID, tr, dbdriver.Pending, "", ja, jp, ppHash, time.Now().UTC()).
		Format()
	logging.Debug(logger, query, txID, fmt.Sprintf("(%d bytes)", len(tr)), len(applicationMetadata), len(publicMetadata), len(ppHash))

	_, err = w.txn.ExecContext(ctx, query, args...)

	return ttxDBError(err)
}

func (w *TransactionStoreTransaction) AddMovement(ctx context.Context, rs ...dbdriver.MovementRecord) error {
	ctx, cancel := w.timeout.Context(ctx)
	defer cancel()

	if w.txn == nil {
		return errors.New("no db transaction in progress")
	}
	if len(rs) == 0 {
		// nothing to do here

		return nil
	}

	now := time.Now().UTC()
	rows := make([]common3.Tuple, len(rs))
	for i, r := range rs {
		logger.DebugfContext(ctx, "adding movement record [%s]", r)
		u, err := uuid.NewRandom()
		if err != nil {
			return errors.Wrapf(err, "error generating uuid")
		}
		id := u.String()
		if err := validateAmount(r.Amount); err != nil {
			return errors.WithMessagef(err, "invalid amount for record [%s]", r.TxID)
		}
		rows[i] = common3.Tuple{id, r.TxID, r.EnrollmentID, r.TokenType, r.Amount.String(), now}
	}

	query, args := q.InsertInto(w.table.Movements).
		Fields("id", "tx_id", "enrollment_id", "token_type", "amount", "stored_at").
		Rows(rows).
		Format()
	logging.Debug(logger, query, args)

	_, err := w.txn.ExecContext(ctx, query, args...)

	return ttxDBError(err)
}

func (w *TransactionStoreTransaction) SetStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) error {
	ctx, cancel := w.timeout.Context(ctx)
	defer cancel()

	if w.txn == nil {
		return errors.New("no db transaction in progress")
	}

	var err error
	if len(message) != 0 {
		query, args := q.Update(w.table.Requests).
			Set("status", status).
			Set("status_message", message).
			Where(cond.Eq("tx_id", txID)).
			Format(w.ci)

		logging.Debug(logger, query, args)
		_, err = w.txn.ExecContext(ctx, query, args...)
	} else {
		query, args := q.Update(w.table.Requests).
			Set("status", status).
			Where(cond.Eq("tx_id", txID)).
			Format(w.ci)

		logging.Debug(logger, query, args)
		_, err = w.txn.ExecContext(ctx, query, args...)
	}
	if err != nil {
		return errors.Wrapf(err, "error updating tx [%s]", txID)
	}

	return nil
}

func ttxDBError(err error) error {
	if err == nil {
		return nil
	}
	logger.Error(err)
	if isForeignKeyViolation(err) {
		return dbdriver.ErrTokenRequestDoesNotExist
	}

	return err
}

func orderBy(f common3.Serializable, direction dbdriver.SearchDirection) _select.OrderBy {
	if direction == dbdriver.FromBeginning {
		return q.Asc(f)
	}

	return q.Desc(f)
}

func marshal(in map[string][]byte) (string, error) {
	if b, err := json.Marshal(in); err != nil {
		return "", err
	} else {
		return string(b), err
	}
}

func unmarshal(in []byte, out *map[string][]byte) error {
	if len(in) == 0 {
		return nil
	}

	return json.Unmarshal(in, out)
}

type noopRecoveryLeadership struct{}

func (noopRecoveryLeadership) Close() error {
	return nil
}
