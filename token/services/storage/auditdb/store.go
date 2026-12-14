/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package auditdb

import (
	"context"
	"database/sql"
	"io"
	"reflect"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/memory"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/multiplexed"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	cdriver "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/lazy"
	fsccommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
)

var (
	managerType = reflect.TypeFor[*StoreServiceManager]()
	logger      = logging.MustGetLogger()
)

type tokenRequest interface {
	ID() token.RequestAnchor
	AuditRecord(ctx context.Context) (*token.AuditRecord, error)
	Bytes() ([]byte, error)
	AllApplicationMetadata() map[string][]byte
	PublicParamsHash() token.PPHash
	String() string
}

//go:generate counterfeiter -o mock/audit_store_service_manager.go --fake-name AuditStoreServiceManager . StoreServiceManager
type StoreServiceManager db.StoreServiceManager[*StoreService]

type auditManager struct {
	lazy.Provider[token.TMSID, *StoreService]
}

func (m *auditManager) StoreServiceByTMSId(id token.TMSID) (*StoreService, error) {
	return m.Get(id)
}

func NewStoreServiceManager(cp db.ConfigService, drivers multiplexed.Driver, replicaID locker.ReplicaIDProvider) StoreServiceManager {
	return &auditManager{
		Provider: lazy.NewProviderWithKeyMapper(services.Key, func(tmsID token.TMSID) (*StoreService, error) {
			cfg, err := cp.ConfigurationFor(tmsID.Network, tmsID.Channel, tmsID.Namespace)
			if err != nil {
				return nil, err
			}
			persistenceName, err := fsccommon.GetPersistenceName(cfg, "auditdb.persistence")
			if err != nil {
				return nil, err
			}
			lockerCfg := DefaultLockerConfig()
			if cfg.IsSet("auditor.locker") {
				if err := cfg.UnmarshalKey("auditor.locker", &lockerCfg); err != nil {
					return nil, errors.Wrapf(err, "failed to unmarshal auditor.locker config for tms [%s]", tmsID)
				}
			}

			// Do not close store on subsequent failure: SQL drivers cache stores in a
			// lazy.Provider and share the underlying *sql.DB pool across stores/TMSes.
			store, err := drivers.NewAuditTransaction(persistenceName, tmsID.Network, tmsID.Channel, tmsID.Namespace)
			if err != nil {
				return nil, err
			}

			l, err := locker.NewFromConfig(lockerCfg, store, replicaID)
			if err != nil {
				return nil, errors.Wrapf(err, "failed to create auditor locker for tms [%s]", tmsID)
			}

			svc, err := NewStoreService(store, WithLocker(l))
			if err != nil {
				if closer, ok := l.(io.Closer); ok {
					_ = closer.Close()
				}

				return nil, err
			}

			return svc, nil
		}),
	}
}

func GetByTMSID(sp token.ServiceProvider, tmsID token.TMSID) (*StoreService, error) {
	s, err := sp.GetService(managerType)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get manager service")
	}
	manager, ok := s.(StoreServiceManager)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T], expected StoreServiceManager", s)
	}
	c, err := manager.StoreServiceByTMSId(tmsID)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get db for tms [%s]", tmsID)
	}

	return c, nil
}

// TxStatus is the status of a transaction
type TxStatus = dbdriver.TxStatus

const (
	// Unknown is the status of a transaction that is unknown
	Unknown = dbdriver.Unknown
	// Pending is the status of a transaction that has been submitted to the ledger
	Pending = dbdriver.Pending
	// Confirmed is the status of a transaction that has been confirmed by the ledger
	Confirmed = dbdriver.Confirmed
	// Deleted is the status of a transaction that has been deleted due to a failure to commit
	Deleted = dbdriver.Deleted
	// Orphan is the status of a transaction that never reached the ledger
	Orphan = dbdriver.Orphan
)

// TxStatusMessage maps TxStatus to string
var TxStatusMessage = dbdriver.TxStatusMessage

