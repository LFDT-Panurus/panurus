/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres_test

import (
	"context"
	"testing"
	"time"

	lockerpostgres "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/postgres"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLocker_QueryTimeoutBoundsStatements checks that a statement blocked by a lock on the
// lease table fails at the configured QueryTimeout, instead of waiting for AcquireDeadline.
func TestLocker_QueryTimeoutBoundsStatements(t *testing.T) {
	db := startPostgres(t)
	table := "test_eid_lease_qt"
	cleanTable(t, db, table)
	t.Cleanup(func() { cleanTable(t, db, table) })

	l := newLocker(t, db, table, lockerpostgres.Config{
		TTL: 30 * time.Second, Heartbeat: 10 * time.Second, Owner: "owner-1",
		AcquireDeadline: 30 * time.Second,
		QueryTimeout:    500 * time.Millisecond,
	})

	// Another session holds an exclusive lock on the lease table.
	conn, err := db.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.ExecContext(t.Context(), "BEGIN")
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") })

	start := time.Now()
	err = l.AcquireLocks(t.Context(), "anchor1", "alice")
	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second, "AcquireLocks must stop at the queryTimeout, not at AcquireDeadline")

	// AssertLocksHeld has no session for the anchor, so it runs no statement; ReleaseLocks
	// deletes under its own releaseTimeout and the queryTimeout, whichever is shorter.
	start = time.Now()
	l.ReleaseLocks(t.Context(), "anchor1")
	assert.Less(t, time.Since(start), 4*time.Second, "ReleaseLocks must stop at the queryTimeout")
}
