/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorserdb

import (
	"context"
	"reflect"

	"github.com/LFDT-Panurus/panurus/token"
	driver2 "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/multiplexed"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

type StoreServiceManager db.StoreServiceManager[*StoreService]

var (
	managerType = reflect.TypeFor[*StoreServiceManager]()
	logger      = logging.MustGetLogger()
)

func NewStoreServiceManager(cp db.ConfigService, drivers multiplexed.Driver) StoreServiceManager {
	return db.NewStoreServiceManager(cp, "endorserdb.persistence", drivers.NewEndorser, newStoreService)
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

// ValidationRecord is a record that contains information about the validation of a given token request
type ValidationRecord = dbdriver.ValidationRecord

// ValidationFailureRecord is an audit-only record of a token request whose validation failed.
type ValidationFailureRecord = dbdriver.ValidationFailureRecord

// QueryValidationFailureRecordsParams defines the parameters for querying validation failure records
type QueryValidationFailureRecordsParams = dbdriver.QueryValidationFailureRecordsParams

// ValidationRecordsIterator is an iterator over validation records
type ValidationRecordsIterator struct {
	it dbdriver.ValidationRecordsIterator
}

// Close closes the iterator. It must be called when done with the iterator.
func (t *ValidationRecordsIterator) Close() {
	t.it.Close()
}

// Next returns the next validation record, if any.
// It returns nil, nil if there are no more records.
func (t *ValidationRecordsIterator) Next() (*ValidationRecord, error) {
	next, err := t.it.Next()
	if err != nil {
		return nil, err
	}
	if next == nil {
		return nil, nil
	}
	if err := integrity.CheckTokenRequestActions(next.TokenRequest); err != nil {
		return nil, errors.WithMessagef(err, "stored validation record for [%s] failed integrity check", next.TxID)
	}

	return next, nil
}

// QueryValidationRecordsParams defines the parameters for querying validation records
type QueryValidationRecordsParams = dbdriver.QueryValidationRecordsParams

// ValidationFailureRecordsIterator is an iterator over validation failure records
type ValidationFailureRecordsIterator struct {
	it dbdriver.ValidationFailureRecordsIterator
}

// Close closes the iterator. It must be called when done with the iterator.
func (t *ValidationFailureRecordsIterator) Close() {
	t.it.Close()
}

// Next returns the next validation failure record, if any.
// It returns nil, nil if there are no more records.
func (t *ValidationFailureRecordsIterator) Next() (*ValidationFailureRecord, error) {
	next, err := t.it.Next()
	if err != nil {
		return nil, err
	}
	if next == nil {
		return nil, nil
	}

	return next, nil
}

// StoreService is a database that stores token transaction endorsement validation records
type StoreService struct {
	*common.StatusSupport
	db dbdriver.EndorserStore
}

func newStoreService(p dbdriver.EndorserStore) (*StoreService, error) {
	return &StoreService{
		StatusSupport: common.NewStatusSupport(),
		db:            p,
	}, nil
}

// ValidationRecords returns an iterator of validation records filtered by the given params.
func (d *StoreService) ValidationRecords(ctx context.Context, params QueryValidationRecordsParams) (*ValidationRecordsIterator, error) {
	it, err := d.db.QueryValidations(ctx, params)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to query validation records")
	}

	return &ValidationRecordsIterator{it: it}, nil
}

// AppendValidationRecord appends the given validation metadata related to the given transaction id.
//
// Verification: tokenRequest is expected to have been validated against the
// ledger by the caller — this store holds it as the validated request for txID,
// and nothing downstream re-validates it. What is enforced here is that the
// payload is a token request at all: it must deserialize as a
// driver.TokenRequest of a supported protocol version and carry at least one
// action, which are the conditions a validator rejects on before it looks at
// any action. A payload reaching this store on a path that skipped validation
// is therefore refused rather than filed as validated. An empty public
// parameters hash is refused for the same reason it is refused by the ttx and
// audit stores: it disables the public-parameters-mismatch check instead of
// failing it.
//
// Note that this format carries no anchor, so the record cannot be bound to
// txID by a structural check — see docs/security/store_integrity_verification.md.
func (d *StoreService) AppendValidationRecord(ctx context.Context, txID string, tokenRequest []byte, meta map[string][]byte, ppHash driver2.PPHash) error {
	logger.DebugfContext(ctx, "appending new validation record... [%s]", txID)

	if err := integrity.CheckTokenRequestForStorage(txID, tokenRequest, ppHash); err != nil {
		return errors.WithMessagef(err, "refusing to append validation record for txid [%s]", txID)
	}
	if err := integrity.CheckTokenRequestActions(tokenRequest); err != nil {
		return errors.WithMessagef(err, "refusing to append validation record for txid [%s]", txID)
	}

	w, err := d.db.NewEndorserStoreTransaction()
	if err != nil {
		return errors.WithMessagef(err, "begin update for txid [%s] failed", txID)
	}
	// Store the token request directly in the validation record
	if err := w.AddValidationRecord(ctx, txID, tokenRequest, meta, ppHash); err != nil {
		w.Rollback()

		return errors.WithMessagef(err, "append validation record for txid [%s] failed", txID)
	}
	if err := w.Commit(); err != nil {
		return errors.WithMessagef(err, "append validation record commit for txid [%s] failed", txID)
	}
	logger.DebugfContext(ctx, "appending validation record completed without errors")

	return nil
}

// DeleteValidationRecord removes the validation record for txID, if any. It undoes a record
// written by AppendValidationRecord whose endorsement subsequently failed, so that the
// request is left retryable instead of permanently rejected by AlreadyProcessed. Deleting a
// txID that has no record is not an error.
func (d *StoreService) DeleteValidationRecord(ctx context.Context, txID string) error {
	logger.DebugfContext(ctx, "deleting validation record... [%s]", txID)

	w, err := d.db.NewEndorserStoreTransaction()
	if err != nil {
		return errors.WithMessagef(err, "begin update for txid [%s] failed", txID)
	}
	if err := w.DeleteValidationRecord(ctx, txID); err != nil {
		w.Rollback()

		return errors.WithMessagef(err, "delete validation record for txid [%s] failed", txID)
	}
	if err := w.Commit(); err != nil {
		return errors.WithMessagef(err, "delete validation record commit for txid [%s] failed", txID)
	}
	logger.DebugfContext(ctx, "deleting validation record completed without errors")

	return nil
}

// AlreadyProcessed reports whether a validation record already exists for txID.
//
// A validation record is written for every request this endorser approves, keyed
// by the request anchor (tx id), so its presence means the request has already
// been processed and must not be evaluated again. It builds on GetStatus, which
// reports Unknown (without error) for a txID that has no record.
func (d *StoreService) AlreadyProcessed(ctx context.Context, txID string) (bool, error) {
	status, _, err := d.GetStatus(ctx, txID)
	if err != nil {
		return false, errors.WithMessagef(err, "failed to check whether [%s] was already processed", txID)
	}

	return status != Unknown, nil
}

// RecordValidationFailure records, for auditing purposes, that validation of the token request
// filed under txID failed, together with the raw request bytes, the public parameters hash the
// request was evaluated against, and a free-text reason.
//
// It writes a rejected row into the same table as AppendValidationRecord, but a rejected row is
// never consulted by AlreadyProcessed (GetStatus reads approved rows only), so recording a
// failure does not block a later re-evaluation of the same request. Whether a re-evaluation is
// allowed is therefore governed entirely by the success path, not by the presence of a failure
// record. The public parameters hash is stored so the rejection can be replayed as it happened;
// it may be empty when validation failed before the endorser resolved it.
func (d *StoreService) RecordValidationFailure(ctx context.Context, txID string, tokenRequest []byte, ppHash driver2.PPHash, reason string) error {
	logger.DebugfContext(ctx, "recording validation failure... [%s]", txID)
	if err := d.db.RecordValidationFailure(ctx, txID, tokenRequest, ppHash, reason); err != nil {
		return errors.WithMessagef(err, "failed to record validation failure for [%s]", txID)
	}
	logger.DebugfContext(ctx, "recording validation failure completed without errors")

	return nil
}

// ValidationFailures returns an iterator of validation failure records filtered by the given params.
func (d *StoreService) ValidationFailures(ctx context.Context, params QueryValidationFailureRecordsParams) (*ValidationFailureRecordsIterator, error) {
	it, err := d.db.QueryValidationFailures(ctx, params)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to query validation failure records")
	}

	return &ValidationFailureRecordsIterator{it: it}, nil
}

