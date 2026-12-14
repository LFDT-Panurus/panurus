/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	drivercommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/multiplexed"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate/migratetest"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/postgres"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSteps checks the steps of every store against the golden files: a released step must not
// change. Run it with FSC_UPDATE_STEPS=1 to record the steps that a change adds.
func TestSteps(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Schemas() {
		file := "postgres-" + strings.TrimPrefix(s.Store, "panurus-") + ".steps"
		seen[file] = true
		t.Run(s.Store, func(t *testing.T) {
			migratetest.CheckSteps(t, filepath.Join("testdata", "steps", file), s.Steps)
		})
	}

	// A golden file of a store that Schemas no longer lists would hide a removed store.
	entries, err := os.ReadDir(filepath.Join("testdata", "steps"))
	require.NoError(t, err)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "postgres-") {
			assert.True(t, seen[e.Name()], "golden file %s has no store in Schemas", e.Name())
		}
	}
}

func versionedCfg(pgConnStr, name string, skipCreateTable bool) *mock.ConfigProvider {
	return multiplexed.MockTypeConfig(fscPostgres.Persistence, fscPostgres.Config{
		DataSource:      pgConnStr,
		TablePrefix:     name,
		MaxOpenConns:    10,
		SkipCreateTable: skipCreateTable,
	})
}

// storeOpener opens one store of a driver, with the TMS parameters the tests use.
type storeOpener struct {
	name string
	open func(d driver.Driver) error
}

// openers lists every store of the driver. The token store comes first: the token lock schema
// references the tokens table, and the wallet schema the identity configurations, which the wallet
// provider opens by itself.
func openers() []storeOpener {
	p := []string{"n", "c", "ns"}
	discard := func(_ any, err error) error { return err }

	return []storeOpener{
		{"tokens", func(d driver.Driver) error { return discard(d.NewToken("", p...)) }},
		{"token locks", func(d driver.Driver) error { return discard(d.NewTokenLock("", p...)) }},
		{"identity", func(d driver.Driver) error { return discard(d.NewIdentity("", p...)) }},
		{"wallet", func(d driver.Driver) error { return discard(d.NewWallet("", p...)) }},
		{"keystore", func(d driver.Driver) error { return discard(d.NewKeyStore("", p...)) }},
		{"owner transactions", func(d driver.Driver) error { return discard(d.NewOwnerTransaction("", p...)) }},
		{"audit transactions", func(d driver.Driver) error { return discard(d.NewAuditTransaction("", p...)) }},
		{"endorser", func(d driver.Driver) error { return discard(d.NewEndorser("", p...)) }},
	}
}

func openDatabase(t *testing.T, pgConnStr string) *sql.DB {
	t.Helper()

	db, err := sql.Open("pgx", pgConnStr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	return db
}

// TestStoresAreVersioned checks that opening a store records the version of its schema in the
// versions table, which is what makes `node migrate` and skipCreateTable see the store, and that
// the steps of the stores with a notifier install its trigger.
func TestStoresAreVersioned(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	d := NewDriver(versionedCfg(pgConnStr, "ver", false))
	for _, o := range openers() {
		require.NoError(t, o.open(d), o.name)
	}

	tables, err := sqlcommon.GetTableNames("ver", "n", "c", "ns")
	require.NoError(t, err)
	auditTables, err := sqlcommon.GetTableNames("ver", "n", "c", "ns", "aud")
	require.NoError(t, err)

	db := openDatabase(t, pgConnStr)
	rows, err := db.QueryContext(t.Context(), "SELECT store, version FROM ver_schema_versions")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	versions := map[string]int{}
	for rows.Next() {
		var store string
		var version int
		require.NoError(t, rows.Scan(&store, &version))
		versions[store] = version
	}
	require.NoError(t, rows.Err())

	assert.Equal(t, map[string]int{
		tables.Tokens:                 5, // the last steps install and upgrade the trigger
		tables.TokenLocks:             3,
		tables.IdentityConfigurations: 5, // the last steps install and upgrade the trigger
		tables.Wallets:                3,
		tables.KeyStore:               1,
		tables.Transactions:           5, // the last steps install and upgrade the trigger
		auditTables.Transactions:      3,
		tables.Validations:            3,
	}, versions)

	// The triggers exist without any subscription: the steps installed them.
	for _, table := range []string{tables.Tokens, tables.IdentityConfigurations, tables.Requests} {
		var n int
		require.NoError(t, db.QueryRowContext(t.Context(),
			"SELECT count(*) FROM pg_trigger WHERE tgname = $1", "trigger_"+strings.ToLower(table)).Scan(&n))
		assert.Equal(t, 1, n, "trigger of %s", table)
	}
}

// TestSkipCreateTableFailsOnMissingAndStaleSchema checks that a node that must not run DDL fails
// to open a store whose schema is missing or stale, naming the pending steps, and opens it once
// the steps have run.
func TestSkipCreateTableFailsOnMissingAndStaleSchema(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	// Missing: the database is empty.
	for _, o := range openers() {
		err := o.open(NewDriver(versionedCfg(pgConnStr, "skipmissing", true)))
		require.ErrorIs(t, err, migrate.ErrPending, o.name)
		assert.Contains(t, err.Error(), "step 1 [create tables]", o.name)
	}

	// Stale: the database was last migrated by a binary that knew only step 1 of each store.
	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(pgConnStr, "skipstale", false))), o.name)
	}
	db := openDatabase(t, pgConnStr)
	_, err := db.ExecContext(t.Context(), "UPDATE skipstale_schema_versions SET version = 1 WHERE version > 1")
	require.NoError(t, err)
	for _, o := range openers() {
		if o.name == "keystore" {
			continue // one step only
		}
		err := o.open(NewDriver(versionedCfg(pgConnStr, "skipstale", true)))
		require.ErrorIs(t, err, migrate.ErrPending, o.name)
		assert.Contains(t, err.Error(), "step 2", o.name)
	}

	// Migrated.
	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(pgConnStr, "skipstale", false))), o.name)
	}
	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(pgConnStr, "skipstale", true))), o.name)
	}
}

