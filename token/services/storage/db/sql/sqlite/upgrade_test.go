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
	"strconv"
	"testing"

	dbtest2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/dbtest"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// copyFixture copies the database that release created into a new directory and returns the
// directory.
func copyFixture(t *testing.T, release string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(dbtest2.UpgradeDir, release, "db.sqlite"))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(path.Join(dir, "db.sqlite"), raw, 0o600)) //nolint:gosec // dir is the temporary directory of the test

	return dir
}

// TestUpgradeFixturesMatchTheirScripts checks that db.sqlite of each fixture is what its
// schema.sql and data.sql create, so that the SQL scripts, which the Postgres test runs, and the
// SQLite file describe the same database.
func TestUpgradeFixturesMatchTheirScripts(t *testing.T) {
	describe := func(t *testing.T, dsn string) map[string]string {
		t.Helper()
		db, err := sql.Open("sqlite", dsn)
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		rows, err := db.QueryContext(t.Context(), "SELECT name, sql FROM sqlite_master WHERE type IN ('table', 'index') AND sql IS NOT NULL")
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		out := map[string]string{}
		for rows.Next() {
			var name, ddl string
			require.NoError(t, rows.Scan(&name, &ddl))
			out[name] = ddl
			if name != "" && ddl[:12] == "CREATE TABLE" {
				var n int
				require.NoError(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+name).Scan(&n))
				out[name+" rows"] = strconv.Itoa(n)
			}
		}
		require.NoError(t, rows.Err())

		return out
	}

	for _, release := range dbtest2.UpgradeReleases {
		t.Run(release, func(t *testing.T) {
			rebuilt := path.Join(t.TempDir(), "db.sqlite")
			db, err := sql.Open("sqlite", "file:"+rebuilt)
			require.NoError(t, err)
			for _, script := range []string{"schema.sql", "data.sql"} {
				_, err := db.ExecContext(t.Context(), dbtest2.UpgradeScript(t, release, script))
				require.NoError(t, err, script)
			}
			require.NoError(t, db.Close())

			fixture := path.Join(copyFixture(t, release), "db.sqlite")
			assert.Equal(t, describe(t, "file:"+rebuilt), describe(t, "file:"+fixture))
		})
	}
}

// TestUpgradeFromReleases opens the database that each release created with the current stores:
// the rows of the release read back, and the columns that the release lacked work.
func TestUpgradeFromReleases(t *testing.T) {
	for _, release := range dbtest2.UpgradeReleases {
		t.Run(release, func(t *testing.T) {
			dir := copyFixture(t, release)

			// A node that must not run DDL refuses the database until it is migrated.
			err := openers()[0].open(NewDriver(versionedCfg(dir, dbtest2.UpgradePrefix, true)))
			require.ErrorIs(t, err, migrate.ErrPending)

			dbtest2.UpgradeTest(t, NewDriver(versionedCfg(dir, dbtest2.UpgradePrefix, false)), release)

			// Once migrated, it opens every store.
			for _, o := range openers() {
				require.NoError(t, o.open(NewDriver(versionedCfg(dir, dbtest2.UpgradePrefix, true))), o.name)
			}
		})
	}
}