// ActionType is the type of action performed by a transaction.
type ActionType = dbdriver.ActionType

const (
	// Issue is the action type for issuing tokens.
	Issue = dbdriver.Issue
	// Transfer is the action type for transferring tokens.
	Transfer = dbdriver.Transfer
	// Redeem is the action type for redeeming tokens.
	Redeem = dbdriver.Redeem
)

// MovementRecord is a record of a movement of assets.
// Given a Token Transaction, a movement record is created for each enrollment ID that participated in the transaction
// and each token type that was transferred.
// The movement record contains the total amount of the token type that was transferred to/from the enrollment ID
// in a given token transaction.
type MovementRecord = dbdriver.MovementRecord

// TransactionRecord is a more finer-grained version of a movement record.
// Given a Token Transaction, for each token action in the Token Request,
// a transaction record is created for each unique enrollment ID found in the outputs.
// The transaction record contains the total amount of the token type that was transferred to/from that enrollment ID
// in that action.
type TransactionRecord = dbdriver.TransactionRecord

// RecoveryClaim is the minimal projection of a pending transaction row
// returned by ClaimPendingTransactions for recovery processing.
type RecoveryClaim = dbdriver.RecoveryClaim

// QueryTransactionsParams defines the parameters for querying movements
type QueryTransactionsParams = dbdriver.QueryTransactionsParams

// QueryTokenRequestsParams defines the parameters for querying token requests
type QueryTokenRequestsParams = dbdriver.QueryTokenRequestsParams

// Pagination defines the pagination for querying movements
type Pagination = cdriver.Pagination

// PageTransactionsIterator iterator defines the pagination iterator for movements query results
type PageTransactionsIterator = cdriver.PageIterator[*TransactionRecord]

// Wallet models a wallet
type Wallet interface {
	// ID returns the wallet ID
	ID() string
	// TMS returns the TMS of the wallet
	TMS() *token.ManagementService
}

// StoreService is a database that stores token transactions related information
type StoreService struct {
	*common.StatusSupport
	db     dbdriver.AuditTransactionStore
	locker Locker
}

// StoreServiceOption configures a StoreService at construction time.
type StoreServiceOption func(*StoreService)

// WithLocker replaces the default in-memory Locker.
func WithLocker(l Locker) StoreServiceOption {
	return func(s *StoreService) {
		if l != nil {
			s.locker = l
		}
	}
}

func NewStoreService(p dbdriver.AuditTransactionStore, opts ...StoreServiceOption) (*StoreService, error) {
	s := &StoreService{
		StatusSupport: common.NewStatusSupport(),
		db:            p,
		locker:        memory.New(),
	}
	for _, o := range opts {
		o(s)
	}

	return s, nil
}

func (d *StoreService) NewTransaction() (dbdriver.TransactionStoreTransaction, error) {
	return d.db.NewTransactionStoreTransaction()
}

