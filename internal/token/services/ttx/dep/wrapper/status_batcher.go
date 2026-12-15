/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	// statusBatchWindow is how long a statusBatcher waits after its first
	// pending lookup before flushing, to give concurrent callers a chance to
	// join the same batched query. Every call pays this as a fixed latency tax
	// even when nothing joins it, so it's kept small relative to a typical DB
	// round trip rather than tuned for maximum coalescing.
	statusBatchWindow = 300 * time.Microsecond

	// statusBatchMaxSize caps the number of distinct transaction IDs per
	// GetStatuses query, matching sql/common.DefaultMaxQueryIDs and
	// statusPollerChunk so a burst of lookups never trips the store's ID limit.
	statusBatchMaxSize = 1000

	// statusBatchFlushTimeout bounds a single batched GetStatuses query so a
	// stalled database cannot wedge flush workers indefinitely.
	statusBatchFlushTimeout = 30 * time.Second

	// statusBatchMaxInFlight caps the number of concurrent flush worker
	// goroutines (and thus in-flight GetStatuses queries) per batcher so a
	// slow database cannot accumulate unbounded goroutines or exhaust the DB
	// connection pool.
	statusBatchMaxInFlight = 16

	// statusBatchMaxQueued caps the number of detached batches waiting for a
	// flush worker slot so sustained bursts against a slow database cannot
	// accumulate unbounded memory.
	statusBatchMaxQueued = statusBatchMaxInFlight * 4

	// statusBatchMaxTxIDLen bounds individual transaction ID lengths accepted
	// into a shared batch to prevent memory and SQL payload amplification.
	statusBatchMaxTxIDLen = 512
)

// errStatusBatcherOverloaded is returned when all flush workers are busy and
// the bounded flush queue is full.
var errStatusBatcherOverloaded = errors.New("status batcher overloaded: too many queued batches")

// statusFetcher resolves the status of many transaction ids in one round trip.
type statusFetcher interface {
	GetStatuses(ctx context.Context, txIDs []string) (map[string]dbdriver.TxStatus, error)
}

// maxQueryIDsProvider is an optional interface a statusFetcher may implement
// to advertise its configured per-query ID ceiling.
type maxQueryIDsProvider interface {
	MaxQueryIDs() int
}

// statusBatcher coalesces concurrent single-tx status lookups that land
// within statusBatchWindow into a single batched GetStatuses call.
type statusBatcher struct {
	fetch        statusFetcher
	window       time.Duration
	maxSize      int
	flushTimeout time.Duration
	maxInFlight  int
	maxQueued    int

	clampedMaxSize atomic.Int64

	mu            sync.Mutex
	pending       *statusBatch
	queue         []*statusBatch
	activeFlushes int
}

type statusWaiter struct {
	ch        chan statusResult
	cancelled atomic.Bool
	done      atomic.Bool
}

type statusBatch struct {
	ids           []string
	waiters       map[string][]*statusWaiter
	timer         *time.Timer
	flushed       bool
	activeWaiters atomic.Int32

	cancelMu sync.Mutex
	cancelFn context.CancelFunc
}

func (sb *statusBatch) setCancel(fn context.CancelFunc) bool {
	sb.cancelMu.Lock()
	sb.cancelFn = fn
	noWaiters := sb.activeWaiters.Load() == 0
	sb.cancelMu.Unlock()

	return !noWaiters
}

func (sb *statusBatch) clearCancel() {
	sb.cancelMu.Lock()
	sb.cancelFn = nil
	sb.cancelMu.Unlock()
}