// SetStatus sets the status of the validation record with the passed transaction id to the passed status
func (d *StoreService) SetStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) error {
	logger.DebugfContext(ctx, "set status [%s][%s]...", txID, dbdriver.TxStatusMessage[status])
	w, err := d.db.NewEndorserStoreTransaction()
	if err != nil {
		return errors.WithMessagef(err, "begin update for txid [%s] failed", txID)
	}
	if err := w.SetStatus(ctx, txID, status, message); err != nil {
		w.Rollback()

		return errors.Wrapf(err, "failed setting status [%s][%s]", txID, dbdriver.TxStatusMessage[status])
	}
	// No Rollback() here: once Commit() fails the driver transaction is already finalized, so
	// rolling back is a guaranteed no-op. This matches AppendValidationRecord above and ttxdb.
	if err := w.Commit(); err != nil {
		return errors.Wrapf(err, "failed committing status [%s][%s]", txID, dbdriver.TxStatusMessage[status])
	}

	// notify the listeners with a context detached from ctx's cancellation: by
	// this point the status is already durably written, and safeSend only uses
	// the context to give up on a stuck listener. Keeping ctx as-is would let a
	// caller-side deadline that has nothing to do with the listener silently
	// drop a notification for a status change that did succeed, the same bug
	// fixed for ttxdb and auditdb. See issue #2316.
	d.Notify(common.StatusEvent{
		Ctx:               context.WithoutCancel(ctx),
		TxID:              txID,
		ValidationCode:    status,
		ValidationMessage: message,
	})
	logger.DebugfContext(ctx, "set status [%s][%s] done", txID, dbdriver.TxStatusMessage[status])

	return nil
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
