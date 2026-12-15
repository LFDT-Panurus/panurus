/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/sqlite"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeStatusFetcher struct {
	mu           sync.Mutex
	calls        [][]string
	responses    map[string]dbdriver.TxStatus
	err          error
	block        chan struct{}
	panicVal     any
	started      chan struct{}
	inFlight     atomic.Int32
	maxInFlight  atomic.Int32
	ctxCancelled atomic.Int32
}

func (f *fakeStatusFetcher) GetStatuses(ctx context.Context, txIDs []string) (map[string]dbdriver.TxStatus, error) {
	cur := f.inFlight.Add(1)
	for {
		prev := f.maxInFlight.Load()
		if cur <= prev || f.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer f.inFlight.Add(-1)

	f.mu.Lock()
	f.calls = append(f.calls, append([]string(nil), txIDs...))
	block := f.block
	panicVal := f.panicVal
	started := f.started
	f.mu.Unlock()

	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}

	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			f.ctxCancelled.Add(1)

			return nil, ctx.Err()
		}
	}

	if panicVal != nil {
		panic(panicVal)
	}

	if f.err != nil {
		return nil, f.err
	}

	result := make(map[string]dbdriver.TxStatus, len(txIDs))
	for _, id := range txIDs {
		if s, ok := f.responses[id]; ok {
			result[id] = s
		}
	}

	return result, nil
}

func (f *fakeStatusFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.calls)
}

// neverFlushWindow is a batch window long enough that the batcher's own timer
// never fires during a test, leaving flushWhenJoined in sole control of when
// the pending batch is resolved.
const neverFlushWindow = time.Hour

// flushWhenJoined waits until exactly n waiters have joined the pending batch
// and then flushes it. Together with neverFlushWindow this lets a test assert
// that concurrent lookups coalesce without racing a wall-clock window: the
// batch is resolved because every caller arrived, not because a timer expired
// while the goroutines happened to be scheduled in time.
func flushWhenJoined(t *testing.T, b *statusBatcher, n int) {
	t.Helper()

	var batch *statusBatch
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()

		if b.pending == nil {
			return false
		}
		totalWaiters := 0
		for _, ws := range b.pending.waiters {
			totalWaiters += len(ws)
		}
		if totalWaiters != n {
			return false
		}
		// captured under the same lock acquisition that observed it, so it
		// can never be nil by the time we flush it below
		batch = b.pending

		return true
	}, 10*time.Second, 50*time.Microsecond, "callers never joined the pending batch")

	b.flush(batch)
}

func TestStatusBatcher_UsesDefaultSettings(t *testing.T) {
	// The coalescing tests drive the flush explicitly, so this checks that the
	// production defaults are wired up properly.
	b := newStatusBatcher(&fakeStatusFetcher{})
	assert.Equal(t, statusBatchWindow, b.window)
	assert.Equal(t, statusBatchMaxSize, b.maxSize)
	assert.Equal(t, statusBatchFlushTimeout, b.flushTimeout)
	assert.Equal(t, statusBatchMaxInFlight, b.maxInFlight)
	assert.Equal(t, statusBatchMaxQueued, b.maxQueued)
}

func TestStatusBatcher_SingleLookup(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed}}
	b := newStatusBatcher(fetch)

	status, err := b.Get(t.Context(), "tx1")
	require.NoError(t, err)
	assert.Equal(t, dbdriver.Confirmed, status)
	assert.Equal(t, 1, fetch.callCount())
}

func TestStatusBatcher_MissingTxIsUnknown(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{}}
	b := newStatusBatcher(fetch)

	status, err := b.Get(t.Context(), "missing")
	require.NoError(t, err)
	assert.Equal(t, dbdriver.Unknown, status)
}

func TestStatusBatcher_CoalescesConcurrentLookups(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{
		"tx1": dbdriver.Confirmed,
		"tx2": dbdriver.Pending,
		"tx3": dbdriver.Deleted,
	}}
	b := &statusBatcher{fetch: fetch, window: neverFlushWindow}

	ids := []string{"tx1", "tx2", "tx3"}
	results := make([]dbdriver.TxStatus, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			s, err := b.Get(t.Context(), id)
			assert.NoError(t, err)
			results[i] = s
		}(i, id)
	}
	flushWhenJoined(t, b, len(ids))
	wg.Wait()

	assert.Equal(t, []dbdriver.TxStatus{dbdriver.Confirmed, dbdriver.Pending, dbdriver.Deleted}, results)
	assert.Equal(t, 1, fetch.callCount(), "concurrent lookups should be coalesced into a single batch")
}

