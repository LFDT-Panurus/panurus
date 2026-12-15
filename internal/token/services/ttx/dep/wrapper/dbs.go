/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"context"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/lazy"
)

// statusStore is the subset of a transaction/audit store service needed by
// the batching decorator: the batched status lookup plus the status
// listener registry and notification surface, which are passed through
// untouched.
type statusStore interface {
	statusFetcher
	AddStatusListener(txID string, ch chan db.TransactionStatusEvent)
	DeleteStatusListener(txID string, ch chan db.TransactionStatusEvent)
	ListenerTxIDs() []string
	NotifyStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string)
}

// batchingStatusDB wraps a transaction/audit store service so that
// single-tx GetStatus lookups issued by concurrent finality views are
// coalesced into one batched GetStatuses query per batch window. It
// implements dep.TransactionDB, for both stores.
type batchingStatusDB struct {
	store   statusStore
	batcher *statusBatcher
}

func newBatchingStatusDB(store statusStore) *batchingStatusDB {
	return &batchingStatusDB{store: store, batcher: newStatusBatcher(store)}
}

// GetStatus returns the transaction status for txID, coalescing concurrent
// lookups within the batch window into a single GetStatuses call.
func (b *batchingStatusDB) GetStatus(ctx context.Context, txID string) (dbdriver.TxStatus, error) {
	return b.batcher.Get(ctx, txID)
}

// GetStatuses is already a batch operation, so it goes straight to the store
// without passing through the single-tx batcher.
func (b *batchingStatusDB) GetStatuses(ctx context.Context, txIDs []string) (map[string]dbdriver.TxStatus, error) {
	return b.store.GetStatuses(ctx, txIDs)
}

func (b *batchingStatusDB) AddStatusListener(txID string, ch chan db.TransactionStatusEvent) {
	b.store.AddStatusListener(txID, ch)
}

func (b *batchingStatusDB) DeleteStatusListener(txID string, ch chan db.TransactionStatusEvent) {
	b.store.DeleteStatusListener(txID, ch)
}

func (b *batchingStatusDB) ListenerTxIDs() []string {
	return b.store.ListenerTxIDs()
}

func (b *batchingStatusDB) NotifyStatus(ctx context.Context, txID string, status dbdriver.TxStatus, message string) {
	b.store.NotifyStatus(ctx, txID, status, message)
}

// TransactionDBProvider provides per-TMS batching TransactionDB instances
// backed by a ttxdb.StoreServiceManager.
type TransactionDBProvider struct {
	dbs lazy.Provider[token.TMSID, *batchingStatusDB]
}

// NewTransactionDBProvider returns a TransactionDBProvider that caches one
// batching decorator per TMS so concurrent finality views share a batcher.
func NewTransactionDBProvider(storeServiceManager ttxdb.StoreServiceManager) *TransactionDBProvider {
	return &TransactionDBProvider{dbs: lazy.NewProvider(func(tmsID token.TMSID) (*batchingStatusDB, error) {
		if storeServiceManager == nil {
			return nil, errors.New("transaction store service manager cannot be nil")
		}
		store, err := storeServiceManager.StoreServiceByTMSId(tmsID)
		if err != nil {
			return nil, err
		}
		if store == nil {
			return nil, errors.Errorf("nil transaction store service for tms [%s]", tmsID)
		}

		return newBatchingStatusDB(store), nil
	})}
}

// TransactionDB returns the batching dep.TransactionDB for the given TMS ID.
func (t *TransactionDBProvider) TransactionDB(tmsID token.TMSID) (dep.TransactionDB, error) {
	if t == nil || t.dbs == nil {
		return nil, errors.New("transaction db provider cannot be nil")
	}
	res, err := t.dbs.Get(tmsID)
	if err != nil {
		return nil, err
	}

	return res, nil
}

// AuditDBProvider provides per-TMS batching TransactionDB instances backed by
// an auditdb.StoreServiceManager.
type AuditDBProvider struct {
	dbs lazy.Provider[token.TMSID, *batchingStatusDB]
}

// NewAuditDBProvider returns an AuditDBProvider that caches one batching
// decorator per TMS so concurrent finality views share a batcher.
func NewAuditDBProvider(storeServiceManager auditdb.StoreServiceManager) *AuditDBProvider {
	return &AuditDBProvider{dbs: lazy.NewProvider(func(tmsID token.TMSID) (*batchingStatusDB, error) {
		if storeServiceManager == nil {
			return nil, errors.New("audit store service manager cannot be nil")
		}
		store, err := storeServiceManager.StoreServiceByTMSId(tmsID)
		if err != nil {
			return nil, err
		}
		if store == nil {
			return nil, errors.Errorf("nil audit store service for tms [%s]", tmsID)
		}

		return newBatchingStatusDB(store), nil
	})}
}

// AuditDB returns the batching audit dep.TransactionDB for the given TMS ID.
func (t *AuditDBProvider) AuditDB(tmsID token.TMSID) (dep.TransactionDB, error) {
	if t == nil || t.dbs == nil {
		return nil, errors.New("audit db provider cannot be nil")
	}
	res, err := t.dbs.Get(tmsID)
	if err != nil {
		return nil, err
	}

	return res, nil
}
