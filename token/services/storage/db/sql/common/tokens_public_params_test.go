/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"database/sql"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

const (
	publicParamsSelect  = "SELECT raw FROM PP WHERE raw_hash = \\$1"
	publicParamsNewest  = "SELECT stored_at FROM PP ORDER BY stored_at DESC LIMIT \\$1"
	publicParamsRefresh = "UPDATE PP SET stored_at = \\$1 WHERE raw_hash = \\$2"
	publicParamsInsert  = "INSERT INTO PP \\(raw, raw_hash, stored_at\\) " +
		"VALUES \\(\\$1, \\$2, \\$3\\) ON CONFLICT DO NOTHING"
)

func newTestPublicParamsStore(t *testing.T) *sqlFixture[*TokenStore] {
	t.Helper()

	return newSQLFixture(t, func(db *sql.DB, _ sqlmock.Sqlmock) *TokenStore {
		return &TokenStore{
			readDB:  db,
			writeDB: db,
			table:   tokenTables{PublicParams: "PP"},
			ci:      newTestInterpreter(),
		}
	})
}

// TestStorePublicParams_InsertIsIdempotent asserts the insert carries
// ON CONFLICT DO NOTHING. The pre-read cannot make the write safe on its own:
// two callers can both observe "not present" and then race the insert, and
// without the conflict clause one of them would surface a raw primary-key
// violation instead of the benign success this package reports elsewhere.
func TestStorePublicParams_InsertIsIdempotent(t *testing.T) {
	f := newTestPublicParamsStore(t)

	f.mock.ExpectQuery(publicParamsSelect).
		WillReturnRows(sqlmock.NewRows([]string{"raw"}))
	f.mock.ExpectQuery(publicParamsNewest).WillReturnRows(sqlmock.NewRows([]string{"stored_at"}))
	f.mock.ExpectExec(publicParamsInsert).
		WillReturnResult(sqlmock.NewResult(1, 1))

	require.NoError(t, f.store.StorePublicParams(t.Context(), []byte("pp")))
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// TestStorePublicParams_ConflictIsSuccess covers the concurrent-insert case the
// conflict clause exists for: the row appeared between the read and the write,
// the insert becomes a no-op, and that must not be reported as a failure.
func TestStorePublicParams_ConflictIsSuccess(t *testing.T) {
	f := newTestPublicParamsStore(t)

	f.mock.ExpectQuery(publicParamsSelect).
		WillReturnRows(sqlmock.NewRows([]string{"raw"}))
	f.mock.ExpectQuery(publicParamsNewest).WillReturnRows(sqlmock.NewRows([]string{"stored_at"}))
	f.mock.ExpectExec(publicParamsInsert).
		WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, f.store.StorePublicParams(t.Context(), []byte("pp")))
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// TestStorePublicParams_AlreadyStoredIsMadeCurrent covers the repeat call: the parameters are
// already there, so no row is inserted, but their storage time is refreshed to make them the
// current ones (GHSA-5v9q-94r4-qm8h).
func TestStorePublicParams_AlreadyStoredIsMadeCurrent(t *testing.T) {
	f := newTestPublicParamsStore(t)

	f.mock.ExpectQuery(publicParamsSelect).
		WillReturnRows(sqlmock.NewRows([]string{"raw"}).AddRow([]byte("pp")))
	f.mock.ExpectQuery(publicParamsNewest).WillReturnRows(sqlmock.NewRows([]string{"stored_at"}).AddRow(time.Now().UTC().Add(-time.Hour)))
	f.mock.ExpectExec(publicParamsRefresh).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, f.store.StorePublicParams(t.Context(), []byte("pp")))
	// No ExpectExec for an INSERT: one here would fail the call.
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func TestStorePublicParams_RefreshFailurePropagates(t *testing.T) {
	f := newTestPublicParamsStore(t)

	f.mock.ExpectQuery(publicParamsSelect).
		WillReturnRows(sqlmock.NewRows([]string{"raw"}).AddRow([]byte("pp")))
	f.mock.ExpectQuery(publicParamsNewest).WillReturnRows(sqlmock.NewRows([]string{"stored_at"}).AddRow(time.Now().UTC().Add(-time.Hour)))
	f.mock.ExpectExec(publicParamsRefresh).WillReturnError(sql.ErrConnDone)

	err := f.store.StorePublicParams(t.Context(), []byte("pp"))

	require.ErrorIs(t, err, sql.ErrConnDone)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func TestStorePublicParams_InsertFailurePropagates(t *testing.T) {
	f := newTestPublicParamsStore(t)

	f.mock.ExpectQuery(publicParamsSelect).
		WillReturnRows(sqlmock.NewRows([]string{"raw"}))
	f.mock.ExpectQuery(publicParamsNewest).WillReturnRows(sqlmock.NewRows([]string{"stored_at"}))
	f.mock.ExpectExec(publicParamsInsert).WillReturnError(sql.ErrConnDone)

	err := f.store.StorePublicParams(t.Context(), []byte("pp"))

	require.ErrorIs(t, err, sql.ErrConnDone)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// Both nextPublicParamsTime and the refresh UPDATE apply the store's configured query timeout.
func TestStorePublicParams_AppliesQueryTimeout(t *testing.T) {
	t.Run("newest time query", func(t *testing.T) {
		f := newTestPublicParamsStore(t)
		f.store.timeout = QueryTimeout(15 * time.Millisecond)

		f.mock.ExpectQuery(publicParamsSelect).
			WillReturnRows(sqlmock.NewRows([]string{"raw"}).AddRow([]byte("pp")))
		f.mock.ExpectQuery(publicParamsNewest).
			WillDelayFor(200 * time.Millisecond).
			WillReturnRows(sqlmock.NewRows([]string{"stored_at"}).AddRow(time.Now().UTC()))

		err := f.store.StorePublicParams(t.Context(), []byte("pp"))
		require.ErrorIs(t, err, sqlmock.ErrCancelled)
	})

	t.Run("refresh update", func(t *testing.T) {
		f := newTestPublicParamsStore(t)
		f.store.timeout = QueryTimeout(15 * time.Millisecond)

		f.mock.ExpectQuery(publicParamsSelect).
			WillReturnRows(sqlmock.NewRows([]string{"raw"}).AddRow([]byte("pp")))
		f.mock.ExpectQuery(publicParamsNewest).
			WillReturnRows(sqlmock.NewRows([]string{"stored_at"}).AddRow(time.Now().UTC().Add(-time.Hour)))
		f.mock.ExpectExec(publicParamsRefresh).
			WillDelayFor(200 * time.Millisecond).
			WillReturnResult(sqlmock.NewResult(0, 1))

		err := f.store.StorePublicParams(t.Context(), []byte("pp"))
		require.ErrorIs(t, err, sqlmock.ErrCancelled)
	})
}

type afterTime struct{ t time.Time }

func (a afterTime) Match(v driver.Value) bool {
	got, ok := v.(time.Time)

	return ok && got.After(a.t)
}

// A refresh is strictly after the newest stored time, also when the clock is behind it
// (GHSA-5v9q-94r4-qm8h): ties and clock steps must not make an older value current.
func TestStorePublicParams_RefreshIsStrictlyNewest(t *testing.T) {
	f := newTestPublicParamsStore(t)
	future := time.Now().UTC().Add(24 * time.Hour)

	f.mock.ExpectQuery(publicParamsSelect).
		WillReturnRows(sqlmock.NewRows([]string{"raw"}).AddRow([]byte("pp")))
	f.mock.ExpectQuery(publicParamsNewest).
		WillReturnRows(sqlmock.NewRows([]string{"stored_at"}).AddRow(future))
	f.mock.ExpectExec(publicParamsRefresh).
		WithArgs(afterTime{future}, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, f.store.StorePublicParams(t.Context(), []byte("pp")))
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func TestStorePublicParams_NewestReadFailurePropagates(t *testing.T) {
	f := newTestPublicParamsStore(t)

	f.mock.ExpectQuery(publicParamsSelect).
		WillReturnRows(sqlmock.NewRows([]string{"raw"}))
	f.mock.ExpectQuery(publicParamsNewest).WillReturnError(sql.ErrConnDone)

	require.ErrorIs(t, f.store.StorePublicParams(t.Context(), []byte("pp")), sql.ErrConnDone)
	require.NoError(t, f.mock.ExpectationsWereMet())
}