func TestStatusBatcher_DeduplicatesDuplicateTxIDInSameBatch(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed}}
	b := &statusBatcher{fetch: fetch, window: neverFlushWindow}

	results := make([]dbdriver.TxStatus, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s, err := b.Get(t.Context(), "tx1")
			assert.NoError(t, err)
			results[i] = s
		}(i)
	}
	flushWhenJoined(t, b, len(results))
	wg.Wait()

	assert.Equal(t, []dbdriver.TxStatus{dbdriver.Confirmed, dbdriver.Confirmed}, results)
	require.Equal(t, 1, fetch.callCount())
	assert.Equal(t, []string{"tx1"}, fetch.calls[0], "duplicate tx ids in the same batch must be deduplicated")
}

func TestStatusBatcher_EarlyFlushAtMaxSize(t *testing.T) {
	responses := map[string]dbdriver.TxStatus{}
	for i := range 5 {
		responses[fmt.Sprintf("tx-%d", i)] = dbdriver.Confirmed
	}
	fetch := &fakeStatusFetcher{responses: responses}
	b := &statusBatcher{fetch: fetch, window: neverFlushWindow, maxSize: 2}

	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s, err := b.Get(t.Context(), fmt.Sprintf("tx-%d", i))
			assert.NoError(t, err)
			assert.Equal(t, dbdriver.Confirmed, s)
		}(i)
	}
	wg.Wait()

	assert.Equal(t, 2, fetch.callCount(), "4 unique IDs with maxSize=2 should trigger 2 early flushes without waiting for window")
	for _, call := range fetch.calls {
		assert.LessOrEqual(t, len(call), 2)
	}
}

func TestStatusBatcher_BurstAgainstSQLiteDefaultLimits(t *testing.T) {
	dir := t.TempDir()
	dsn := (&url.URL{Scheme: "file", Path: path.Join(dir, "test.sqlite"), RawQuery: "_pragma=busy_timeout(20000)"}).String()
	readDB, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	writeDB, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = readDB.Close()
		_ = writeDB.Close()
	})
	tables, err := sqlcommon.GetTableNames("")
	require.NoError(t, err)
	store, err := sqlcommon.NewOwnerTransactionStore(readDB, writeDB, tables, sqlite.NewConditionInterpreter(), sqlite.NewPaginationInterpreter(), 0)
	require.NoError(t, err)
	require.NoError(t, store.CreateSchema())

	w, err := store.NewTransactionStoreTransaction()
	require.NoError(t, err)
	require.NoError(t, w.AddTokenRequest(t.Context(), "tx-honest", []byte("request"), nil, nil, tdriver.PPHash("pp")))
	require.NoError(t, w.Commit())

	b := newStatusBatcher(store)

	// 1 honest caller + 1,050 duplicate spam callers + 1,050 distinct callers
	// must all succeed without tripping DefaultMaxQueryIDs (1000).
	var wg sync.WaitGroup
	var honestStatus dbdriver.TxStatus
	var honestErr error
	var failed atomic.Int64

	wg.Add(1)
	go func() {
		defer wg.Done()
		honestStatus, honestErr = b.Get(t.Context(), "tx-honest")
	}()

	for range 1050 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := b.Get(t.Context(), "tx-spam"); err != nil {
				failed.Add(1)
			}
		}()
	}

	for i := range 1050 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := b.Get(t.Context(), fmt.Sprintf("tx-distinct-%04d", i)); err != nil {
				failed.Add(1)
			}
		}(i)
	}

	wg.Wait()
	require.NoError(t, honestErr)
	assert.Equal(t, dbdriver.Pending, honestStatus)
	assert.Zero(t, failed.Load())
}

func TestStatusBatcher_SeparateBatchesAfterFlush(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed, "tx2": dbdriver.Confirmed}}
	b := newStatusBatcher(fetch)

	// Get blocks until its own batch flushes, so these two calls can never
	// land in the same window.
	_, err := b.Get(t.Context(), "tx1")
	require.NoError(t, err)
	_, err = b.Get(t.Context(), "tx2")
	require.NoError(t, err)

	assert.Equal(t, 2, fetch.callCount(), "lookups that don't overlap in time should not be coalesced")
}

