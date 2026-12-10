/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"database/sql"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	common2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	drivercommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common/mock"
	mem "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/memory"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/multiplexed"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate/migratetest"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSteps checks the steps of every store against the golden files: a released step must not
// change. Run it with FSC_UPDATE_STEPS=1 to record the steps that a change adds.
func TestSteps(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Schemas() {
		file := "sqlite-" + strings.TrimPrefix(s.Store, "panurus-") + ".steps"
		seen[file] = true
		t.Run(s.Store, func(t *testing.T) {
			migratetest.CheckSteps(t, filepath.Join("testdata", "steps", file), s.Steps)
		})
	}

	// A golden file of a store that Schemas no longer lists would hide a removed store.
	entries, err := os.ReadDir(filepath.Join("testdata", "steps"))
	require.NoError(t, err)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "sqlite-") {
			assert.True(t, seen[e.Name()], "golden file %s has no store in Schemas", e.Name())
		}
	}
}

// versionedCfg is a SQLite persistence at dir with the table prefix name.
func versionedCfg(dir, name string, skipCreateTable bool) *mock.ConfigProvider {
	return multiplexed.MockTypeConfig(fscSqlite.Persistence, fscSqlite.Config{
		DataSource:      sqliteDataSource(path.Join(dir, "db.sqlite"), "_pragma=busy_timeout(20000)"),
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

// storeVersions returns the version recorded for each store in the versions table of prefix.
func storeVersions(t *testing.T, dir, prefix string) map[string]int {
	t.Helper()

	raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, raw.Close()) })
	rows, err := raw.QueryContext(t.Context(), "SELECT store, version FROM "+prefix+"_schema_versions") //nolint:gosec // the prefix is a constant of the test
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

	return versions
}

// TestStoresAreVersioned checks that opening a store records the version of its schema in the
// versions table, which is what makes `node migrate` and skipCreateTable see the store.
func TestStoresAreVersioned(t *testing.T) {
	dir := t.TempDir()
	d := NewDriver(versionedCfg(dir, "ver", false))
	for _, o := range openers() {
		require.NoError(t, o.open(d), o.name)
	}

	tables, err := common2.GetTableNames("ver", "n", "c", "ns")
	require.NoError(t, err)
	auditTables, err := common2.GetTableNames("ver", "n", "c", "ns", "aud")
	require.NoError(t, err)
	versions := storeVersions(t, dir, "ver")

	// Each store has its own row, named after its primary table. The audit stores have tables of
	// their own, so the owner and audit transaction stores do not share a row.
	want := map[string]int{
		tables.Tokens:                 3,
		tables.TokenLocks:             3,
		tables.IdentityConfigurations: 3,
		tables.Wallets:                3,
		tables.KeyStore:               1,
		tables.Transactions:           3,
		auditTables.Transactions:      3,
		tables.Validations:            3,
	}
	assert.Equal(t, want, versions)
}

// TestDriverWithoutConfigMigratesItsStores checks that a driver without configuration, as the
// in-memory driver is, versions its stores without reading a node id or a lock timeout.
func TestDriverWithoutConfigMigratesItsStores(t *testing.T) {
	d := NewDriver(nil)

	_, err := d.Token.Get(mem.Op.GetConfig("n", "c", "ns"))
	require.NoError(t, err)
	_, err = d.TokenLock.Get(mem.Op.GetConfig("n", "c", "ns"))
	require.NoError(t, err)
}

// TestSkipCreateTableFailsOnMissingSchema checks that a node that must not run DDL fails to open
// a store whose schema does not exist, naming the pending steps, instead of opening it and failing
// on the first statement.
func TestSkipCreateTableFailsOnMissingSchema(t *testing.T) {
	for _, o := range openers() {
		t.Run(o.name, func(t *testing.T) {
			d := NewDriver(versionedCfg(t.TempDir(), "skip", true))

			err := o.open(d)
			require.ErrorIs(t, err, migrate.ErrPending)
			assert.Contains(t, err.Error(), "step 1 [create tables]")
		})
	}
}

