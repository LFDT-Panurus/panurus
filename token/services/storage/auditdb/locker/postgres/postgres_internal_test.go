/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/errs"
	pgcond "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/postgres"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBuildAcquireQuery_ConflictRequiresOwnerAndAnchor pins the conflict clause
// of the acquire upsert. owner is a per-replica constant, so matching on it
// alone let one node's audits of two different anchors overwrite each other's
// live lease for a shared enrollment ID; the anchor must be compared too.
//
// This assertion is deliberately on the generated SQL: it is the whole fix, and
// it runs without a database.
func TestBuildAcquireQuery_ConflictRequiresOwnerAndAnchor(t *testing.T) {
	p := &Locker{table: "tbl", cfg: Config{Owner: "owner-1", TTL: 30 * time.Second}}

	query, args := p.buildAcquireQuery("anchor1", []string{"alice", "bob"})

	require.Contains(t, query, "ON CONFLICT (eid) DO UPDATE")
	assert.Contains(t, query, "(tbl.owner = excluded.owner) AND (tbl.anchor = excluded.anchor)",
		"a lease may only be refreshed by the same owner AND the same anchor")
	assert.Contains(t, query, "tbl.expires_at < NOW()", "an expired lease must still be claimable")
	assert.Contains(t, query, "RETURNING eid")
	assert.Equal(t, []any{"anchor1", "owner-1", "30000 milliseconds", "alice", "bob"}, args)
}

func TestTTLInterval_FormatsAsMilliseconds(t *testing.T) {
	tests := []struct {
		ttl  time.Duration
		want string
	}{
		{ttl: 5 * time.Second, want: "5000 milliseconds"},
		{ttl: time.Minute, want: "60000 milliseconds"},
		{ttl: 90 * time.Second, want: "90000 milliseconds"},
		{ttl: 2 * time.Minute, want: "120000 milliseconds"},
	}
	for _, tc := range tests {
		p := &Locker{table: "tbl", cfg: Config{Owner: "o", TTL: tc.ttl}}
		assert.Equal(t, tc.want, p.ttlInterval())
		_, args := p.buildAcquireQuery("a1", []string{"e1"})
		assert.Equal(t, tc.want, args[2])
	}
}

func TestNew_TableValidation(t *testing.T) {
	db, err := sql.Open("pgx", "postgres://user:pass@127.0.0.1:1/none")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	for _, bad := range []string{"", "1starts_with_digit", "tbl; DROP TABLE users", "tbl-name", "a.b", "tbl name"} {
		t.Run("reject_"+bad, func(t *testing.T) {
			_, err := New(db, bad, Config{Owner: "o", ExternalSchema: true}, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "not a valid SQL identifier")
		})
	}

	l, err := New(db, "valid_table_1", Config{Owner: "o", ExternalSchema: true}, nil)
	require.NoError(t, err)
	require.NoError(t, l.Close())
}

func TestClose_CancelsActiveSessions(t *testing.T) {
	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())

	p := &Locker{
		sessions: map[string]*lockSession{
			"a1": {eIDs: []string{"e1"}, cancel: cancel1},
			"a2": {eIDs: []string{"e2"}, cancel: cancel2},
		},
	}

	require.NoError(t, p.Close())
	require.ErrorIs(t, ctx1.Err(), context.Canceled)
	require.ErrorIs(t, ctx2.Err(), context.Canceled)
	assert.Empty(t, p.sessions)

	// AcquireLocks after Close must be rejected.
	err := p.AcquireLocks(context.Background(), "a3", "e3")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "closed")
	assert.Empty(t, p.sessions)
}

func TestAssertLocksHeldInTx(t *testing.T) {
	var _ interface {
		AssertLocksHeldInTx(context.Context, *sql.Tx, string) error
	} = (*Locker)(nil)

	p := &Locker{
		table:    "eid_leases",
		cfg:      Config{Owner: "owner-1", TTL: 30 * time.Second},
		ci:       pgcond.NewConditionInterpreter(),
		sessions: make(map[string]*lockSession),
	}

	// No session for anchor is a no-op even with nil tx.
	require.NoError(t, p.AssertLocksHeldInTx(context.Background(), nil, "unknown"))

	// With an active session, nil tx must return an error.
	p.sessions["a1"] = &lockSession{eIDs: []string{"alice"}}
	err := p.AssertLocksHeldInTx(context.Background(), nil, "a1")
	require.Error(t, err)

	// Verify generated fencing query orders by eid before FOR SHARE to avoid deadlocks.
	query, args := p.buildAssertLocksInTxQuery("a1")
	assert.Contains(t, query, "SELECT eid FROM eid_leases")
	assert.Contains(t, query, "ORDER BY eid ASC FOR SHARE")
	assert.Equal(t, []any{"a1", "owner-1"}, args)

	// Verify renewal query also locks rows in ORDER BY eid ASC order to avoid
	// AB-BA deadlocks with AssertLocksHeldInTx.
	renewQuery, renewArgs := p.buildRenewLeasesQuery("a1")
	assert.Contains(t, renewQuery, "ORDER BY eid ASC FOR UPDATE")
	assert.Equal(t, []any{"30000 milliseconds", "a1", "owner-1"}, renewArgs)

	// After Close, startSession must return false and both AssertLocksHeld
	// methods must fail closed with ErrLockNotHeld.
	require.NoError(t, p.Close())
	assert.False(t, p.startSession("a2", []string{"bob"}))
	require.ErrorIs(t, p.AssertLocksHeld(context.Background(), "a1"), errs.ErrLockNotHeld)
	require.ErrorIs(t, p.AssertLocksHeldInTx(context.Background(), nil, "a1"), errs.ErrLockNotHeld)
}

