/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"database/sql"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// stepTx opens a SQLite database with one table t(a), and returns a transaction on it, as a step
// sees its database.
func stepTx(t *testing.T) *sql.Tx {
	t.Helper()

	db, err := sql.Open("sqlite", "file::memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(t.Context(), "CREATE TABLE t (a INT)")
	require.NoError(t, err)
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	return tx
}

func TestColumnExists(t *testing.T) {
	tx := stepTx(t)

	exists, err := columnExists(t.Context(), tx, "t", "a")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = columnExists(t.Context(), tx, "t", "b")
	require.NoError(t, err)
	assert.False(t, exists)

	// A missing table is not a missing column: the probe must not hide it.
	_, err = columnExists(t.Context(), tx, "nosuchtable", "a")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nosuchtable")

	// The probe leaves the transaction usable.
	_, err = tx.ExecContext(t.Context(), "INSERT INTO t (a) VALUES (1)")
	require.NoError(t, err)
}

func TestAddMissingColumns(t *testing.T) {
	tx := stepTx(t)
	columns := []columnDef{
		{table: "t", name: "a", definition: "INT"}, // already there
		{table: "t", name: "b", definition: "BOOL NOT NULL DEFAULT false"},
		{table: "t", name: "c", definition: "TEXT"},
	}

	// It adds what is missing, and it accepts a table that has the columns already.
	for range 2 {
		require.NoError(t, addMissingColumns(t.Context(), tx, columns))
		for _, c := range columns {
			exists, err := columnExists(t.Context(), tx, c.table, c.name)
			require.NoError(t, err)
			assert.True(t, exists, c.name)
		}
	}

	// The default of a added column applies to the rows that exist.
	_, err := tx.ExecContext(t.Context(), "INSERT INTO t (a) VALUES (1)")
	require.NoError(t, err)
	var b bool
	require.NoError(t, tx.QueryRowContext(t.Context(), "SELECT b FROM t").Scan(&b))
	assert.False(t, b)

	// A table that does not exist is an error, not a missing column.
	require.Error(t, addMissingColumns(t.Context(), tx, []columnDef{{table: "nosuchtable", name: "a", definition: "INT"}}))
}

func TestRequireColumn(t *testing.T) {
	tx := stepTx(t)

	require.NoError(t, requireColumn(t.Context(), tx, "t", "a", "hint"))

	err := requireColumn(t.Context(), tx, "t", "conf_id", "migrate the table by hand")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "[t]")
	assert.Contains(t, err.Error(), "[conf_id]")
	assert.Contains(t, err.Error(), "migrate the table by hand")
}

// TestConvertTimestampToTimestamptzOnSQLite checks that the conversion, which only Postgres needs,
// leaves a SQLite database as it is and keeps the transaction usable.
func TestConvertTimestampToTimestamptzOnSQLite(t *testing.T) {
	tx := stepTx(t)

	require.NoError(t, convertTimestampToTimestamptz(t.Context(), tx, "t", "a"))
	_, err := tx.ExecContext(t.Context(), "INSERT INTO t (a) VALUES (1)")
	require.NoError(t, err)
}

func TestSchemaSteps(t *testing.T) {
	probe := func(context.Context, migrate.Execer) error { return nil }

	t.Run("tables, columns and indexes", func(t *testing.T) {
		steps := schema{tables: []string{"T"}, addColumns: probe, indexes: []string{"I"}}.steps()
		require.Len(t, steps, 3)
		assert.Equal(t, []string{"T"}, steps[0].SQL)
		assert.NotNil(t, steps[1].Go)
		assert.Equal(t, []string{"I"}, steps[2].SQL)
		for i, s := range steps {
			assert.Equal(t, i+1, s.Version)
			assert.False(t, s.Contract, "a step of the stores must be expand-only")
		}
	})

	t.Run("a store without columns numbers its indexes 2", func(t *testing.T) {
		steps := schema{tables: []string{"T"}, indexes: []string{"I"}}.steps()
		require.Len(t, steps, 2)
		assert.Equal(t, 2, steps[1].Version)
	})

	t.Run("a store without indexes has one step", func(t *testing.T) {
		assert.Len(t, schema{tables: []string{"T"}}.steps(), 1)
	})

	t.Run("the script lists the tables, then the indexes", func(t *testing.T) {
		assert.Equal(t, "T1;\nT2;\nI1;\n", schema{tables: []string{"T1", "T2"}, indexes: []string{"I1"}}.script())
	})
}