// TestSkipCreateTableFailsOnStaleSchema checks that a store whose recorded version is below the
// steps of the binary fails to open under skipCreateTable, and opens once the steps have run.
func TestSkipCreateTableFailsOnStaleSchema(t *testing.T) {
	dir := t.TempDir()
	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(dir, "stale", false))), o.name)
	}

	// The database was last migrated by a binary that knew only step 1 of each store.
	raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite")+"?_pragma=busy_timeout(20000)")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, raw.Close()) })
	_, err = raw.ExecContext(t.Context(), "UPDATE stale_schema_versions SET version = 1 WHERE version > 1")
	require.NoError(t, err)

	for _, o := range openers() {
		if o.name == "keystore" {
			continue // one step only
		}
		err := o.open(NewDriver(versionedCfg(dir, "stale", true)))
		require.ErrorIs(t, err, migrate.ErrPending, o.name)
		assert.Contains(t, err.Error(), "step 2", o.name)
	}

	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(dir, "stale", false))), o.name)
	}
	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(dir, "stale", true))), o.name)
	}
}

// TestAdoptsADatabaseOfAnUnversionedRelease checks that a database that a release without
// versioning created, with the schema script of the stores and no version row, is pending under
// skipCreateTable and is adopted by the migration without changing its tables.
func TestAdoptsADatabaseOfAnUnversionedRelease(t *testing.T) {
	dir := t.TempDir()
	tables, err := common2.GetTableNames("adopt", "n", "c", "ns")
	require.NoError(t, err)
	auditTables, err := common2.GetTableNames("adopt", "n", "c", "ns", "aud")
	require.NoError(t, err)

	// What the earlier release ran: each store's GetSchema.
	dbs := &drivercommon.RWDB{}
	scripts := []string{}
	for _, build := range []func() (interface{ GetSchema() string }, error){
		func() (interface{ GetSchema() string }, error) { return NewTokenStore(dbs, tables) },
		func() (interface{ GetSchema() string }, error) { return newTokenLockStore(dbs, tables) },
		func() (interface{ GetSchema() string }, error) { return newTransactionStore(dbs, tables) },
		func() (interface{ GetSchema() string }, error) { return newAuditTransactionStore(dbs, auditTables) },
		func() (interface{ GetSchema() string }, error) { return newEndorserStore(dbs, tables) },
		func() (interface{ GetSchema() string }, error) { return newKeystoreStore(dbs, tables) },
		func() (interface{ GetSchema() string }, error) {
			return common2.NewNoCacheIdentityStore(nil, nil, tables, NewConditionInterpreter(), nil, 0)
		},
		func() (interface{ GetSchema() string }, error) {
			return common2.NewWalletStore(nil, nil, tables, NewConditionInterpreter(), 0)
		},
	} {
		s, err := build()
		require.NoError(t, err)
		scripts = append(scripts, s.GetSchema())
	}
	raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite")+"?_pragma=busy_timeout(20000)")
	require.NoError(t, err)
	for _, script := range scripts {
		_, err := raw.ExecContext(t.Context(), script)
		require.NoError(t, err)
	}
	require.NoError(t, raw.Close())

	for _, o := range openers() {
		require.ErrorIs(t, o.open(NewDriver(versionedCfg(dir, "adopt", true))), migrate.ErrPending, o.name)
	}
	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(dir, "adopt", false))), o.name)
	}
	for _, o := range openers() {
		require.NoError(t, o.open(NewDriver(versionedCfg(dir, "adopt", true))), o.name)
	}
}

// externalSchemaCfg is a configuration with token.storage.schemaManagement set to external.
type externalSchemaCfg struct{ *mock.ConfigProvider }

