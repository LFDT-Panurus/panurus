/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// PreparedStmtHolder caches prepared statements keyed by K, executing a
// query built by the caller and falling back to an unprepared query if
// preparing or executing the cached statement fails. It centralizes the
// get-or-prepare-and-execute logic shared by any query that runs
// repeatedly with the same SQL shape but different bound argument values
// (see #1183). TokenStore instantiates one holder per query that benefits
// from this treatment. Exported as an interface so stores can inject a
// fake for unit testing.
type PreparedStmtHolder[K comparable] interface {
	// Execute prepares (or reuses) the statement cached under key and runs
	// it. buildQuery is called on every invocation (hit or miss) since it
	// captures the caller's real argument values via closure; only its
	// returned SQL text is discarded on a cache hit, the args are always
	// used. If preparing or running the cached statement fails, Execute
	// falls back to running the query directly (unprepared, uncached).
	// Callers are responsible for closing the returned rows.
	Execute(ctx context.Context, db *sql.DB, key K, buildQuery func() (string, []any, error)) (*sql.Rows, error)

	// Count returns the number of cached prepared statements. Intended for
	// tests verifying statement reuse across argument shapes.
	Count() int

	// Close closes all cached prepared statements.
	Close() error
}

// preparedStmtHolder is the default PreparedStmtHolder implementation.
// Statements are written once per key on a miss (double-checked under the
// mutex) and are removed again only when one is found to be unusable, which is
// rare and never happens for a key that is working. So reads vastly outnumber
// writes for any key that has settled — exactly the access pattern sync.Map is
// optimized for, letting the hot (already-prepared) path stay lock-free.
type preparedStmtHolder[K comparable] struct {
	stmts  sync.Map    // K -> *sql.Stmt
	mutex  sync.Mutex  // serializes prepare-on-miss and Close
	closed atomic.Bool // set under mutex in Close; lock-free readable on hot path
}

var errPreparedStmtHolderClosed = errors.New("prepared statement holder is closed")

func newPreparedStmtHolder[K comparable]() *preparedStmtHolder[K] {
	return &preparedStmtHolder[K]{}
}

func (h *preparedStmtHolder[K]) Execute(ctx context.Context, db *sql.DB, key K, buildQuery func() (string, []any, error)) (*sql.Rows, error) {
	query, args, err := buildQuery()
	if err != nil {
		return nil, err
	}

	if stmt, err := h.getOrPrepare(ctx, db, key, query); err == nil {
		if rows, qErr := stmt.QueryContext(ctx, args...); qErr == nil {
			return rows, nil
		} else if h.closed.Load() {
			return nil, errPreparedStmtHolderClosed
		} else if ctx.Err() != nil {
			// The context is already done - retrying via the fallback path
			// would fail identically and only obscure the original
			// cancellation/deadline error for callers checking its type.
			return nil, qErr
		} else {
			// Drop the statement only when the error says the statement itself
			// is no longer usable - in practice a PostgreSQL backend that no
			// longer holds it - so the next call re-prepares it instead of
			// taking the unprepared fallback forever. Evicting on *any* execute error would be worse
			// than not evicting: an ordinary failure such as a constraint
			// violation leaves a perfectly valid statement, and a permanent
			// failure unrelated to validity would add a DEALLOCATE to every
			// call. See isInvalidPreparedStmt.
			if isInvalidPreparedStmt(qErr) {
				h.evict(key, stmt)
			}
			logger.Warnf("prepared statement query failed for key [%v], falling back to unprepared query: %s", key, qErr)
		}
	} else if ctx.Err() != nil || errors.Is(err, errPreparedStmtHolderClosed) {
		return nil, err
	} else {
		logger.Warnf("failed preparing statement for key [%v], falling back to unprepared query: %s", key, err)
	}

	// Fall back to an unprepared, uncached query if preparing or executing
	// the cached statement fails (e.g. the driver does not support
	// prepared statements, or the cached statement was invalidated).
	return db.QueryContext(ctx, query, args...)
}

func (h *preparedStmtHolder[K]) getOrPrepare(ctx context.Context, db *sql.DB, key K, query string) (*sql.Stmt, error) {
	if h.closed.Load() {
		return nil, errPreparedStmtHolderClosed
	}
	if v, ok := h.stmts.Load(key); ok {
		return v.(*sql.Stmt), nil
	}

	h.mutex.Lock()
	defer h.mutex.Unlock()
	if h.closed.Load() {
		return nil, errPreparedStmtHolderClosed
	}
	// re-check: another goroutine may have prepared it while we waited
	if v, ok := h.stmts.Load(key); ok {
		return v.(*sql.Stmt), nil
	}
	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	h.stmts.Store(key, stmt)

	return stmt, nil
}

// evict removes stmt from the cache, but only if it is still the statement
// cached under key - a concurrent caller may already have replaced it, and
// closing that one would break queries that are working fine.
//
// Closing does not disturb result sets that are already open: database/sql
// defers the underlying close until the last dependent Rows is closed. It is
// not, however, invisible to concurrent callers - a goroutine that loaded this
// same *sql.Stmt before the eviction and calls QueryContext after it gets
// "sql: statement is closed" and drops to the unprepared fallback. That is
// acceptable here (the fallback returns correct results, and eviction only
// happens for a statement already established as unusable) but it is a
// degradation, not a no-op, which is another reason to evict narrowly.
func (h *preparedStmtHolder[K]) evict(key K, stmt *sql.Stmt) {
	if !h.stmts.CompareAndDelete(key, stmt) {
		return
	}
	if err := stmt.Close(); err != nil {
		logger.Warnf("failed closing evicted prepared statement for key [%v]: %s", key, err)
	}
}

func (h *preparedStmtHolder[K]) Count() int {
	count := 0
	h.stmts.Range(func(_, _ any) bool {
		count++

		return true
	})

	return count
}

func (h *preparedStmtHolder[K]) Close() error {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	h.closed.Store(true)

	var firstErr error
	h.stmts.Range(func(key, v any) bool {
		if err := v.(*sql.Stmt).Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		h.stmts.Delete(key)

		return true
	})

	return firstErr
}