// Append appends send and receive movements, and transaction records corresponding to the passed token request
func (d *StoreService) Append(ctx context.Context, req tokenRequest) error {
	logger.DebugfContext(ctx, "appending new record... [%s]", req)

	record, err := req.AuditRecord(ctx)
	if err != nil {
		return errors.WithMessagef(err, "failed getting audit records for request [%s]", req)
	}

	logger.DebugfContext(ctx, "parsing new audit record... [%d] in, [%d] out", record.Inputs.Count(), record.Outputs.Count())
	now := time.Now().UTC()
	raw, err := req.Bytes()
	if err != nil {
		return errors.Wrapf(err, "failed to marshal token request [%s]", req)
	}
	mov, err := ttxdb.Movements(ctx, record, now)
	if err != nil {
		return errors.WithMessagef(err, "failed parsing movements from audit record")
	}
	txs, err := ttxdb.TransactionRecords(ctx, record, now)
	if err != nil {
		return errors.WithMessagef(err, "failed parsing transactions from audit record")
	}

	logger.DebugfContext(ctx, "storing new records... [%d,%d,%d]", len(raw), len(mov), len(txs))
	anchor := string(record.Anchor)
	ppHash := req.PublicParamsHash()
	if err := integrity.CheckTokenRequestForStorage(anchor, raw, ppHash); err != nil {
		return errors.WithMessagef(err, "refusing to append audit records for txid [%s]", record.Anchor)
	}
	if err := d.locker.AssertLocksHeld(ctx, anchor); err != nil {
		return errors.WithMessagef(err, "locks lost before write for request [%s]", req)
	}
	w, err := d.db.NewTransactionStoreTransaction()
	if err != nil {
		return errors.WithMessagef(err, "begin update for txid [%s] failed", record.Anchor)
	}
	if err := w.AddTokenRequest(
		ctx,
		anchor,
		raw,
		req.AllApplicationMetadata(),
		record.Attributes,
		ppHash,
	); err != nil {
		w.Rollback()

		return errors.WithMessagef(err, "append token request for txid [%s] failed", record.Anchor)
	}
	if err := w.AddMovement(ctx, mov...); err != nil {
		w.Rollback()

		return errors.WithMessagef(err, "append sent movements for txid [%s] failed", record.Anchor)
	}

	if err := w.AddTransaction(ctx, txs...); err != nil {
		w.Rollback()

		return errors.WithMessagef(err, "append transactions for txid [%s] failed", record.Anchor)
	}
	if asserter, ok := d.locker.(locker.TxLockAsserter); ok {
		if sqlTx, ok := w.Impl().(*sql.Tx); ok && sqlTx != nil {
			if err := asserter.AssertLocksHeldInTx(ctx, sqlTx, anchor); err != nil {
				w.Rollback()

				return errors.WithMessagef(err, "locks lost before commit for request [%s]", req)
			}
		} else {
			logger.WarnfContext(ctx, "locker implements TxLockAsserter but tx implementation [%T] is not a non-nil *sql.Tx; skipping in-tx lock fencing for [%s]", w.Impl(), anchor)
		}
	}
	if err := w.Commit(); err != nil {
		return errors.WithMessagef(err, "committing tx for txid [%s] failed", record.Anchor)
	}

	logger.DebugfContext(ctx, "appending new records completed without errors")

	return nil
}

// Transactions returns an iterators of transaction records filtered by the given params.
func (d *StoreService) Transactions(ctx context.Context, params QueryTransactionsParams, pagination Pagination) (*PageTransactionsIterator, error) {
	return d.db.QueryTransactions(ctx, params, pagination)
}

// TokenRequests returns an iterator over the token requests matching the passed params,
// verifying each record's structural integrity on read.
func (d *StoreService) TokenRequests(ctx context.Context, params QueryTokenRequestsParams) (dbdriver.TokenRequestIterator, error) {
	it, err := d.db.QueryTokenRequests(ctx, params)
	if err != nil {
		return nil, err
	}

	return &checkedTokenRequestIterator{it: it}, nil
}

type checkedTokenRequestIterator struct {
	it dbdriver.TokenRequestIterator
}

func (c *checkedTokenRequestIterator) Next() (*dbdriver.TokenRequestRecord, error) {
	rec, err := c.it.Next()
	if err != nil || rec == nil {
		return rec, err
	}
	if err := integrity.CheckStoredTokenRequest(rec.TxID, rec.TokenRequest); err != nil {
		return nil, errors.WithMessagef(err, "stored token request for [%s] failed integrity check", rec.TxID)
	}

	return rec, nil
}

func (c *checkedTokenRequestIterator) Close() {
	c.it.Close()
}

// NewPaymentsFilter returns a programmable filter over the payments sent or received by enrollment IDs.
func (d *StoreService) NewPaymentsFilter() *PaymentsFilter {
	return &PaymentsFilter{
		db: d,
	}
}

// NewHoldingsFilter returns a programmable filter over the holdings owned by enrollment IDs.
func (d *StoreService) NewHoldingsFilter() *HoldingsFilter {
	return &HoldingsFilter{
		db: d,
	}
}

