/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"

	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"go.opentelemetry.io/otel/trace"
)

type finalityDB interface {
	AddStatusListener(txID string, ch chan db.TransactionStatusEvent)
	DeleteStatusListener(txID string, ch chan db.TransactionStatusEvent)
	ListenerTxIDs() []string
	NotifyStatus(ctx context.Context, txID string, status TxStatus, message string)
	GetStatus(ctx context.Context, txID string) (TxStatus, error)
	GetStatuses(ctx context.Context, txIDs []string) (map[string]TxStatus, error)
}

type finalityView struct {
	pollingTimeout time.Duration
	opts           []TxOption
}

// NewFinalityView returns an instance of the finalityView.
// The view does the following: It waits for the finality of the passed transaction.
// If the transaction is final, the vault is updated.
func NewFinalityView(tx *Transaction, opts ...TxOption) *finalityView {
	return NewFinalityWithOpts(append([]TxOption{WithTransactions(tx)}, opts...)...)
}

// NewFinalityWithOpts creates a finality view configured with the given transaction options.
func NewFinalityWithOpts(opts ...TxOption) *finalityView {
	pollingTimeout := 1 * time.Second
	options, err := CompileOpts(opts...)
	if err == nil && options.PollingTimeout > 0 {
		pollingTimeout = max(options.PollingTimeout, minPollingTimeout)
	}

	return &finalityView{opts: opts, pollingTimeout: pollingTimeout}
}

// Call executes the view.
// The view does the following: It waits for the finality of the passed transaction.
// If the transaction is final, the vault is updated.
func (f *finalityView) Call(ctx view.Context) (any, error) {
	// Compile options
	options, err := CompileOpts(f.opts...)
	if err != nil {
		return nil, errors.Wrapf(errors.Join(ErrInvalidInput, err), "failed to compile options")
	}
	txID := options.TxID
	tmsID := options.TMSID
	timeout := options.Timeout
	if options.Transaction != nil {
		txID = options.Transaction.ID()
		tmsID = options.Transaction.TMSID()
	}
	if timeout == 0 {
		timeout = defaultFinalityTimeout(ctx, tmsID, 5*time.Minute)
	}
	// Zero out any non-needed references to allow the garbage collector to reclaim them
	f.opts = nil
	options.Transaction = nil

	return f.call(ctx, txID, tmsID, timeout)
}

// finalityTimeoutMargin is how much longer than the network's own finality timeout a default wait
// lasts, so the network's verdict (Invalid, at its timeout) arrives before the wait gives up.
const finalityTimeoutMargin = time.Minute

// defaultFinalityTimeout is the timeout used when the caller did not set one: fallback, raised to the
// network's own finality timeout plus a margin when the network reports a longer one. A network that
// waits for a finalized block (EVM) can take longer to decide than the fixed default.
func defaultFinalityTimeout(sp token.ServiceProvider, tmsID token.TMSID, fallback time.Duration) time.Duration {
	s, err := sp.GetService(&network.Provider{})
	if err != nil {
		return fallback
	}
	provider, ok := s.(*network.Provider)
	if !ok {
		return fallback
	}
	nw, err := provider.GetNetwork(tmsID.Network, tmsID.Channel)
	if err != nil || nw == nil {
		return fallback
	}

	return coverNetworkFinality(fallback, nw.FinalityTimeout(tmsID.Namespace))
}

const maxFinalityTimeout = 24 * time.Hour

// coverNetworkFinality returns fallback, or the network's finality timeout plus the margin when that
// is longer, clamped to maxFinalityTimeout so default calls never fail input validation or overflow.
// A zero network timeout means the network does not say.
func coverNetworkFinality(fallback, networkTimeout time.Duration) time.Duration {
	if networkTimeout <= 0 {
		return fallback
	}
	if networkTimeout >= maxFinalityTimeout-finalityTimeoutMargin {
		if fallback > maxFinalityTimeout {
			return fallback
		}

		return maxFinalityTimeout
	}
	if networkTimeout+finalityTimeoutMargin > fallback {
		return networkTimeout + finalityTimeoutMargin
	}

	return fallback
}

const maxFinalityTxIDLength = 512

// validateFinalityCallInputs checks that txID and timeout are within accepted bounds.
func validateFinalityCallInputs(txID string, timeout time.Duration) error {
	if txID == "" {
		return errors.Wrapf(ErrInvalidInput, "transaction ID cannot be empty")
	}
	if len(txID) > maxFinalityTxIDLength {
		return errors.Wrapf(ErrInvalidInput, "transaction ID length %d exceeds maximum %d", len(txID), maxFinalityTxIDLength)
	}
	if strings.IndexByte(txID, 0) >= 0 {
		return errors.Wrapf(ErrInvalidInput, "transaction ID cannot contain NUL byte")
	}
	if !utf8.ValidString(txID) {
		return errors.Wrapf(ErrInvalidInput, "transaction ID must be valid UTF-8")
	}
	if timeout < 0 {
		return errors.Wrapf(ErrInvalidInput, "timeout cannot be negative")
	}
	if timeout > maxFinalityTimeout {
		return errors.Wrapf(ErrInvalidInput, "timeout cannot exceed 24 hours")
	}

	return nil
}