func TestStatusBatcher_PropagatesError(t *testing.T) {
	wantErr := errors.New("boom")
	fetch := &fakeStatusFetcher{err: wantErr}
	b := newStatusBatcher(fetch)

	_, err := b.Get(t.Context(), "tx1")
	require.ErrorIs(t, err, wantErr)
}

func TestStatusBatcher_HonorsContextCancellation(t *testing.T) {
	block := make(chan struct{})
	fetch := &fakeStatusFetcher{
		responses: map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed},
		block:     block,
	}
	b := newStatusBatcher(fetch)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := b.Get(ctx, "tx1")
		done <- err
	}()

	cancel()
	err := <-done
	require.ErrorIs(t, err, context.Canceled)

	// unblock the in-flight fetch so its goroutine can finish
	close(block)
}

func TestStatusBatcher_AlreadyCancelledContextSkipsDB(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed}}
	b := &statusBatcher{fetch: fetch, window: time.Millisecond}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := b.Get(ctx, "tx1")
	require.ErrorIs(t, err, context.Canceled)

	time.Sleep(10 * time.Millisecond)
	assert.Zero(t, fetch.callCount(), "already-cancelled context must not enqueue a DB lookup")
}

func TestStatusBatcher_AllWaitersCancelledBeforeFlushSkipsDB(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed}}
	b := &statusBatcher{fetch: fetch, window: neverFlushWindow}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := b.Get(ctx, "tx1")
		done <- err
	}()

	var batch *statusBatch
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.pending == nil || len(b.pending.ids) != 1 {
			return false
		}
		batch = b.pending

		return true
	}, time.Second, 50*time.Microsecond)

	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	b.flush(batch)
	assert.Zero(t, fetch.callCount(), "flush must skip DB query when every waiter has already cancelled")
}

func TestStatusBatcher_DoubleFlushIsIdempotent(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{"tx1": dbdriver.Confirmed}}
	b := &statusBatcher{fetch: fetch, window: neverFlushWindow}

	done := make(chan dbdriver.TxStatus, 1)
	go func() {
		s, err := b.Get(t.Context(), "tx1")
		assert.NoError(t, err)
		done <- s
	}()

	var batch *statusBatch
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.pending == nil || len(b.pending.ids) != 1 {
			return false
		}
		batch = b.pending

		return true
	}, time.Second, 50*time.Microsecond)

	b.flush(batch)
	assert.Equal(t, dbdriver.Confirmed, <-done)

	// Calling flush again must be a non-blocking no-op.
	b.flush(batch)
	b.flush(batch)
	assert.Equal(t, 1, fetch.callCount())
}

func TestStatusBatcher_FlushTimeoutAndConcurrencyCap(t *testing.T) {
	block := make(chan struct{})
	defer close(block)

	fetch := &fakeStatusFetcher{block: block}
	b := &statusBatcher{
		fetch:        fetch,
		window:       neverFlushWindow,
		maxSize:      1, // every call triggers an immediate early flush
		flushTimeout: 25 * time.Millisecond,
		maxInFlight:  2,
		maxQueued:    8,
	}

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.Get(t.Context(), fmt.Sprintf("tx-%d", i))
		}(i)
	}
	wg.Wait()

	for _, err := range errs {
		require.ErrorIs(t, err, context.DeadlineExceeded)
	}
	assert.Equal(t, 4, fetch.callCount())
	assert.LessOrEqual(t, int(fetch.maxInFlight.Load()), 2, "concurrent in-flight fetches must not exceed maxInFlight")
}

func TestStatusBatcher_BoundedGoroutinesAndOverloadUnderSlowDB(t *testing.T) {
	block := make(chan struct{})
	defer close(block)

	fetch := &fakeStatusFetcher{block: block}
	b := &statusBatcher{
		fetch:        fetch,
		window:       neverFlushWindow,
		maxSize:      1,
		flushTimeout: 2 * time.Second,
		maxInFlight:  2,
		maxQueued:    4,
	}

	runtime.GC()
	before := runtime.NumGoroutine()

	var wg sync.WaitGroup
	var overloaded atomic.Int32
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Millisecond)
			defer cancel()
			_, err := b.Get(ctx, fmt.Sprintf("tx-%d", i))
			if errors.Is(err, errStatusBatcherOverloaded) {
				overloaded.Add(1)
			}
		}(i)
	}
	wg.Wait()

	assert.Positive(t, overloaded.Load(), "excess batches beyond maxInFlight+maxQueued should fail fast")
	assert.LessOrEqual(t, int(fetch.maxInFlight.Load()), 2)

	// Once all callers have cancelled, in-flight fetches are cancelled too, so
	// activeFlushes drops back to 0 and no flush goroutines remain parked.
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()

		return b.activeFlushes == 0 && len(b.queue) == 0
	}, time.Second, time.Millisecond)

	after := runtime.NumGoroutine()
	assert.LessOrEqual(t, after-before, 4, "no unbounded goroutines should remain parked after callers cancel")
}

