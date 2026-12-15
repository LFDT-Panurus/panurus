/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"context"
	"sync"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	auditmock "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/mock"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	ttxmock "github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb/mock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeStatusStore struct {
	fakeStatusFetcher
	added    []string
	deleted  []string
	notified []string
}

func (f *fakeStatusStore) AddStatusListener(txID string, _ chan db.TransactionStatusEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, txID)
}

func (f *fakeStatusStore) DeleteStatusListener(txID string, _ chan db.TransactionStatusEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, txID)
}

func (f *fakeStatusStore) ListenerTxIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.added...)
}

func (f *fakeStatusStore) NotifyStatus(_ context.Context, txID string, _ dbdriver.TxStatus, _ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notified = append(f.notified, txID)
}

func TestBatchingStatusDB_CoalescesConcurrentGetStatus(t *testing.T) {
	store := &fakeStatusStore{responses: map[string]dbdriver.TxStatus{
		"tx1": dbdriver.Confirmed,
		"tx2": dbdriver.Pending,
	}}
	d := newBatchingStatusDB(store)
	d.batcher.window = neverFlushWindow

	ids := []string{"tx1", "tx2"}
	results := make([]dbdriver.TxStatus, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			s, err := d.GetStatus(t.Context(), id)
			assert.NoError(t, err)
			results[i] = s
		}(i, id)
	}
	flushWhenJoined(t, d.batcher, len(ids))
	wg.Wait()

	assert.Equal(t, []dbdriver.TxStatus{dbdriver.Confirmed, dbdriver.Pending}, results)
	assert.Equal(t, 1, store.callCount(), "concurrent GetStatus calls should be coalesced into a single batched query")
}

func TestBatchingStatusDB_MissingTxIsUnknown(t *testing.T) {
	store := &fakeStatusStore{responses: map[string]dbdriver.TxStatus{}}
	d := newBatchingStatusDB(store)

	status, err := d.GetStatus(t.Context(), "missing")
	require.NoError(t, err)
	assert.Equal(t, dbdriver.Unknown, status)
}

func TestBatchingStatusDB_ListenersPassThrough(t *testing.T) {
	store := &fakeStatusStore{}
	d := newBatchingStatusDB(store)

	ch := make(chan db.TransactionStatusEvent, 1)
	d.AddStatusListener("tx1", ch)
	d.DeleteStatusListener("tx1", ch)

	assert.Equal(t, []string{"tx1"}, store.added)
	assert.Equal(t, []string{"tx1"}, store.deleted)
	assert.Equal(t, []string{"tx1"}, d.ListenerTxIDs())

	d.NotifyStatus(t.Context(), "tx1", dbdriver.Confirmed, "")
	assert.Equal(t, []string{"tx1"}, store.notified)
}

func TestBatchingStatusDB_GetStatusesBypassesBatcher(t *testing.T) {
	store := &fakeStatusStore{responses: map[string]dbdriver.TxStatus{
		"tx1": dbdriver.Confirmed,
	}}
	d := newBatchingStatusDB(store)

	statuses, err := d.GetStatuses(t.Context(), []string{"tx1"})
	require.NoError(t, err)
	assert.Equal(t, map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed}, statuses)
	assert.Equal(t, 1, store.callCount(), "a batch lookup goes straight to the store")
}

func TestTransactionDBProvider_CachesPerTMS(t *testing.T) {
	manager := &ttxmock.TTXStoreServiceManager{}
	manager.StoreServiceByTMSIdReturns(&ttxdb.StoreService{}, nil)
	provider := NewTransactionDBProvider(manager)

	tms1 := token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"}
	tms2 := token.TMSID{Network: "n2", Channel: "c2", Namespace: "ns2"}

	db1a, err := provider.TransactionDB(tms1)
	require.NoError(t, err)
	db1b, err := provider.TransactionDB(tms1)
	require.NoError(t, err)
	db2, err := provider.TransactionDB(tms2)
	require.NoError(t, err)

	assert.Same(t, db1a, db1b, "same TMS ID must share one decorator (and one batcher)")
	assert.NotSame(t, db1a, db2, "different TMS IDs must not share a decorator")
	assert.Equal(t, 2, manager.StoreServiceByTMSIdCallCount(), "store must be resolved once per TMS ID")
}

