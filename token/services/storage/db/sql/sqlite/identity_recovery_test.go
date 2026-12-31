/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"database/sql"
	"path"
	"testing"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIdentityStoreSignerInfoHashCollision verifies against a real SQLite database
// that UpsertSignerInfo refuses to overwrite a row whose stored identity does not
// match the requested identity (hash collision), and that DeleteSignerInfo does not
// delete the colliding identity's row.
func TestIdentityStoreSignerInfoHashCollision(t *testing.T) {
	dir := t.TempDir()
	dbPath := path.Join(dir, "db.sqlite")
	d := NewDriver(sqliteCfg(dir, "col"))

	store, err := d.NewIdentity("", "n", "c", "ns")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	ctx := t.Context()
	target := tdriver.Identity("target-identity")
	other := tdriver.Identity("other-identity")
	otherInfo := []byte("other-signer-info")

	// Seed a row keyed by target.UniqueID() but owned by other.
	rawDB, err := sql.Open("sqlite", sqliteDataSource(dbPath, "_pragma=busy_timeout(20000)"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawDB.Close() })

	var signersTable string
	err = rawDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name LIKE '%signers%'`).Scan(&signersTable)
	require.NoError(t, err)

	insertSQL := `INSERT INTO ` + signersTable + ` (identity_hash, identity, info) VALUES (?, ?, ?)` //nolint:gosec // table name comes from sqlite_master in this test
	_, err = rawDB.ExecContext(ctx, insertSQL, target.UniqueID(), []byte(other), otherInfo)
	require.NoError(t, err)

	// UpsertSignerInfo must fail with ErrIdentityMismatch and leave the row untouched.
	err = store.UpsertSignerInfo(ctx, target, []byte("attacker-info"))
	require.Error(t, err)
	require.ErrorIs(t, err, integrity.ErrIdentityMismatch)

	// DeleteSignerInfo must not delete the other identity's row.
	require.NoError(t, store.DeleteSignerInfo(ctx, target))

	var storedID, storedInfo []byte
	selectSQL := `SELECT identity, info FROM ` + signersTable + ` WHERE identity_hash = ?`
	err = rawDB.QueryRowContext(ctx, selectSQL, target.UniqueID()).Scan(&storedID, &storedInfo)
	require.NoError(t, err)
	assert.Equal(t, []byte(other), storedID)
	assert.Equal(t, otherInfo, storedInfo)
}
