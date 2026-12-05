/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"database/sql"
	"testing"
	"time"

	dbtest2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/dbtest"
	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/multiplexed"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/postgres"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func queryTimeoutCfg(pgConnStr, name string, timeout time.Duration) *mock.ConfigProvider {
	return multiplexed.MockTypeConfig(fscPostgres.Persistence, fscPostgres.Config{
		DataSource:   pgConnStr,
		TablePrefix:  name,
		MaxOpenConns: 10,
		QueryTimeout: timeout,
	})
}

// TestQueryTimeoutReachesEveryStore checks that the persistence queryTimeout reaches the
// store the driver builds, for every store type. Config.Opts does not carry the timeout, so the
// driver has to copy it to the RWDB itself.
func TestQueryTimeoutReachesEveryStore(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	const timeout = 7 * time.Second
	dbtest2.QueryTimeoutTest(t, NewDriver(queryTimeoutCfg(pgConnStr, "qt", timeout)), timeout)
	dbtest2.QueryTimeoutTest(t, NewDriver(queryTimeoutCfg(pgConnStr, "qtzero", 0)), 0)
}

// TestQueryTimeoutBoundsBlockedStatements checks that statements blocked by a lock on the table
// fail at the queryTimeout instead of waiting for the lock.
func TestQueryTimeoutBoundsBlockedStatements(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	d := NewDriver(queryTimeoutCfg(pgConnStr, "qtblock", 500*time.Millisecond))
	keys, err := d.NewKeyStore("", "n", "c", "ns")
	require.NoError(t, err)
	claims, err := d.NewAuditTransaction("", "n", "c", "ns")
	require.NoError(t, err)

	tables, err := sqlcommon.GetTableNames("qtblock", "n", "c", "ns")
	require.NoError(t, err)
	auditTables, err := sqlcommon.GetTableNames("qtblock", "n", "c", "ns", "aud")
	require.NoError(t, err)

	// Another session holds exclusive locks on the tables.
	raw, err := sql.Open("pgx", pgConnStr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	tx, err := raw.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	for _, table := range []string{tables.KeyStore, auditTables.Requests} {
		_, err = tx.ExecContext(t.Context(), "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
		require.NoError(t, err)
	}

	start := time.Now()
	require.Error(t, keys.Put("k", "v"))
	assert.Less(t, time.Since(start), 10*time.Second, "KeyStore.Put must stop at the queryTimeout")

	start = time.Now()
	err = claims.ReleaseRecoveryClaim(t.Context(), "tx1", "owner", "")
	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second, "the recovery claim statements must stop at the queryTimeout")
}