func TestStatusBatcher_CancelsInFlightFetchWhenAllWaitersCancel(t *testing.T) {
	block := make(chan struct{})
	defer close(block)

	started := make(chan struct{}, 1)
	fetch := &fakeStatusFetcher{block: block, started: started}
	b := &statusBatcher{
		fetch:        fetch,
		window:       neverFlushWindow,
		maxSize:      1,
		flushTimeout: 30 * time.Second,
		maxInFlight:  2,
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := b.Get(ctx, "tx-slow")
		done <- err
	}()

	<-started
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	require.Eventually(t, func() bool {
		return fetch.ctxCancelled.Load() == 1
	}, time.Second, time.Millisecond, "in-flight DB fetch should be cancelled once all waiters cancel")
}

func TestStatusBatcher_AdaptsToLowerStoreMaxQueryIDs(t *testing.T) {
	dir := t.TempDir()
	dsn := (&url.URL{Scheme: "file", Path: path.Join(dir, "test.sqlite"), RawQuery: "_pragma=busy_timeout(20000)"}).String()
	readDB, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	writeDB, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = readDB.Close()
		_ = writeDB.Close()
	})
	tables, err := sqlcommon.GetTableNames("")
	require.NoError(t, err)
	store, err := sqlcommon.NewOwnerTransactionStore(readDB, writeDB, tables, sqlite.NewConditionInterpreter(), sqlite.NewPaginationInterpreter(), 0)
	require.NoError(t, err)
	store.ApplyLimits(sqlcommon.Limits{MaxQueryIDs: 10})
	require.NoError(t, store.CreateSchema())

	w, err := store.NewTransactionStoreTransaction()
	require.NoError(t, err)
	require.NoError(t, w.AddTokenRequest(t.Context(), "tx-honest", []byte("request"), nil, nil, tdriver.PPHash("pp")))
	require.NoError(t, w.Commit())

	b := newStatusBatcher(store)
	b.window = neverFlushWindow

	const n = 25
	statuses := make([]dbdriver.TxStatus, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("tx-%02d", i)
			if i == 0 {
				id = "tx-honest"
			}
			statuses[i], errs[i] = b.Get(t.Context(), id)
		}(i)
	}
	flushWhenJoined(t, b, n)
	wg.Wait()

	for i := range n {
		require.NoError(t, errs[i])
	}
	assert.Equal(t, dbdriver.Pending, statuses[0])
	assert.Equal(t, 10, b.effectiveMaxSize(), "batcher must clamp effectiveMaxSize to the store's MaxQueryIDs")
}

func TestStatusBatcher_RejectsMalformedAndOversizedTxIDs(t *testing.T) {
	fetch := &fakeStatusFetcher{responses: map[string]dbdriver.TxStatus{"tx-honest": dbdriver.Confirmed}}
	b := newStatusBatcher(fetch)

	_, err := b.Get(t.Context(), "bad\x00tx")
	require.ErrorContains(t, err, "NUL byte")

	_, err = b.Get(t.Context(), string([]byte{0xff, 0xfe}))
	require.ErrorContains(t, err, "invalid UTF-8")

	_, err = b.Get(t.Context(), strings.Repeat("a", statusBatchMaxTxIDLen+1))
	require.ErrorContains(t, err, "exceeds maximum")

	assert.Zero(t, fetch.callCount(), "malformed txIDs must be rejected before enqueuing a DB lookup")

	status, err := b.Get(t.Context(), "tx-honest")
	require.NoError(t, err)
	assert.Equal(t, dbdriver.Confirmed, status)
}

func TestStatusBatcher_RecoversPanicInFetch(t *testing.T) {
	fetch := &fakeStatusFetcher{panicVal: "driver boom"}
	b := newStatusBatcher(fetch)

	_, err := b.Get(t.Context(), "tx1")
	require.ErrorContains(t, err, "status batcher fetch panic: driver boom")
}
