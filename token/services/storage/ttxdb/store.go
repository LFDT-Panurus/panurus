/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttxdb

import (
	"bytes"
	"cmp"
	"context"
	"math/big"
	"reflect"
	"slices"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/multiplexed"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	cdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
)

//go:generate counterfeiter -o mock/ttx_store_service_manager.go --fake-name TTXStoreServiceManager . StoreServiceManager

type StoreServiceManager db.StoreServiceManager[*StoreService]

var (
	managerType = reflect.TypeFor[*StoreServiceManager]()
	logger      = logging.MustGetLogger()
)

func NewStoreServiceManager(cp db.ConfigService, drivers multiplexed.Driver) StoreServiceManager {
	return db.NewStoreServiceManager(cp, "ttxdb.persistence", drivers.NewOwnerTransaction, newStoreService)
}

func GetByTMSId(sp token.ServiceProvider, tmsID token.TMSID) (*StoreService, error) {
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

// SearchDirection defines the direction of a search.
type SearchDirection = dbdriver.SearchDirection

const (
	// FromLast defines the direction of a search from the last key.
	FromLast = dbdriver.FromLast
	// FromBeginning defines the direction of a search from the first key.
	FromBeginning = dbdriver.FromBeginning
)

// TransactionRecord is a more finer-grained version of a movement record.
// Given a Token Transaction, for each token action in the Token Request,
// a transaction record is created for each unique enrollment ID found in the outputs.
// The transaction record contains the total amount of the token type that was transferred to/from that enrollment ID
// in that action.
type TransactionRecord = dbdriver.TransactionRecord

// RecoveryClaim is the minimal projection of a pending transaction row
// returned by ClaimPendingTransactions for recovery processing.
type RecoveryClaim = dbdriver.RecoveryClaim

// MovementRecord is a record of a movement of assets.
// Given a Token Transaction, a movement record is created for each enrollment ID that participated in the transaction
// and each token type that was transferred.
// The movement record contains the total amount of the token type that was transferred to/from the enrollment ID
// in a given token transaction.
type MovementRecord = dbdriver.MovementRecord

// TransactionIterator is an iterator over transaction records
type TransactionIterator struct {
	it dbdriver.TransactionIterator
}

// Close closes the iterator. It must be called when done with the iterator.
func (t *TransactionIterator) Close() {
	t.it.Close()
}

// Next returns the next transaction record, if any.
// It returns nil, nil if there are no more records.
func (t *TransactionIterator) Next() (*TransactionRecord, error) {
	next, err := t.it.Next()
	if err != nil {
		return nil, err
	}
	if next == nil {
		return nil, nil
	}

	return next, nil
}

// Wallet models a wallet
type Wallet interface {
	// ID returns the wallet ID
	ID() string
	// TMS returns the TMS of the wallet
	TMS() *token.ManagementService
}

type Cache interface {
	Get(key string) ([]byte, bool)
	Add(key string, value []byte)
	Delete(key string)
}

// StoreService is a database that stores token transactions related information
type StoreService struct {
	*common.StatusSupport
	db dbdriver.TokenTransactionStore
}

func newStoreService(p dbdriver.TokenTransactionStore) (*StoreService, error) {
	return &StoreService{
		StatusSupport: common.NewStatusSupport(),
		db:            p,
	}, nil
}

// QueryTransactionsParams defines the parameters for querying movements
type QueryTransactionsParams = dbdriver.QueryTransactionsParams

// QueryTokenRequestsParams defines the parameters for querying token requests
type QueryTokenRequestsParams = dbdriver.QueryTokenRequestsParams

// Pagination defines the pagination for querying movements
type Pagination = cdriver.Pagination

// PageTransactionsIterator iterator defines the pagination iterator for movements query results
type PageTransactionsIterator = cdriver.PageIterator[*TransactionRecord]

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

func (d *StoreService) NewTransaction() (dbdriver.TransactionStoreTransaction, error) {
	return d.db.NewTransactionStoreTransaction()
}

// AppendTransactionRecord appends the transaction records corresponding to the passed token request.
func (d *StoreService) AppendTransactionRecord(ctx context.Context, req *token.Request) error {
	logger.DebugfContext(ctx, "appending new transaction record... [%s]", req.Anchor)

	ins, outs, attrs, err := req.InputsAndOutputs(ctx)
	if err != nil {
		return errors.WithMessagef(err, "failed getting inputs and outputs for request [%s]", req.Anchor)
	}
	record := &token.AuditRecord{
		Anchor:     req.Anchor,
		Inputs:     ins,
		Outputs:    outs,
		Attributes: attrs,
	}

	raw, err := req.Bytes()
	if err != nil {
		return errors.Wrapf(err, "failed to marshal token request [%s]", req.Anchor)
	}
	txs, err := TransactionRecords(ctx, record, time.Now().UTC())
	if err != nil {
		return errors.WithMessagef(err, "failed parsing transactions from audit record")
	}

	logger.DebugfContext(ctx, "storing new records... [%d,%d]", len(raw), len(txs))
	anchor := string(record.Anchor)
	ppHash := req.PublicParamsHash()
	if err := integrity.CheckTokenRequestForStorage(anchor, raw, ppHash); err != nil {
		return errors.WithMessagef(err, "refusing to append transaction record for txid [%s]", record.Anchor)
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
	if len(txs) > 0 {
		if err := w.AddTransaction(ctx, txs...); err != nil {
			w.Rollback()

			return errors.WithMessagef(err, "append transactions for txid [%s] failed", record.Anchor)
		}
	}
	if err := w.Commit(); err != nil {
		return errors.WithMessagef(err, "committing tx for txid [%s] failed", record.Anchor)
	}

	logger.DebugfContext(ctx, "appending transaction record new completed without errors")

	return nil
}

// SetStatus sets the status of the audit records with the passed transaction id to the passed status
func (d *StoreService) SetStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) error {
	logger.DebugfContext(ctx, "set status [%s][%s]...", txID, dbdriver.TxStatusMessage[status])
	if err := d.db.SetStatus(ctx, txID, status, message); err != nil {
		return errors.Wrapf(err, "failed setting status [%s][%s]", txID, dbdriver.TxStatusMessage[status])
	}

	// notify the listeners
	d.NotifyStatus(ctx, txID, status, message)
	logger.DebugfContext(ctx, "set status [%s][%s] done", txID, dbdriver.TxStatusMessage[status])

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
	logger.DebugfContext(ctx, "got status [%s][%s]", txID, dbdriver.TxStatusMessage[status])

	return status, message, nil
}

// GetStatuses returns the status of the given transaction ids in a single
// query. See driver.TransactionStore.GetStatuses for details about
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
// returned. Callers treat the result as authentic evidence about txID — they
// hash it against the ledger, re-broadcast it, or show it to an auditor — so a
// record that cannot be bound to txID must not reach them.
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
// a single query. See driver.TransactionStore.GetTokenRequests for details
// about missing-key semantics.
//
// Empty values: an empty map value is treated as not-found (skipped),
// consistent with GetTokenRequest returning nil, nil for a missing key. A
// driver that does not omit the key for a zero-length request column returns it
// as nil on some drivers and as an empty slice on others; both are silently
// removed from the returned map rather than failing the call.
//
// Verification: as for GetTokenRequest, every non-nil entry is checked with
// integrity.CheckStoredTokenRequest against the transaction id it is keyed
// under. A single failing record fails the whole call: the caller asked for a
// set of requests and cannot be expected to notice that one key silently went
// missing.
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

// AddTransactionEndorsementAck records the signature of a given endorser for a given transaction.
//
// Verification: the caller must have verified sigma against the payload the
// endorser signed before calling this — that payload is not persisted, so it is
// the last point at which the signature can be checked. What this method
// enforces is that the acknowledgement is not vacuous: an empty endorser or an
// empty signature is rejected, because consumers read acknowledgements as a map
// keyed by endorser and never inspect the values, so such a row would be
// indistinguishable from a genuine acknowledgement.
func (d *StoreService) AddTransactionEndorsementAck(ctx context.Context, txID string, id token.Identity, sigma []byte) error {
	if txID == "" {
		return errors.WithMessage(integrity.ErrEmptyTxID, "refusing to store endorsement ack")
	}
	if err := integrity.CheckEndorsementAck(id, sigma); err != nil {
		return errors.WithMessagef(err, "refusing to store endorsement ack for txid [%s]", txID)
	}

	return d.db.AddTransactionEndorsementAck(ctx, txID, id, sigma)
}

// GetTransactionEndorsementAcks returns the endorsement signatures for the given transaction id.
//
// Verification: the signatures cannot be re-verified here, because the payload
// they were produced over is not persisted alongside them. Each row is held to
// the same non-vacuity AddTransactionEndorsementAck enforces — a non-empty
// endorser and a non-empty signature — so a row that carries no signature is not
// passed off as an acknowledgement.
//
// A row that fails the check is logged at ERROR and dropped from the result
// rather than failing the call. Dropping keeps the damage to the offending row:
// this map is read through ttx.TransactionInfo together with the transaction's
// token request, so failing the call would make the transaction's *valid* acks
// and its request unreadable too, and there is no API to remove the bad row.
//
// The map is keyed by the endorser's unique id, and the unique id of the empty
// identity is a fixed sentinel rather than a hash, so a row with an empty
// endorser is recognised by its key.
func (d *StoreService) GetTransactionEndorsementAcks(ctx context.Context, txID string) (map[string][]byte, error) {
	acks, err := d.db.GetTransactionEndorsementAcks(ctx, txID)
	if err != nil {
		return nil, err
	}
	emptyEndorserKey := token.Identity(nil).UniqueID()
	for endorser, sigma := range acks {
		if endorser == "" || endorser == emptyEndorserKey {
			logger.ErrorfContext(ctx, "dropping stored endorsement ack for [%s]: %v", txID, integrity.ErrEmptyEndorser)
			delete(acks, endorser)

			continue
		}
		if len(sigma) == 0 {
			logger.ErrorfContext(ctx, "dropping stored endorsement ack of [%s] for [%s]: %v", endorser, txID, integrity.ErrEmptySignature)
			delete(acks, endorser)
		}
	}

	return acks, nil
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

// TransactionRecords is a pure function that converts an AuditRecord for storage in the database.
func TransactionRecords(ctx context.Context, record *token.AuditRecord, timestamp time.Time) (txs []TransactionRecord, err error) {
	inputs := record.Inputs
	outputs := record.Outputs

	// Issue and transfer actions are numbered independently, so an action is named by its
	// type and index together: grouping by index alone would merge issue action 0 with
	// transfer action 0 and record the issued outputs as sent by the transfer's sender.
	for _, action := range recordActions(record) {
		// collect inputs and outputs from the same action
		ins := inputs.Filter(func(t *token.Input) bool {
			return t.ActionType == action.actionType && t.ActionIndex == action.actionIndex
		})
		ous := outputs.Filter(func(t *token.Output) bool {
			return t.ActionType == action.actionType && t.ActionIndex == action.actionIndex
		})

		// create a transaction record from ins and ous
		actionTxs, err := actionTransactionRecords(string(record.Anchor), ins, ous, timestamp)
		if err != nil {
			return nil, err
		}
		txs = append(txs, actionTxs...)
	}
	logger.DebugfContext(ctx, "parsed transactions for tx [%s]", record.Anchor)

	return txs, err
}

// actionTransactionRecords converts the inputs and outputs of a single action into
// one transaction record per recipient enrollment id and token type that received value.
func actionTransactionRecords(txID string, ins *token.InputStream, ous *token.OutputStream, timestamp time.Time) ([]TransactionRecord, error) {
	// All ins should be for same EID, check this
	inEIDs := ins.EnrollmentIDs()
	if len(inEIDs) > 1 {
		return nil, errors.Errorf("expected at most 1 input enrollment id, got %d, [%v]", len(inEIDs), inEIDs)
	}
	inEID := ""
	if len(inEIDs) == 1 {
		inEID = inEIDs[0]
	}

	var txs []TransactionRecord
	outEIDs := ous.EnrollmentIDs()
	outEIDs = append(outEIDs, "")
	outTT := ous.TokenTypes()
	for _, outEID := range outEIDs {
		for _, tokenType := range outTT {
			received := ous.ByEnrollmentID(outEID).ByType(tokenType).UniquePerOutput().Sum()
			if received.Cmp(big.NewInt(0)) <= 0 {
				continue
			}

			txs = append(txs, dbdriver.TransactionRecord{
				TxID:         txID,
				SenderEID:    inEID,
				RecipientEID: outEID,
				TokenType:    tokenType,
				Amount:       received,
				Status:       dbdriver.Pending,
				ActionType:   transactionActionType(len(inEIDs) != 0, outEID),
				Timestamp:    timestamp,
			})
		}
	}

	return txs, nil
}

// transactionActionType classifies a movement: without a sender it is an issue,
// without a recipient a redeem, and a transfer otherwise.
func transactionActionType(hasSender bool, recipientEID string) dbdriver.ActionType {
	if !hasSender {
		return dbdriver.Issue
	}
	if len(recipientEID) == 0 {
		return dbdriver.Redeem
	}

	return dbdriver.Transfer
}

// recordAction names one action of a request: its type and its index among the actions of
// that type.
type recordAction struct {
	actionType  request.ActionType
	actionIndex int
}

// recordActions returns the actions that have at least one input or output in record,
// ordered by index and then by type.
func recordActions(record *token.AuditRecord) []recordAction {
	seen := map[recordAction]struct{}{}
	var actions []recordAction
	add := func(a recordAction) {
		if _, ok := seen[a]; !ok {
			seen[a] = struct{}{}
			actions = append(actions, a)
		}
	}
	for _, in := range record.Inputs.Inputs() {
		add(recordAction{actionType: in.ActionType, actionIndex: in.ActionIndex})
	}
	for _, out := range record.Outputs.Outputs() {
		add(recordAction{actionType: out.ActionType, actionIndex: out.ActionIndex})
	}
	slices.SortFunc(actions, func(a, b recordAction) int {
		if c := cmp.Compare(a.actionIndex, b.actionIndex); c != 0 {
			return c
		}

		return cmp.Compare(a.actionType, b.actionType)
	})

	return actions
}

// Movements converts an AuditRecord to MovementRecords for storage in the database.
// A positive movement Amount means incoming tokens, and negative means outgoing tokens from the enrollment ID.
//
// A composite-owned output (multisig, policy) is credited only to the
// enrollment ID all its members share, see creditedOutputs. This is the rule
// the spend of that output resolves its input through, so every credit has a
// matching debit (#2660).
func Movements(ctx context.Context, record *token.AuditRecord, created time.Time) (mv []MovementRecord, err error) {
	inputs := record.Inputs
	outputs := record.Outputs
	credited := creditedOutputs(outputs)
	// we need to consider both inputs and outputs enrollment IDs because the record can refer to a redeem
	eIDs := joinIOEIDs(record)
	logger.DebugfContext(ctx, "eIDs [%v]", eIDs)
	tokenTypes := outputs.TokenTypes()

	for _, eID := range eIDs {
		for _, tokenType := range tokenTypes {
			received := credited.ByEnrollmentID(eID).ByType(tokenType).UniquePerOutput().Sum()
			sent := inputs.ByEnrollmentID(eID).ByType(tokenType).UniquePerInput().Sum()
			diff := new(big.Int).Sub(received, sent)
			if sent.Cmp(received) == 0 {
				continue
			}

			logger.DebugfContext(ctx, "adding movement [%s:%s]", eID, diff.String())
			mv = append(mv, dbdriver.MovementRecord{
				TxID:         string(record.Anchor),
				EnrollmentID: eID,
				Amount:       diff,
				TokenType:    tokenType,
				Timestamp:    created,
				Status:       dbdriver.Pending,
			})
		}
	}
	logger.DebugfContext(ctx, "finished to parse sent movements for tx [%s]", record.Anchor)

	return mv, err
}

// creditedOutputs returns the outputs Movements credits. A composite-owned
// output is expanded into one member row per member (non-empty Owner that
// differs from Token.Owner), all with the full quantity. Its spend resolves the input to
// the enrollment ID all members share, and to none otherwise. To keep the
// credit symmetric with that debit, the member rows of an output whose members
// carry more than one distinct enrollment ID are dropped; the empty
// enrollment ID counts as distinct. All other rows are kept unchanged (#2660).
func creditedOutputs(outputs *token.OutputStream) *token.OutputStream {
	type key struct {
		actionType  request.ActionType
		actionIndex int
		index       uint64
	}
	isMember := func(o *token.Output) bool {
		return len(o.Owner) != 0 && !bytes.Equal(o.Owner, o.Token.Owner)
	}
	eids := map[key]map[string]struct{}{}
	for _, o := range outputs.Outputs() {
		if !isMember(o) {
			continue
		}
		k := key{actionType: o.ActionType, actionIndex: o.ActionIndex, index: o.Index}
		if eids[k] == nil {
			eids[k] = map[string]struct{}{}
		}
		eids[k][o.EnrollmentID] = struct{}{}
	}

	return outputs.Filter(func(o *token.Output) bool {
		if !isMember(o) {
			return true
		}

		return len(eids[key{actionType: o.ActionType, actionIndex: o.ActionIndex, index: o.Index}]) == 1
	})
}

// joinIOEIDs joins enrollment IDs of inputs and outputs
func joinIOEIDs(record *token.AuditRecord) []string {
	iEIDs := record.Inputs.EnrollmentIDs()
	oEIDs := record.Outputs.EnrollmentIDs()
	eIDs := append(iEIDs, oEIDs...)
	eIDs = deduplicate(eIDs)

	return eIDs
}

// deduplicate removes duplicate entries from a slice
func deduplicate(source []string) []string {
	support := make(map[string]bool)
	var res []string
	for _, item := range source {
		if _, value := support[item]; !value {
			support[item] = true
			res = append(res, item)
		}
	}

	return res
}