func (sb *statusBatch) cancelIfRunning() {
	sb.cancelMu.Lock()
	fn := sb.cancelFn
	sb.cancelMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (sb *statusBatch) finishWaiter(w *statusWaiter) {
	if w.done.CompareAndSwap(false, true) {
		if sb.activeWaiters.Add(-1) == 0 {
			sb.cancelIfRunning()
		}
	}
}

type statusResult struct {
	status dbdriver.TxStatus
	err    error
}

func newStatusBatcher(fetch statusFetcher) *statusBatcher {
	maxSize := statusBatchMaxSize
	if p, ok := fetch.(maxQueryIDsProvider); ok {
		if n := p.MaxQueryIDs(); n > 0 && n < maxSize {
			maxSize = n
		}
	}

	return &statusBatcher{
		fetch:        fetch,
		window:       statusBatchWindow,
		maxSize:      maxSize,
		flushTimeout: statusBatchFlushTimeout,
		maxInFlight:  statusBatchMaxInFlight,
		maxQueued:    statusBatchMaxQueued,
	}
}

func (b *statusBatcher) effectiveMaxSize() int {
	limit := statusBatchMaxSize
	if b.maxSize > 0 {
		limit = b.maxSize
	}
	if clamped := int(b.clampedMaxSize.Load()); clamped > 0 && clamped < limit {
		limit = clamped
	}

	return limit
}

func (b *statusBatcher) clampMaxSize(limit int) {
	if limit <= 0 {
		return
	}
	for {
		cur := b.clampedMaxSize.Load()
		if cur > 0 && cur <= int64(limit) {
			return
		}
		if b.clampedMaxSize.CompareAndSwap(cur, int64(limit)) {
			return
		}
	}
}

func (b *statusBatcher) effectiveFlushTimeout() time.Duration {
	if b.flushTimeout > 0 {
		return b.flushTimeout
	}

	return statusBatchFlushTimeout
}

func (b *statusBatcher) effectiveMaxInFlight() int {
	if b.maxInFlight > 0 {
		return b.maxInFlight
	}

	return statusBatchMaxInFlight
}

func (b *statusBatcher) effectiveMaxQueued() int {
	if b.maxQueued > 0 {
		return b.maxQueued
	}

	return statusBatchMaxQueued
}

// validateStatusTxID rejects malformed or oversized transaction IDs before
// they can enter a shared batch and poison unrelated callers (for example,
// PostgreSQL rejects NUL bytes and invalid UTF-8 across the whole IN query).
func validateStatusTxID(txID string) error {
	if len(txID) > statusBatchMaxTxIDLen {
		return errors.Errorf("invalid transaction id: length %d exceeds maximum %d", len(txID), statusBatchMaxTxIDLen)
	}
	if strings.IndexByte(txID, 0) >= 0 {
		return errors.New("invalid transaction id: contains NUL byte")
	}
	if !utf8.ValidString(txID) {
		return errors.New("invalid transaction id: invalid UTF-8")
	}

	return nil
}

// Get returns the status of txID, coalescing this call with any others that
// arrive within the batch window into a single GetStatuses query. If ctx is
// already cancelled, Get returns ctx.Err() without enqueuing a DB lookup.
// If ctx is cancelled while waiting, Get returns ctx.Err(); the batched query
// still completes on behalf of any remaining active waiters, or is cancelled
// immediately if no active waiters remain.
func (b *statusBatcher) Get(ctx context.Context, txID string) (dbdriver.TxStatus, error) {
	if err := ctx.Err(); err != nil {
		return dbdriver.Unknown, err
	}
	if err := validateStatusTxID(txID); err != nil {
		return dbdriver.Unknown, err
	}

	w := &statusWaiter{ch: make(chan statusResult, 1)}

	b.mu.Lock()
	if b.pending == nil {
		batch := &statusBatch{waiters: map[string][]*statusWaiter{}}
		b.pending = batch
		batch.timer = time.AfterFunc(b.window, func() { b.flush(batch) })
	}
	batch := b.pending
	if _, exists := batch.waiters[txID]; !exists {
		batch.ids = append(batch.ids, txID)
	}
	batch.waiters[txID] = append(batch.waiters[txID], w)
	batch.activeWaiters.Add(1)

	var earlyFlush *statusBatch
	var earlyTimer *time.Timer
	var startWorker bool
	var overloaded bool
	if len(batch.ids) >= b.effectiveMaxSize() {
		batch.flushed = true
		b.pending = nil
		earlyFlush = batch
		earlyTimer = batch.timer
		startWorker, overloaded = b.scheduleLocked(batch)
	}
	b.mu.Unlock()

	if earlyFlush != nil {
		if earlyTimer != nil {
			earlyTimer.Stop()
		}
		switch {
		case startWorker:
			go b.runWorker(earlyFlush)
		case overloaded:
			deliverError(earlyFlush.waiters, earlyFlush.ids, errStatusBatcherOverloaded)
		}
	}

	select {
	case res := <-w.ch:
		return res.status, res.err
	case <-ctx.Done():
		w.cancelled.Store(true)
		batch.finishWaiter(w)

		return dbdriver.Unknown, ctx.Err()
	}
}

// scheduleLocked assigns a detached batch to a worker slot or the bounded
// queue. Caller must hold b.mu.
func (b *statusBatcher) scheduleLocked(batch *statusBatch) (runNow bool, overloaded bool) {
	if b.activeFlushes < b.effectiveMaxInFlight() {
		b.activeFlushes++

		return true, false
	}
	b.compactQueueLocked()
	if len(b.queue) < b.effectiveMaxQueued() {
		b.queue = append(b.queue, batch)

		return false, false
	}

	return false, true
}

// compactQueueLocked drops queued batches whose waiters have all cancelled so
// dead batches cannot consume queue capacity. Caller must hold b.mu.
func (b *statusBatcher) compactQueueLocked() {
	if len(b.queue) == 0 {
		return
	}
	kept := b.queue[:0]
	for _, qb := range b.queue {
		if qb.activeWaiters.Load() > 0 {
			kept = append(kept, qb)
		}
	}
	for i := len(kept); i < len(b.queue); i++ {
		b.queue[i] = nil
	}
	if len(kept) == 0 {
		b.queue = nil

		return
	}
	b.queue = kept
}

// popNextActiveLocked returns the next queued batch that still has at least
// one active waiter, or nil if the queue is empty. Caller must hold b.mu.
func (b *statusBatcher) popNextActiveLocked() *statusBatch {
	for len(b.queue) > 0 {
		next := b.queue[0]
		b.queue[0] = nil
		b.queue = b.queue[1:]
		if len(b.queue) == 0 {
			b.queue = nil
		}
		if next.activeWaiters.Load() > 0 {
			return next
		}
	}

	return nil
}

// flush detaches batch (idempotently) and dispatches it to the bounded worker
// pool. Calling flush more than once on the same batch is a safe no-op.
func (b *statusBatcher) flush(batch *statusBatch) {
	b.mu.Lock()
	if batch.flushed {
		b.mu.Unlock()

		return
	}
	batch.flushed = true
	if b.pending == batch {
		b.pending = nil
	}
	timer := batch.timer
	if batch.activeWaiters.Load() == 0 {
		b.mu.Unlock()
		if timer != nil {
			timer.Stop()
		}

		return
	}
	runHere, overloaded := b.scheduleLocked(batch)
	b.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}

	switch {
	case runHere:
		b.runWorker(batch)
	case overloaded:
		deliverError(batch.waiters, batch.ids, errStatusBatcherOverloaded)
	}
}