// createLegacyTokenLocks creates the schema of an earlier release, with created_at as TIMESTAMP, and
// one token with one lock in it. It returns the table names.
func createLegacyTokenLocks(t *testing.T, db *sql.DB, prefix string) sqlcommon.TableNames {
	t.Helper()

	tables, err := sqlcommon.GetTableNames(prefix, "n", "c", "ns")
	require.NoError(t, err)

	// The earlier release: the schema script, with the old type of created_at.
	tokenStore, err := NewTokenStoreWithNotifier(&drivercommon.RWDB{}, tables, nil)
	require.NoError(t, err)
	script := tokenStore.TokenStore.GetSchema()
	require.Contains(t, script, "created_at TIMESTAMPTZ NOT NULL")
	script = strings.ReplaceAll(script, "created_at TIMESTAMPTZ NOT NULL", "created_at TIMESTAMP NOT NULL")
	_, err = db.ExecContext(t.Context(), script)
	require.NoError(t, err)
	//nolint:gosec // the table names come from GetTableNames
	_, err = db.ExecContext(t.Context(), "INSERT INTO "+tables.Tokens+
		" (tx_id, idx, amount, token_type, quantity, owner_raw, owner_type, owner_identity, ledger, ledger_metadata, stored_at)"+
		" VALUES ('tx1', 0, 1, 'USD', '0x1', 'o', 't', 'i', 'l', 'm', now())")
	require.NoError(t, err)
	//nolint:gosec // the table names come from GetTableNames
	_, err = db.ExecContext(t.Context(), "INSERT INTO "+tables.TokenLocks+" (tx_id, idx, consumer_tx_id, created_at) VALUES ('tx1', 0, 'c1', '2026-01-02 03:04:05')")
	require.NoError(t, err)

	return tables
}

// TestMigrationConvertsTokenLocksTimestamp checks that a token_locks table that an earlier release
// created with created_at TIMESTAMP gets TIMESTAMPTZ, and keeps the values it held, read as UTC.
func TestMigrationConvertsTokenLocksTimestamp(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	db := openDatabase(t, pgConnStr)
	tables := createLegacyTokenLocks(t, db, "tsz")

	require.NoError(t, openers()[0].open(NewDriver(versionedCfg(pgConnStr, "tsz", false))))
	require.NoError(t, openers()[1].open(NewDriver(versionedCfg(pgConnStr, "tsz", false))))

	var dataType string
	require.NoError(t, db.QueryRowContext(t.Context(),
		"SELECT data_type FROM information_schema.columns WHERE table_name = $1 AND column_name = 'created_at'", tables.TokenLocks).Scan(&dataType))
	assert.Equal(t, "timestamp with time zone", dataType)

	var createdAt time.Time
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT created_at FROM "+tables.TokenLocks+" WHERE tx_id = 'tx1'").Scan(&createdAt))
	assert.True(t, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Equal(createdAt), "created_at is %s", createdAt)
}