// SetStatus sets the status of the audit records with the passed transaction id to the passed status
func (d *StoreService) SetStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) error {
	logger.DebugfContext(ctx, "set status [%s][%s]...", txID, dbdriver.TxStatusMessage[status])
	if err := d.db.SetStatus(ctx, txID, status, message); err != nil {
		return errors.Wrapf(err, "failed setting status [%s][%s]", txID, dbdriver.TxStatusMessage[status])
	}

	// notify the listeners
	d.NotifyStatus(ctx, txID, status, message)
	logger.DebugfContext(ctx, "set status [%s][%s]...done without errors", txID, dbdriver.TxStatusMessage[status])

	return nil
}

// SetStatusIfPending transitions txID to status only when its current status
// is Pending, notifying status listeners when updated. The transition is atomic
// when the underlying store implements conditional status updates.
func (d *StoreService) SetStatusIfPending(ctx context.Context, txID string, status dbdriver.TxStatus, message string) (bool, error) {
	type conditionalStatusStore interface {
		SetStatusIfPending(ctx context.Context, txID string, status dbdriver.TxStatus, message string) (bool, error)
	}
	var updated bool
	if cs, ok := d.db.(conditionalStatusStore); ok {
		var err error
		updated, err = cs.SetStatusIfPending(ctx, txID, status, message)
		if err != nil {
			return false, errors.Wrapf(err, "failed conditionally setting status [%s][%s]", txID, dbdriver.TxStatusMessage[status])
		}
	} else {
		cur, _, err := d.db.GetStatus(ctx, txID)
		if err != nil {
			return false, errors.Wrapf(err, "failed getting status [%s]", txID)
		}
		if cur != Pending {
			return false, nil
		}
		if err := d.db.SetStatus(ctx, txID, status, message); err != nil {
			return false, errors.Wrapf(err, "failed setting status [%s][%s]", txID, dbdriver.TxStatusMessage[status])
		}
		updated = true
	}
	if updated {
		d.NotifyStatus(ctx, txID, status, message)
	}

	return updated, nil
}

// Close releases resources held by the locker (such as background heartbeat
// goroutines) and closes the underlying store.
func (d *StoreService) Close() error {
	var lockerErr error
	if closer, ok := d.locker.(io.Closer); ok {
		lockerErr = closer.Close()
	}
	dbErr := d.db.Close()

	return errors.Join(lockerErr, dbErr)
}

// NotifyStatus pushes a status event to the in-process listeners without
// touching the database. Used after a transaction-scoped status update,
// which bypasses SetStatus.
//
// The event carries a context detached from ctx's cancellation: by the time
// this runs, the status is already durably written, and safeSend only uses
// the context to give up on a stuck listener. Keeping ctx as-is would let a
// caller-side deadline that has nothing to do with the listener (for example
// a recovery attempt's per-transaction timeout, expiring right after its
// write commits) silently drop a notification for a status change that did
// succeed. See issue #2316.
func (d *StoreService) NotifyStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) {
	d.Notify(common.StatusEvent{Ctx: context.WithoutCancel(ctx), TxID: txID, ValidationCode: status, ValidationMessage: message})
}

// GetStatus return the status of the given transaction id.
// It returns an error if no transaction with that id is found
func (d *StoreService) GetStatus(ctx context.Context, txID string) (TxStatus, string, error) {
	logger.DebugfContext(ctx, "get status [%s]...", txID)
	status, message, err := d.db.GetStatus(ctx, txID)
	if err != nil {
		return Unknown, "", errors.Wrapf(err, "failed getting status [%s]", txID)
	}
	logger.DebugfContext(ctx, "Got status [%s][%s]", txID, dbdriver.TxStatusMessage[status])

	return status, message, nil
}

// GetStatuses returns the status of the given transaction ids in a single
// query. See driver.AuditTransactionStore.GetStatuses for details about
// missing-key semantics.
func (d *StoreService) GetStatuses(ctx context.Context, txIDs []string) (map[string]TxStatus, error) {
	return d.db.GetStatuses(ctx, txIDs)
}