func (c externalSchemaCfg) IsSet(key string) bool {
	return key == common2.ConfigKeySchemaManagement || c.ConfigProvider.IsSet(key)
}

func (c externalSchemaCfg) UnmarshalKey(key string, rawVal any) error {
	if key == common2.ConfigKeySchemaManagement {
		*rawVal.(*string) = common2.SchemaManagementExternal

		return nil
	}

	return c.ConfigProvider.UnmarshalKey(key, rawVal)
}

// invalidSchemaCfg is a node configuration with an invalid schemaManagement value.
type invalidSchemaCfg struct{ *mock.ConfigProvider }

func (c invalidSchemaCfg) IsSet(key string) bool {
	return key == common2.ConfigKeySchemaManagement || c.ConfigProvider.IsSet(key)
}

func (c invalidSchemaCfg) UnmarshalKey(key string, rawVal any) error {
	if key == common2.ConfigKeySchemaManagement {
		*rawVal.(*string) = "External"

		return nil
	}

	return c.ConfigProvider.UnmarshalKey(key, rawVal)
}

// TestInvalidSchemaManagementFailsClosed checks that an unknown schemaManagement value stops every
// store from opening and creates nothing, rather than falling back to a managed schema.
func TestInvalidSchemaManagementFailsClosed(t *testing.T) {
	dir := t.TempDir()
	for _, o := range openers() {
		err := o.open(NewDriver(invalidSchemaCfg{versionedCfg(dir, "bad", false)}))
		require.ErrorIs(t, err, common2.ErrInvalidSchemaManagement, o.name)
	}

	raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, raw.Close()) })
	var n int
	require.NoError(t, raw.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type IN ('table', 'index')").Scan(&n))
	assert.Zero(t, n)
}

// TestExternalSchemaRunsNoDDL checks that with an external schema the stores open without creating
// a table, an index or a version row, with and without skipCreateTable, and that they use the
// tables that the DBA created.
func TestExternalSchemaRunsNoDDL(t *testing.T) {
	for _, skip := range []bool{false, true} {
		t.Run("skipCreateTable="+map[bool]string{false: "false", true: "true"}[skip], func(t *testing.T) {
			dir := t.TempDir()
			for _, o := range openers() {
				err := o.open(NewDriver(externalSchemaCfg{versionedCfg(dir, "ext", skip)}))
				// A store whose tables are missing may fail later, on its first statement, but never
				// with a pending step, and it must not create anything.
				require.NotErrorIs(t, err, migrate.ErrPending, o.name)
			}

			raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite"))
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, raw.Close()) })
			var n int
			require.NoError(t, raw.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type IN ('table', 'index')").Scan(&n))
			assert.Zero(t, n, "an external schema must create no table, no index and no versions table")
		})
	}

	t.Run("uses the tables of the DBA", func(t *testing.T) {
		dir := t.TempDir()
		tables, err := common2.GetTableNames("ext", "n", "c", "ns")
		require.NoError(t, err)
		store, err := newKeystoreStore(&drivercommon.RWDB{}, tables)
		require.NoError(t, err)
		raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite")+"?_pragma=busy_timeout(20000)")
		require.NoError(t, err)
		_, err = raw.ExecContext(t.Context(), store.GetSchema())
		require.NoError(t, err)
		require.NoError(t, raw.Close())

		require.NoError(t, openers()[4].open(NewDriver(externalSchemaCfg{versionedCfg(dir, "ext", true)})))
		assert.Empty(t, tablesOf(t, dir, "ext_schema_versions"), "an external schema writes no version row")
	})
}

// tablesOf returns the names of the tables called name in the database at dir.
func tablesOf(t *testing.T, dir, name string) []string {
	t.Helper()

	raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, raw.Close()) })
	rows, err := raw.QueryContext(t.Context(), "SELECT name FROM sqlite_master WHERE name = ?", name)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		names = append(names, n)
	}
	require.NoError(t, rows.Err())

	return names
}
