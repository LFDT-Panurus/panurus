/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"context"
	"database/sql"
	"path"
	"testing"
	"time"

	dbtest2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/dbtest"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/multiplexed"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queryTimeoutCfg is sqliteCfg with a queryTimeout and a long busy_timeout, so that a statement
// blocked by another writer waits much longer than the queryTimeout unless the latter applies.
func queryTimeoutCfg(dir, name string, timeout time.Duration) *mock.ConfigProvider {
	return multiplexed.MockTypeConfig(fscSqlite.Persistence, fscSqlite.Config{
		DataSource:   sqliteDataSource(path.Join(dir, "db.sqlite"), "_pragma=busy_timeout(60000)"),
		TablePrefix:  name,
		MaxOpenConns: 10,
		QueryTimeout: timeout,
	})
}

// TestQueryTimeoutReachesEveryStore checks that the persistence queryTimeout reaches the
// store the driver builds, for every store type.
func TestQueryTimeoutReachesEveryStore(t *testing.T) {
	const timeout = 7 * time.Second

	dbtest2.QueryTimeoutTest(t, NewDriver(queryTimeoutCfg(t.TempDir(), "qt", timeout)), timeout)
}

// TestQueryTimeoutZeroByDefault checks that an unset queryTimeout adds no deadline.
func TestQueryTimeoutZeroByDefault(t *testing.T) {
	dbtest2.QueryTimeoutTest(t, NewDriver(queryTimeoutCfg(t.TempDir(), "qtzero", 0)), 0)
}

// TestQueryTimeoutBoundsBlockedWrite checks that a write blocked by another writer fails once the
// queryTimeout elapses, instead of waiting for the connection's busy_timeout (60s).
func TestQueryTimeoutBoundsBlockedWrite(t *testing.T) {
	const timeout = 300 * time.Millisecond

	dir := t.TempDir()
	d := NewDriver(queryTimeoutCfg(dir, "qtblock", timeout))
	store, err := d.NewToken("", "n", "c", "ns")
	require.NoError(t, err)
	keys, err := d.NewKeyStore("", "n", "c", "ns")
	require.NoError(t, err)

	// Another connection takes the write lock of the database file and keeps it.
	blocker, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite")+"?_pragma=busy_timeout(60000)")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, blocker.Close()) })
	conn, err := blocker.Conn(t.Context())
	require.NoError(t, err)
	_, err = conn.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		assert.NoError(t, conn.Close())
	})

	start := time.Now()
	err = store.StorePublicParams(t.Context(), []byte("pp"))
	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second, "the write must stop at the queryTimeout, not at busy_timeout")

	start = time.Now()
	err = keys.Put("k", "v")
	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second, "KeyStore.Put has no context of its own, so it needs the queryTimeout")
}