func TestTransactionDBProvider_NilStoreErrors(t *testing.T) {
	manager := &ttxmock.TTXStoreServiceManager{}
	manager.StoreServiceByTMSIdReturns(nil, nil)
	provider := NewTransactionDBProvider(manager)

	got, err := provider.TransactionDB(token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"})
	require.ErrorContains(t, err, "nil transaction store service")
	assert.Nil(t, got, "error return must be untyped nil, not a typed-nil interface")

	got, err = NewTransactionDBProvider(nil).TransactionDB(token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"})
	require.ErrorContains(t, err, "transaction store service manager cannot be nil")
	assert.Nil(t, got)
}

func TestTransactionDBProvider_NoCommaKeyCollision(t *testing.T) {
	manager := &ttxmock.TTXStoreServiceManager{}
	manager.StoreServiceByTMSIdReturns(&ttxdb.StoreService{}, nil)
	provider := NewTransactionDBProvider(manager)

	db1, err := provider.TransactionDB(token.TMSID{Network: "a,b", Channel: "c", Namespace: "d"})
	require.NoError(t, err)
	db2, err := provider.TransactionDB(token.TMSID{Network: "a", Channel: "b,c", Namespace: "d"})
	require.NoError(t, err)

	assert.NotSame(t, db1, db2, "distinct TMSIDs with commas must not alias in the cache")
	assert.Equal(t, 2, manager.StoreServiceByTMSIdCallCount())
}

func TestAuditDBProvider_CachesPerTMS(t *testing.T) {
	manager := &auditmock.AuditStoreServiceManager{}
	manager.StoreServiceByTMSIdReturns(&auditdb.StoreService{}, nil)
	provider := NewAuditDBProvider(manager)

	tms := token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"}

	db1a, err := provider.AuditDB(tms)
	require.NoError(t, err)
	db1b, err := provider.AuditDB(tms)
	require.NoError(t, err)

	assert.Same(t, db1a, db1b, "same TMS ID must share one decorator (and one batcher)")
	assert.Equal(t, 1, manager.StoreServiceByTMSIdCallCount())
}

func TestAuditDBProvider_NilStoreErrors(t *testing.T) {
	manager := &auditmock.AuditStoreServiceManager{}
	manager.StoreServiceByTMSIdReturns(nil, nil)
	provider := NewAuditDBProvider(manager)

	got, err := provider.AuditDB(token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"})
	require.ErrorContains(t, err, "nil audit store service")
	assert.Nil(t, got, "error return must be untyped nil, not a typed-nil interface")

	got, err = NewAuditDBProvider(nil).AuditDB(token.TMSID{Network: "n1", Channel: "c1", Namespace: "ns1"})
	require.ErrorContains(t, err, "audit store service manager cannot be nil")
	assert.Nil(t, got)
}

func TestAuditDBProvider_NoCommaKeyCollision(t *testing.T) {
	manager := &auditmock.AuditStoreServiceManager{}
	manager.StoreServiceByTMSIdReturns(&auditdb.StoreService{}, nil)
	provider := NewAuditDBProvider(manager)

	db1, err := provider.AuditDB(token.TMSID{Network: "a,b", Channel: "c", Namespace: "d"})
	require.NoError(t, err)
	db2, err := provider.AuditDB(token.TMSID{Network: "a", Channel: "b,c", Namespace: "d"})
	require.NoError(t, err)

	assert.NotSame(t, db1, db2, "distinct TMSIDs with commas must not alias in the cache")
	assert.Equal(t, 2, manager.StoreServiceByTMSIdCallCount())
}