// GetTokenRequest returns the token request bound to the passed transaction id, if available.
// It returns nil without error if no request is stored for txID, which includes
// the case of a row whose request column is present but zero-length: drivers
// differ on whether such a column scans as nil or as an empty slice, and both
// read as not-found here.
//
// Verification: the returned bytes are checked with
// integrity.CheckStoredTokenRequest before they are handed back, so a request
// that does not deserialize, declares an unsupported protocol version, or is
// anchored to a transaction other than txID is reported as an error rather than
// returned. This store is read by auditors, for whom a request attributed to
// the wrong transaction is worse than no request at all.
func (d *StoreService) GetTokenRequest(ctx context.Context, txID string) ([]byte, error) {
	raw, err := d.db.GetTokenRequest(ctx, txID)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		// not found, which is not an error at this layer
		return nil, nil
	}
	if err := integrity.CheckStoredTokenRequest(txID, raw); err != nil {
		logger.ErrorfContext(ctx, "stored token request for [%s] failed the integrity check: %v", txID, err)

		return nil, errors.WithMessagef(err, "stored token request for [%s] failed the integrity check", txID)
	}

	return raw, nil
}

// GetTokenRequests returns the token requests bound to the given tx ids in
// a single query. See driver.AuditTransactionStore.GetTokenRequests for
// details about missing-key semantics.
//
// Empty values: an empty map value is treated as not-found (skipped),
// consistent with GetTokenRequest returning nil, nil for a missing key. A
// driver that does not omit the key for a zero-length request column returns it
// as nil on some drivers and as an empty slice on others; both are silently
// removed from the returned map rather than failing the call.
//
// Verification: as for GetTokenRequest, every non-nil entry is checked with
// integrity.CheckStoredTokenRequest against the transaction id it is keyed
// under, and a single failing record fails the whole call.
func (d *StoreService) GetTokenRequests(ctx context.Context, txIDs []string) (map[string][]byte, error) {
	requests, err := d.db.GetTokenRequests(ctx, txIDs)
	if err != nil {
		return nil, err
	}
	for txID, raw := range requests {
		if len(raw) == 0 {
			delete(requests, txID)

			continue
		}
		if err := integrity.CheckStoredTokenRequest(txID, raw); err != nil {
			logger.ErrorfContext(ctx, "stored token request for [%s] failed the integrity check: %v", txID, err)

			return nil, errors.WithMessagef(err, "stored token request for [%s] failed the integrity check", txID)
		}
	}

	return requests, nil
}

// AcquireLocks acquires locks for the passed anchor and enrollment ids.
// This can be used to prevent concurrent read/write access to the audit records of the passed enrollment ids.
// The function respects context cancellation and deadlines, returning an error if the context is cancelled
// or times out before all locks can be acquired, and the locker bounds the wait itself so a caller that
// passes no deadline still gets an answer. This prevents indefinite blocking and enables fast failure
// in case of lock contention.
//
// Deadlock freedom comes from the locker.Locker contract rather than from lock ordering alone: the
// enrollment IDs of one call are taken in a canonical order, and the same anchor may not later add IDs to
// the set it already holds, which is what would put held locks outside that order. See locker.Locker for
// the full contract; re-acquiring a live anchor with a wider set fails with ErrLockSetWidened.
// Livelock prevention is handled by the caller through retry logic with exponential backoff.
func (d *StoreService) AcquireLocks(ctx context.Context, anchor string, eIDs ...string) error {
	logger.DebugfContext(ctx, "Acquire locks for [%s:%v] enrollment ids", anchor, eIDs)
	if err := d.locker.AcquireLocks(ctx, anchor, eIDs...); err != nil {
		return err
	}
	logger.DebugfContext(ctx, "Acquire locks for [%s] enrollment ids...done", anchor)

	return nil
}