// TestMigrationGivesUpWhenTokenLocksIsHeld checks that the conversion of created_at does not queue
// behind a transaction that holds token_locks: it fails after the lock timeout, rolls back, leaves
// the column as it was, and succeeds once the table is free.
func TestMigrationGivesUpWhenTokenLocksIsHeld(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	db := openDatabase(t, pgConnStr)
	tables := createLegacyTokenLocks(t, db, "tszlock")

	// A long transaction that reads the table: it conflicts with ACCESS EXCLUSIVE.
	holder, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	_, err = holder.ExecContext(t.Context(), "LOCK TABLE "+tables.TokenLocks+" IN ACCESS SHARE MODE")
	require.NoError(t, err)

	start := time.Now()
	err = openers()[0].open(NewDriver(versionedCfg(pgConnStr, "tszlock", false)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lock timeout")
	assert.Less(t, time.Since(start), 30*time.Second, "the step must give up, not wait for the holder")

	columnType := func() string {
		var dataType string
		require.NoError(t, db.QueryRowContext(t.Context(),
			"SELECT data_type FROM information_schema.columns WHERE table_name = $1 AND column_name = 'created_at'", tables.TokenLocks).Scan(&dataType))

		return dataType
	}
	assert.Equal(t, "timestamp without time zone", columnType(), "a failed step rolls back")

	require.NoError(t, holder.Rollback())
	require.NoError(t, openers()[0].open(NewDriver(versionedCfg(pgConnStr, "tszlock", false))))
	assert.Equal(t, "timestamp with time zone", columnType())
}

// TestNotifiersRunNoDDL checks that the stores that the driver builds leave the installation of
// the notification triggers to their steps: a notifier that installed them at its first
// subscription would run DDL on a node that must not.
func TestNotifiersRunNoDDL(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	d := NewDriver(versionedCfg(pgConnStr, "nddl", false))
	tokens, err := d.NewToken("", "n", "c", "ns")
	require.NoError(t, err)
	owner, err := d.NewOwnerTransaction("", "n", "c", "ns")
	require.NoError(t, err)
	identity, err := d.NewIdentity("", "n", "c", "ns")
	require.NoError(t, err)

	assert.Nil(t, tokens.(*TokenStore).notifier.ensureSchema)
	assert.Nil(t, owner.(*TransactionStore).notifier.ensureSchema)
	assert.Nil(t, identity.(*IdentityStore).notifier.ensureSchema)
}

// TestConcurrentPrefixesShareTriggerFunctions checks that persistences with different table
// prefixes on one database can open at once. The notification functions are named without the
// prefix, so the trigger steps of the prefixes replace the same functions and must serialize.
func TestConcurrentPrefixesShareTriggerFunctions(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	const prefixes = 8
	errs := make(chan error, prefixes)
	start := make(chan struct{})
	for i := range prefixes {
		go func() {
			d := NewDriver(versionedCfg(pgConnStr, "conc"+"abcdefgh"[i:i+1], false))
			<-start
			for _, o := range openers() {
				if err := o.open(d); err != nil {
					errs <- errors.Wrapf(err, "prefix %d, %s", i, o.name)

					return
				}
			}
			errs <- nil
		}()
	}
	close(start)
	for range prefixes {
		require.NoError(t, <-errs)
	}
}

// externalSchemaCfg is a configuration with token.storage.schemaManagement set to external.
type externalSchemaCfg struct{ *mock.ConfigProvider }

func (c externalSchemaCfg) IsSet(key string) bool {
	return key == sqlcommon.ConfigKeySchemaManagement || c.ConfigProvider.IsSet(key)
}

func (c externalSchemaCfg) UnmarshalKey(key string, rawVal any) error {
	if key == sqlcommon.ConfigKeySchemaManagement {
		*rawVal.(*string) = sqlcommon.SchemaManagementExternal

		return nil
	}

	return c.ConfigProvider.UnmarshalKey(key, rawVal)
}

// invalidSchemaCfg is a node configuration with an invalid schemaManagement value.
type invalidSchemaCfg struct{ *mock.ConfigProvider }

func (c invalidSchemaCfg) IsSet(key string) bool {
	return key == sqlcommon.ConfigKeySchemaManagement || c.ConfigProvider.IsSet(key)
}

func (c invalidSchemaCfg) UnmarshalKey(key string, rawVal any) error {
	if key == sqlcommon.ConfigKeySchemaManagement {
		*rawVal.(*string) = "External"

		return nil
	}

	return c.ConfigProvider.UnmarshalKey(key, rawVal)
}

// TestInvalidSchemaManagementFailsClosed checks that an unknown schemaManagement value stops every
// store from opening and creates nothing, rather than falling back to a managed schema.
func TestInvalidSchemaManagementFailsClosed(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()
	db := openDatabase(t, pgConnStr)

	for _, o := range openers() {
		err := o.open(NewDriver(invalidSchemaCfg{versionedCfg(pgConnStr, "bad", false)}))
		require.ErrorIs(t, err, sqlcommon.ErrInvalidSchemaManagement, o.name)
	}

	var tables int
	require.NoError(t, db.QueryRowContext(t.Context(),
		"SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()").Scan(&tables))
	assert.Zero(t, tables)
}

// TestExternalSchemaRunsNoDDL checks that with an external schema the stores create no table, no
// index, no function, no trigger and no version row, with and without skipCreateTable, and that the
// audit store tells the auditor locker.
func TestExternalSchemaRunsNoDDL(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()
	db := openDatabase(t, pgConnStr)

	for _, skip := range []bool{false, true} {
		for _, o := range openers() {
			err := o.open(NewDriver(externalSchemaCfg{versionedCfg(pgConnStr, "ext", skip)}))
			require.NotErrorIs(t, err, migrate.ErrPending, o.name)
		}
	}

	var objects int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema())
		+ (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = current_schema())
		+ (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal)`).Scan(&objects))
	assert.Zero(t, objects, "an external schema must create nothing, not even the versions table")

	s, err := NewDriver(externalSchemaCfg{versionedCfg(pgConnStr, "ext", false)}).NewAuditTransaction("")
	require.NoError(t, err)
	ats, ok := s.(*AuditTransactionStore)
	require.True(t, ok)
	assert.True(t, ats.ExternalSchema())
}
