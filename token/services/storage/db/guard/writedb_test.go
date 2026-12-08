/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard_test

import (
	"database/sql"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/guard"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/stretchr/testify/require"
)

type fakeSQLAuditTxStore struct {
	fakeAuditTxStore
	db *sql.DB
}

func (f *fakeSQLAuditTxStore) WriteDB() *sql.DB { return f.db }

func TestWrapAuditTransactionKeepsWriteDB(t *testing.T) {
	db := &sql.DB{}
	wrapped := guard.WrapAuditTransaction(&fakeSQLAuditTxStore{db: db}, guard.DefaultPolicy())

	p, ok := wrapped.(locker.WriteDBProvider)
	require.True(t, ok, "guarded SQL audit store must still expose WriteDB")
	require.Same(t, db, p.WriteDB())
}

func TestWrapAuditTransactionWithoutWriteDB(t *testing.T) {
	wrapped := guard.WrapAuditTransaction(&fakeAuditTxStore{}, guard.DefaultPolicy())

	_, ok := wrapped.(locker.WriteDBProvider)
	require.False(t, ok, "a non-SQL audit store must not gain WriteDB")
}

// fakeSkipSQLAuditTxStore is a SQL audit store that also reports skipCreateTable.
type fakeSkipSQLAuditTxStore struct {
	fakeSQLAuditTxStore
	skip bool
}

func (f *fakeSkipSQLAuditTxStore) PrefixedTableName(name string) string { return "fsc_" + name }
func (f *fakeSkipSQLAuditTxStore) SkipCreateTable() bool                { return f.skip }

type stubReplicaID struct{}

func (stubReplicaID) ID() string { return "r1" }

func TestWrapAuditTransactionKeepsSkipCreateTable(t *testing.T) {
	for _, skip := range []bool{true, false} {
		wrapped := guard.WrapAuditTransaction(&fakeSkipSQLAuditTxStore{skip: skip}, guard.DefaultPolicy())

		p, ok := wrapped.(locker.SkipCreateTableProvider)
		require.True(t, ok, "guarded SQL audit store must expose SkipCreateTable")
		require.Equal(t, skip, p.SkipCreateTable())
	}
}

func TestWrapAuditTransactionSkipCreateTableDefault(t *testing.T) {
	wrapped := guard.WrapAuditTransaction(&fakeSQLAuditTxStore{}, guard.DefaultPolicy())

	p, ok := wrapped.(locker.SkipCreateTableProvider)
	require.True(t, ok)
	require.False(t, p.SkipCreateTable(), "a store without the flag keeps the locker default")
}

// TestGuardedStoreLockerSkipCreateTable builds the locker from a guarded store,
// as auditdb does in production.
func TestGuardedStoreLockerSkipCreateTable(t *testing.T) {
	cfg := locker.Config{Backend: locker.BackendPostgres}
	versionsLookup := regexp.QuoteMeta("SELECT to_regclass($1) IS NOT NULL")

	t.Run("skip", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// The versions table does not exist, so the steps of the lease table are pending. sqlmock
		// fails any statement that is not expected, so no DDL may run against the store's database.
		mock.ExpectQuery(versionsLookup).WithArgs("fsc_schema_versions").
			WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(false))

		store := &fakeSkipSQLAuditTxStore{db: db, skip: true}
		_, err = locker.NewFromConfig(cfg, guard.WrapAuditTransaction(store, guard.DefaultPolicy()), stubReplicaID{})
		require.ErrorIs(t, err, migrate.ErrPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no skip", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Without skip the migration starts: it fails here on the first statement.
		mock.ExpectQuery(versionsLookup).WillReturnError(errors.New("stop"))

		store := &fakeSkipSQLAuditTxStore{db: db}
		_, err = locker.NewFromConfig(cfg, guard.WrapAuditTransaction(store, guard.DefaultPolicy()), stubReplicaID{})
		require.ErrorContains(t, err, "failed to prepare the auditor eid lease table")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// fakePersistenceAuditTxStore is a SQL audit store that reports the persistence configuration the
// locker needs.
type fakePersistenceAuditTxStore struct {
	fakeSQLAuditTxStore
}

func (f *fakePersistenceAuditTxStore) ExternalSchema() bool        { return true }
func (f *fakePersistenceAuditTxStore) QueryTimeout() time.Duration { return 7 * time.Second }
func (f *fakePersistenceAuditTxStore) TablePrefix() string         { return "pfx" }
func (f *fakePersistenceAuditTxStore) MigrateOptions() []migrate.Option {
	return []migrate.Option{migrate.WithNode("n1")}
}

// TestWrapAuditTransactionKeepsPersistenceConfig checks that the guard keeps the queryTimeout, the
// table prefix and the migration options of the store visible to the locker.
func TestWrapAuditTransactionKeepsPersistenceConfig(t *testing.T) {
	wrapped := guard.WrapAuditTransaction(&fakePersistenceAuditTxStore{}, guard.DefaultPolicy())

	qt, ok := wrapped.(locker.QueryTimeoutProvider)
	require.True(t, ok, "guarded SQL audit store must expose QueryTimeout")
	require.Equal(t, 7*time.Second, qt.QueryTimeout())

	mp, ok := wrapped.(locker.MigrationProvider)
	require.True(t, ok, "guarded SQL audit store must expose the migration configuration")
	require.Equal(t, "pfx", mp.TablePrefix())
	require.Len(t, mp.MigrateOptions(), 1)

	es, ok := wrapped.(locker.ExternalSchemaProvider)
	require.True(t, ok, "guarded SQL audit store must expose ExternalSchema")
	require.True(t, es.ExternalSchema())

	// A store that reports none keeps the defaults: no deadline, the default prefix, no options.
	plain := guard.WrapAuditTransaction(&fakeSQLAuditTxStore{}, guard.DefaultPolicy())
	require.Zero(t, plain.(locker.QueryTimeoutProvider).QueryTimeout())
	require.Empty(t, plain.(locker.MigrationProvider).TablePrefix())
	require.Empty(t, plain.(locker.MigrationProvider).MigrateOptions())
	require.False(t, plain.(locker.ExternalSchemaProvider).ExternalSchema())
}