// runWorker executes batch and then drains any queued active batches until the
// queue is empty, keeping total concurrent flush goroutines strictly bounded by
// effectiveMaxInFlight.
func (b *statusBatcher) runWorker(batch *statusBatch) {
	for batch != nil {
		b.executeFlush(batch)

		b.mu.Lock()
		batch = b.popNextActiveLocked()
		if batch == nil {
			b.activeFlushes--
		}
		b.mu.Unlock()
	}
}

// executeFlush resolves a detached batch's active transaction ids, running on
// a timeout-bounded background context that is cancelled immediately if every
// waiter in the batch cancels.
func (b *statusBatcher) executeFlush(batch *statusBatch) {
	if batch.activeWaiters.Load() == 0 {
		return
	}
	activeIDs := filterActiveIDs(batch.ids, batch.waiters)
	if len(activeIDs) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), b.effectiveFlushTimeout())
	defer cancel()

	if !batch.setCancel(cancel) {
		return
	}
	defer batch.clearCancel()

	b.fetchAndDeliver(ctx, batch, activeIDs)
}

func (b *statusBatcher) fetchAndDeliver(ctx context.Context, batch *statusBatch, activeIDs []string) {
	for i := 0; i < len(activeIDs); {
		size := b.effectiveMaxSize()
		end := min(i+size, len(activeIDs))
		chunk := activeIDs[i:end]
		i = end
		if err := ctx.Err(); err != nil {
			deliverResults(batch, chunk, nil, err)

			continue
		}
		statuses, err := b.safeFetch(ctx, chunk)
		if err != nil && len(chunk) > 1 && ctx.Err() == nil {
			if limit, ok := parseMaxQueryIDsError(err); ok {
				newLimit := limit
				if newLimit <= 0 || newLimit >= len(chunk) {
					newLimit = max(1, len(chunk)/2)
				}
				b.clampMaxSize(newLimit)
				for sub := range slices.Chunk(chunk, newLimit) {
					if subCtxErr := ctx.Err(); subCtxErr != nil {
						deliverResults(batch, sub, nil, subCtxErr)

						continue
					}
					subStatuses, subErr := b.safeFetch(ctx, sub)
					deliverResults(batch, sub, subStatuses, subErr)
				}

				continue
			}
		}
		deliverResults(batch, chunk, statuses, err)
	}
}

