/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres_test

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	lockerpostgres "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/postgres"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// versionsLookup is the first statement of a migration: it looks up the versions table.
var versionsLookup = regexp.QuoteMeta("SELECT to_regclass($1) IS NOT NULL")

// TestNew_SkipCreateTable checks that New versions the lease table, and that with SkipCreateTable
// it runs no DDL and fails when the table's steps are pending.
func TestNew_SkipCreateTable(t *testing.T) {
	t.Run("skip runs no DDL and fails on a missing table", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		// The versions table does not exist, so every step of the locker is pending. sqlmock fails
		// any statement that is not expected, so a CREATE TABLE would fail this test.
		mock.ExpectQuery(versionsLookup).WithArgs("fsc_schema_versions").
			WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(false))

		_, err = lockerpostgres.New(db, "eid_leases", lockerpostgres.Config{SkipCreateTable: true}, stubReplicaID{id: "r1"})
		require.ErrorIs(t, err, migrate.ErrPending)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("no skip starts the migration", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(versionsLookup).WillReturnError(errors.New("permission denied for schema public"))

		_, err = lockerpostgres.New(db, "eid_leases", lockerpostgres.Config{}, stubReplicaID{id: "r1"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to prepare the auditor eid lease table")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("owner check runs before skip", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		_, err = lockerpostgres.New(db, "eid_leases", lockerpostgres.Config{SkipCreateTable: true}, stubReplicaID{id: ""})
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// TestNew_ExternalSchema checks that with an external schema New runs no statement at all: no DDL,
// no version lookup and no opener row, with and without SkipCreateTable.
func TestNew_ExternalSchema(t *testing.T) {
	for _, skip := range []bool{false, true} {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)

		// sqlmock fails any statement that is not expected, and none is.
		l, err := lockerpostgres.New(db, "eid_leases", lockerpostgres.Config{ExternalSchema: true, SkipCreateTable: skip}, stubReplicaID{id: "r1"})
		require.NoError(t, err)
		assert.NotNil(t, l)
		require.NoError(t, mock.ExpectationsWereMet())
		_ = db.Close()
	}
}