// ReleaseLocks releases the locks associated to the passed anchor
func (d *StoreService) ReleaseLocks(ctx context.Context, anchor string) {
	logger.DebugfContext(ctx, "Release locks for [%s]", anchor)
	d.locker.ReleaseLocks(ctx, anchor)
	logger.DebugfContext(ctx, "Release locks for [%s]...done", anchor)
}

// UpsertFindings records the drift findings observed by one checks sweep.
func (d *StoreService) UpsertFindings(ctx context.Context, findings []dbdriver.FindingRecord, seenAt time.Time) error {
	return d.db.UpsertFindings(ctx, findings, seenAt)
}

// ResolveFindingsNotSeenSince closes the open findings of the passed checkers that
// the latest sweep did not observe.
func (d *StoreService) ResolveFindingsNotSeenSince(ctx context.Context, checkers []string, seenAt time.Time) (int64, error) {
	return d.db.ResolveFindingsNotSeenSince(ctx, checkers, seenAt)
}

// QueryFindings returns the stored drift findings matching params, worst first.
func (d *StoreService) QueryFindings(ctx context.Context, params dbdriver.QueryFindingsParams) ([]*dbdriver.FindingRecord, error) {
	return d.db.QueryFindings(ctx, params)
}

// CountOpenFindings returns how many open drift findings there currently are, per severity.
func (d *StoreService) CountOpenFindings(ctx context.Context) (map[int]int64, error) {
	return d.db.CountOpenFindings(ctx)
}

// AcquireRecoveryLeadership tries to acquire the DB-backed recovery leadership lease.
func (d *StoreService) AcquireRecoveryLeadership(ctx context.Context) (dbdriver.RecoveryLeadership, bool, error) {
	leadership, acquired, err := d.db.AcquireRecoveryLeadership(ctx)
	if err != nil {
		return nil, false, errors.Wrapf(err, "failed to acquire recovery leadership")
	}

	return leadership, acquired, nil
}

// AcquireLeadership tries to acquire the DB-backed leadership lease identified by
// lockID, independent of the recovery lease above.
func (d *StoreService) AcquireLeadership(ctx context.Context, lockID int64) (dbdriver.RecoveryLeadership, bool, error) {
	leadership, acquired, err := d.db.AcquireLeadership(ctx, lockID)
	if err != nil {
		return nil, false, errors.Wrapf(err, "failed to acquire leadership")
	}

	return leadership, acquired, nil
}

// ClaimPendingTransactions returns a claimed batch of Pending transactions older than the given duration.
// Each returned RecoveryClaim carries the TxID and StoredAt timestamp the recovery loop needs;
// the rest of the row is intentionally not projected from SQL.
func (d *StoreService) ClaimPendingTransactions(ctx context.Context, olderThan time.Duration, leaseDuration time.Duration, limit int, owner string) ([]*RecoveryClaim, error) {
	storedBefore := time.Now().UTC().Add(-olderThan)
	logger.DebugfContext(ctx, "claiming pending transactions stored before %s (older than %s), lease duration [%s], limit [%d], owner [%s]",
		storedBefore, olderThan, leaseDuration, limit, owner)

	records, err := d.db.ClaimPendingTransactions(ctx, dbdriver.RecoveryClaimParams{
		OlderThan:     storedBefore,
		LeaseDuration: leaseDuration,
		Limit:         limit,
		Owner:         owner,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to claim pending transactions")
	}

	logger.DebugfContext(ctx, "claimed %d pending transactions older than %s for owner [%s]", len(records), olderThan, owner)

	return records, nil
}

// ReleaseRecoveryClaim clears the recovery claim for the passed transaction if owned by owner.
// The message parameter is stored for audit/debugging purposes.
func (d *StoreService) ReleaseRecoveryClaim(ctx context.Context, txID string, owner string, message string) error {
	if err := d.db.ReleaseRecoveryClaim(ctx, txID, owner, message); err != nil {
		return errors.Wrapf(err, "failed to release recovery claim for tx [%s]", txID)
	}

	return nil
}