// checkTransactionKnown reports whether txID is already known (has a non-Unknown status) in the
// transaction DB and/or the audit DB. Any storage lookup error is returned so callers do not skip
// monitoring a database on dual-role nodes or mistake a storage failure for ErrTransactionUnknown.
func checkTransactionKnown(ctx context.Context, txID string, transactionDB, auditDB finalityDB) (knownInTTXDB, knownInAuditDB bool, err error) {
	statusTTXDB, errTTXDB := transactionDB.GetStatus(ctx, txID)
	knownInTTXDB = errTTXDB == nil && statusTTXDB != dbdriver.Unknown

	statusAuditDB, errAuditDB := auditDB.GetStatus(ctx, txID)
	knownInAuditDB = errAuditDB == nil && statusAuditDB != dbdriver.Unknown

	if errTTXDB != nil || errAuditDB != nil {
		return false, false, errors.Join(errTTXDB, errAuditDB)
	}

	return knownInTTXDB, knownInAuditDB, nil
}

func (f *finalityView) call(ctx view.Context, txID string, tmsID token.TMSID, timeout time.Duration) (any, error) {
	if err := validateFinalityCallInputs(txID, timeout); err != nil {
		return nil, err
	}

	logger.DebugfContext(ctx.Context(), "Listen to finality of [%s]", txID)

	c := ctx.Context()
	if timeout != 0 {
		var cancel context.CancelFunc
		c, cancel = context.WithTimeout(c, timeout)
		defer cancel()
	}

	transactionDB, err := dep.GetTransactionDB(ctx, tmsID)
	if err != nil {
		return nil, err
	}
	auditDB, err := dep.GetAuditDB(ctx, tmsID)
	if err != nil {
		return nil, err
	}

	// Check if transaction is known in at least one database
	// Note: We check both databases to determine which ones to monitor
	knownInTTXDB, knownInAuditDB, err := checkTransactionKnown(c, txID, transactionDB, auditDB)
	if err != nil {
		return nil, errors.Wrapf(err, "failed checking status of transaction [%s] for [%s]", txID, tmsID)
	}
	if !knownInTTXDB && !knownInAuditDB {
		return nil, errors.Wrapf(ErrTransactionUnknown, "transaction [%s] is unknown for [%s]", txID, tmsID)
	}

	logger.DebugfContext(ctx.Context(), "Listen for DB finality")
	if knownInTTXDB {
		logger.DebugfContext(ctx.Context(), "Request TTXDB finality")
		if err := f.dbFinality(c, txID, transactionDB); err != nil {
			return nil, err
		}
	}
	if knownInAuditDB {
		logger.DebugfContext(ctx.Context(), "Request AuditDB finality")
		if err := f.dbFinality(c, txID, auditDB); err != nil {
			return nil, err
		}
	}

	return nil, nil
}

// dbFinality waits for a transaction to reach finality in a specific database.
// Detection is push-first: SetStatus on the database notifies the registered
// listener channel in-process. A shared per-database poller batch-checks every
// waited-on transaction (pollingTimeout interval) as a fallback for lost push
// events, so no per-transaction polling happens here.
//
// Parameters:
//   - ctx: Context for cancellation and timeout
//   - txID: Transaction ID to monitor
//   - finalityDB: Database to monitor for finality
//
// Returns:
//   - error: Error if transaction is invalid or timeout occurs
func (f *finalityView) dbFinality(ctx context.Context, txID string, finalityDB finalityDB) error {
	// notice that adding the listener can happen after the event we are looking for has already happened
	// therefore we need to check the status right after registering
	dbChannel := make(chan db.TransactionStatusEvent, 1)

	logger.DebugfContext(ctx, "Add status listener")
	finalityDB.AddStatusListener(txID, dbChannel)
	logger.DebugfContext(ctx, "Added status listener")
	defer func() {
		logger.DebugfContext(ctx, "Remove status listener")
		finalityDB.DeleteStatusListener(txID, dbChannel)
		close(dbChannel)
		logger.DebugfContext(ctx, "Removed status listener and closed channel")
	}()

	unregister := registerStatusWaiter(finalityDB, f.pollingTimeout)
	defer unregister()

	logger.DebugfContext(ctx, "Get status")
	status, err := finalityDB.GetStatus(ctx, txID)
	if err == nil {
		if status == dbdriver.Confirmed {
			return nil
		}
		if status == dbdriver.Deleted || status == dbdriver.Orphan {
			logger.ErrorfContext(ctx, "Terminal non-confirmed tx [%s] status [%s]", txID, TxStatusMessage[status])

			return errors.Wrapf(ErrFinalityInvalidTransaction, "transaction [%s] is not valid [%s]", txID, TxStatusMessage[status])
		}
	}

	logger.DebugfContext(ctx, "Listen DB channels")
	for {
		select {
		case <-ctx.Done():
			logger.ErrorfContext(ctx, "Is [%s] final? Failed to listen to transaction for timeout", txID)

			return errors.Wrapf(ErrFinalityTimeout, "failed to listen to transaction [%s] for timeout", txID)
		case event := <-dbChannel:
			trace.SpanFromContext(ctx).AddLink(trace.LinkFromContext(event.Ctx))
			logger.DebugfContext(ctx, "Got an answer to finality of [%s]: [%s]", txID, event)
			switch event.ValidationCode {
			case dbdriver.Confirmed:
				return nil
			case dbdriver.Deleted, dbdriver.Orphan:
				logger.ErrorfContext(ctx, "transaction [%s] is not valid [%s]", txID, TxStatusMessage[event.ValidationCode])

				return errors.Wrapf(ErrFinalityInvalidTransaction, "transaction [%s] is not valid [%s]", txID, TxStatusMessage[event.ValidationCode])
			default:
				// Ignore non-terminal status events (e.g. Pending, Unknown) and keep waiting.
				continue
			}
		}
	}
}
