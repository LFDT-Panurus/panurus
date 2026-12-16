/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package locker_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/guard"
	sqlpostgres "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/postgres"
	fscDriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/migrate"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/postgres"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/postgres/postgrestest"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/storagetest"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func persistenceCfg(dataSource string, skip bool, timeout time.Duration) fscDriver.Config {
	return storagetest.MockTypeConfig(fscPostgres.Persistence, fscPostgres.Config{
		DataSource:      dataSource,
		TablePrefix:     "lockerp",
		MaxOpenConns:    10,
		SkipCreateTable: skip,
		QueryTimeout:    timeout,
	})
}

// TestPostgresLockerFollowsThePersistence checks, with the guard in between as in production, that
// the locker takes the table prefix, the migration options, skipCreateTable and queryTimeout of the
// persistence of the audit store: its lease table is versioned in the persistence's versions
// table, it is checked and not created under skipCreateTable, and its statements are bounded.
func TestPostgresLockerFollowsThePersistence(t *testing.T) {
	pg := postgrestest.DefaultConfig(postgrestest.WithDBName("test-locker-persistence"))
	terminate, _, err := postgrestest.StartPostgres(t.Context(), pg, nil)
	require.NoError(t, err)
	t.Cleanup(terminate)
	raw, err := sql.Open("pgx", pg.DataSource())
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })

	cfg := locker.Config{Backend: locker.BackendPostgres}
	cfg.Postgres.AcquireDeadline = 30 * time.Second
	build := func(skip bool, timeout time.Duration) (locker.Locker, error) {
		store, err := sqlpostgres.NewDriver(persistenceCfg(pg.DataSource(), skip, timeout)).NewAuditTransaction("", "n", "c", "ns")
		require.NoError(t, err)

		return locker.NewFromConfig(cfg, guard.WrapAuditTransaction(store, guard.DefaultPolicy()), stubReplicaID{id: "r1"})
	}
	var leaseTable string
	versions := func() map[string]int {
		rows, err := raw.QueryContext(t.Context(), "SELECT store, version FROM lockerp_schema_versions")
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		out := map[string]int{}
		for rows.Next() {
			var store string
			var version int
			require.NoError(t, rows.Scan(&store, &version))
			out[store] = version
		}
		require.NoError(t, rows.Err())

		return out
	}

	// Under skipCreateTable the lease table does not exist: the locker does not create it.
	// The audit store itself has to exist, so it is migrated by the first call.
	_, err = sqlpostgres.NewDriver(persistenceCfg(pg.DataSource(), false, 0)).NewAuditTransaction("", "n", "c", "ns")
	require.NoError(t, err)
	_, err = build(true, 0)
	require.ErrorIs(t, err, migrate.ErrPending)

	// Migrated: the lease table has a row of its own in the versions table of the persistence.
	l, err := build(false, 500*time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, l)
	for store, version := range versions() {
		if version == 2 && store != "" {
			// the lease table has two steps; the audit store's tables have three
			leaseTable = store
		}
	}
	require.NotEmpty(t, leaseTable, "the lease table has no row in the versions table: %v", versions())
	assert.Contains(t, leaseTable, "eid_leases")

	// Under skipCreateTable it now opens.
	_, err = build(true, 0)
	require.NoError(t, err)

	// A statement blocked by a lock on the lease table stops at the queryTimeout.
	conn, err := raw.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.ExecContext(t.Context(), "BEGIN")
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), "LOCK TABLE "+leaseTable+" IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") })

	start := time.Now()
	require.Error(t, l.AcquireLocks(t.Context(), "anchor1", "alice"))
	assert.Less(t, time.Since(start), 10*time.Second, "AcquireLocks must stop at the persistence queryTimeout, not at AcquireDeadline")
}