func TestPerAnchorSynchronization(t *testing.T) {
	p := &Locker{anchors: make(map[string]*anchorState)}

	var active atomic.Int32
	var maxConcurrent atomic.Int32
	var wg sync.WaitGroup

	for range 10 {
		wg.Go(func() {
			st := p.lockAnchor("same-anchor")
			cur := active.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			active.Add(-1)
			p.unlockAnchor("same-anchor", st)
		})
	}
	wg.Wait()

	assert.Equal(t, int32(1), maxConcurrent.Load(), "same anchor calls must be serialized")
	assert.Empty(t, p.anchors, "idle anchor state must be evicted")
}

func TestCloseWaitsForHeartbeatsAndSignalsCloseCh(t *testing.T) {
	p := &Locker{
		table:    "eid_leases",
		cfg:      Config{Owner: "owner-1", TTL: 30 * time.Second, Heartbeat: time.Hour},
		ci:       pgcond.NewConditionInterpreter(),
		sessions: make(map[string]*lockSession),
		anchors:  make(map[string]*anchorState),
	}

	closeCh := p.closedSignal()
	require.True(t, p.startSession("a1", []string{"alice"}))

	// Close must cancel heartbeats, close closeCh, and wait for heartbeatLoop exit.
	require.NoError(t, p.Close())
	select {
	case <-closeCh:
	default:
		t.Fatal("closeCh was not closed by Close()")
	}
	// Calling Close a second time must be idempotent and not panic on closing closeCh.
	require.NoError(t, p.Close())
}

// newHeartbeatLocker returns a Locker with a short heartbeat on a mocked database.
func newHeartbeatLocker(t *testing.T) (*Locker, sqlmock.Sqlmock) {
	t.Helper()
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	return &Locker{
		db:       db,
		table:    "eid_leases",
		cfg:      Config{Owner: "owner-1", TTL: 30 * time.Second, Heartbeat: 10 * time.Millisecond},
		ci:       pgcond.NewConditionInterpreter(),
		sessions: make(map[string]*lockSession),
		anchors:  make(map[string]*anchorState),
	}, dbMock
}

// TestHeartbeatRetriesAfterTransientFailure checks that one failed renewal does not end the
// heartbeat: the leases are valid until their TTL elapses, so the next tick must renew them.
func TestHeartbeatRetriesAfterTransientFailure(t *testing.T) {
	p, dbMock := newHeartbeatLocker(t)
	dbMock.ExpectExec("UPDATE eid_leases").WillReturnError(sql.ErrConnDone)
	dbMock.ExpectExec("UPDATE eid_leases").WillReturnResult(sqlmock.NewResult(0, 2))

	require.True(t, p.startSession("a1", []string{"alice", "bob"}))
	assert.Eventually(t, func() bool { return dbMock.ExpectationsWereMet() == nil },
		5*time.Second, 10*time.Millisecond, "the heartbeat must renew the leases after a failed renewal")

	require.NoError(t, p.Close())
}

// TestHeartbeatStopsWhenLeasesAreLost checks that the heartbeat ends by itself once a renewal
// finds that a lease is gone.
func TestHeartbeatStopsWhenLeasesAreLost(t *testing.T) {
	p, dbMock := newHeartbeatLocker(t)
	dbMock.ExpectExec("UPDATE eid_leases").WillReturnResult(sqlmock.NewResult(0, 1))

	require.True(t, p.startSession("a1", []string{"alice", "bob"}))
	stopped := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Error("the heartbeat must stop once the leases are lost")
	}
	require.NoError(t, dbMock.ExpectationsWereMet())

	require.NoError(t, p.Close())
}
