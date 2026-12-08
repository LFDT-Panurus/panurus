/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package locker_test

import (
	"database/sql"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubReplicaID struct{ id string }

func (s stubReplicaID) ID() string { return s.id }

// writeDBOnly satisfies locker.WriteDBProvider but not driver.AuditTransactionStore.
type writeDBOnly struct{}

func (writeDBOnly) WriteDB() *sql.DB { return nil }

func TestNewFromConfig_MemoryBackends(t *testing.T) {
	// the memory backend has no owner concept, so an empty replica id must
	// keep working — the owner requirement is postgres-only
	for _, backend := range []locker.Backend{locker.BackendMemory, ""} {
		t.Run(string(backend), func(t *testing.T) {
			l, err := locker.NewFromConfig(locker.Config{Backend: backend}, nil, stubReplicaID{id: ""})
			require.NoError(t, err)
			assert.NotNil(t, l)
		})
	}
}

func TestNewFromConfig_DefaultConfigIsMemory(t *testing.T) {
	cfg := locker.DefaultConfig()
	assert.Equal(t, locker.BackendMemory, cfg.Backend)

	l, err := locker.NewFromConfig(cfg, nil, stubReplicaID{id: ""})
	require.NoError(t, err)
	assert.NotNil(t, l)
}

func TestNewFromConfig_UnknownBackend(t *testing.T) {
	l, err := locker.NewFromConfig(locker.Config{Backend: "nosuchbackend"}, nil, stubReplicaID{id: "r1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown locker backend")
	assert.Nil(t, l)
}

func TestNewFromConfig_PostgresRequiresSQLStore(t *testing.T) {
	cfg := locker.Config{Backend: locker.BackendPostgres}

	// a store exposing no *sql.DB
	l, err := locker.NewFromConfig(cfg, struct{}{}, stubReplicaID{id: "r1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "WriteDBProvider")
	assert.Nil(t, l)

	// a store exposing a *sql.DB but not an AuditTransactionStore
	l, err = locker.NewFromConfig(cfg, writeDBOnly{}, stubReplicaID{id: "r1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AuditTransactionStore")
	assert.Nil(t, l)
}

// sqlAuditStore is a minimal SQL-backed audit store. Only WriteDB,
// PrefixedTableName and SkipCreateTable are implemented.
type sqlAuditStore struct {
	dbdriver.AuditTransactionStore
	db   *sql.DB
	skip bool
}

func (s sqlAuditStore) WriteDB() *sql.DB                     { return s.db }
func (s sqlAuditStore) PrefixedTableName(name string) string { return "fsc_" + name }
func (s sqlAuditStore) SkipCreateTable() bool                { return s.skip }

func TestNewFromConfig_PostgresHonoursStoreSkipCreateTable(t *testing.T) {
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

		l, err := locker.NewFromConfig(cfg, sqlAuditStore{db: db, skip: true}, stubReplicaID{id: "r1"})
		require.ErrorIs(t, err, migrate.ErrPending)
		assert.Nil(t, l)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no skip", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// Without skip the migration starts: it fails here on the first statement.
		mock.ExpectQuery(versionsLookup).WillReturnError(errors.New("stop"))

		l, err := locker.NewFromConfig(cfg, sqlAuditStore{db: db}, stubReplicaID{id: "r1"})
		require.ErrorContains(t, err, "failed to prepare the auditor eid lease table")
		assert.Nil(t, l)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// migratingAuditStore is a SQL audit store that reports the persistence configuration.
type migratingAuditStore struct {
	sqlAuditStore
}

func (migratingAuditStore) TablePrefix() string { return "pfx" }

func (migratingAuditStore) MigrateOptions() []migrate.Option {
	return []migrate.Option{migrate.WithNode("node1")}
}

// TestNewFromConfig_PostgresVersionsTheLeaseTableInThePersistencePrefix checks that the locker
// takes the table prefix of the store, so that its lease table is versioned where node migrate
// looks for it.
func TestNewFromConfig_PostgresVersionsTheLeaseTableInThePersistencePrefix(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT to_regclass($1) IS NOT NULL")).WithArgs("pfx_schema_versions").
		WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(false))

	_, err = locker.NewFromConfig(locker.Config{Backend: locker.BackendPostgres},
		migratingAuditStore{sqlAuditStore{db: db, skip: true}}, stubReplicaID{id: "r1"})
	require.ErrorIs(t, err, migrate.ErrPending)
	require.NoError(t, mock.ExpectationsWereMet())
}

// externalAuditStore is a SQL audit store whose DDL is managed outside Panurus.
type externalAuditStore struct {
	sqlAuditStore
}

func (externalAuditStore) ExternalSchema() bool { return true }

// TestNewFromConfig_PostgresHonoursAnExternalSchema checks that the locker takes the external
// schema mode of the store and then runs no statement, even when the store says skipCreateTable.
func TestNewFromConfig_PostgresHonoursAnExternalSchema(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	l, err := locker.NewFromConfig(locker.Config{Backend: locker.BackendPostgres},
		externalAuditStore{sqlAuditStore{db: db, skip: true}}, stubReplicaID{id: "r1"})
	require.NoError(t, err)
	assert.NotNil(t, l)
	require.NoError(t, mock.ExpectationsWereMet())
}