func deliverResults(batch *statusBatch, ids []string, statuses map[string]dbdriver.TxStatus, err error) {
	for _, txID := range ids {
		res := statusResult{err: err}
		if err == nil {
			// zero value is dbdriver.Unknown, matching GetStatus's not-found semantics
			res.status = statuses[txID]
		}
		for _, w := range batch.waiters[txID] {
			w.ch <- res
			batch.finishWaiter(w)
		}
	}
}

// parseMaxQueryIDsError detects sql/common.Limits.checkIDCount errors
// ("<op>: input id count <n> exceeds maximum <max>") and extracts <max>.
func parseMaxQueryIDsError(err error) (int, bool) {
	if err == nil {
		return 0, false
	}
	msg := err.Error()
	const marker = "exceeds maximum "
	if !strings.Contains(msg, "input id count") {
		return 0, false
	}
	idx := strings.LastIndex(msg, marker)
	if idx < 0 {
		return 0, false
	}
	rest := msg[idx+len(marker):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, true
	}
	n, convErr := strconv.Atoi(rest[:end])
	if convErr != nil || n <= 0 {
		return 0, true
	}

	return n, true
}

// safeFetch invokes b.fetch.GetStatuses and converts any panic into an error
// so a misbehaving store or driver cannot crash the process from a timer
// goroutine.
func (b *statusBatcher) safeFetch(ctx context.Context, txIDs []string) (statuses map[string]dbdriver.TxStatus, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.Errorf("status batcher fetch panic: %v", r)
		}
	}()

	return b.fetch.GetStatuses(ctx, txIDs)
}

func filterActiveIDs(ids []string, waiters map[string][]*statusWaiter) []string {
	active := make([]string, 0, len(ids))
	for _, txID := range ids {
		for _, w := range waiters[txID] {
			if !w.cancelled.Load() {
				active = append(active, txID)

				break
			}
		}
	}

	return active
}

func deliverError(waiters map[string][]*statusWaiter, ids []string, err error) {
	res := statusResult{err: err}
	for _, txID := range ids {
		for _, w := range waiters[txID] {
			w.ch <- res
		}
	}
}
