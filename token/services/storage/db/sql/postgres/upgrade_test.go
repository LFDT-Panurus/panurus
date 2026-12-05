/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"testing"

	dbtest2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/dbtest"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/stretchr/testify/require"
)

// TestUpgradeFromReleases creates the database of each release from its schema and data scripts,
// and opens it with the current stores: the rows of the release read back, and the columns that
// the release lacked work.
func TestUpgradeFromReleases(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	db := openDatabase(t, pgConnStr)
	for _, release := range dbtest2.UpgradeReleases {
		t.Run(release, func(t *testing.T) {
			// One schema per release, so that the releases do not share tables.
			schema := "upgrade_" + string(release[1]) + release[3:5]
			_, err := db.ExecContext(t.Context(), "CREATE SCHEMA "+schema)
			require.NoError(t, err)

			conn, err := db.Conn(t.Context())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			_, err = conn.ExecContext(t.Context(), "SET search_path TO "+schema)
			require.NoError(t, err)
			for _, script := range []string{"schema.sql", "data.sql"} {
				_, err := conn.ExecContext(t.Context(), dbtest2.UpgradeScript(t, release, script))
				require.NoError(t, err, script)
			}

			// The stores of the node use the schema through the search path of its data source.
			dataSource := pgConnStr + " search_path=" + schema

			// A node that must not run DDL refuses the database until it is migrated.
			err = openers()[0].open(NewDriver(versionedCfg(dataSource, dbtest2.UpgradePrefix, true)))
			require.ErrorIs(t, err, migrate.ErrPending)

			dbtest2.UpgradeTest(t, NewDriver(versionedCfg(dataSource, dbtest2.UpgradePrefix, false)), release)

			// Once migrated, it opens every store.
			for _, o := range openers() {
				require.NoError(t, o.open(NewDriver(versionedCfg(dataSource, dbtest2.UpgradePrefix, true))), o.name)
			}
		})
	}
}
