/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// A connection failure partway through the scan must be reported, not read as a short list.
func TestPublicParamsHashes_TruncatedScanIsAnError(t *testing.T) {
	f := newTestPublicParamsStore(t)

	f.mock.ExpectQuery("SELECT raw_hash FROM PP").
		WillReturnRows(sqlmock.NewRows([]string{"raw_hash"}).
			AddRow([]byte("h1")).
			AddRow([]byte("h2")).
			RowError(1, errors.New("connection reset by peer"))).
		RowsWillBeClosed()

	hashes, err := f.store.PublicParamsHashes(t.Context())

	require.ErrorContains(t, err, "connection reset by peer")
	require.Empty(t, hashes)
}

// Same for the unspendable-format lookup, whose result gates a spendability verdict.
func TestUnspendableTokenFormats_TruncatedScanIsAnError(t *testing.T) {
	f := newSQLFixture(t, func(db *sql.DB, _ sqlmock.Sqlmock) *TokenStore {
		return &TokenStore{
			readDB: db,
			table:  tokenTables{Tokens: "TOKENS", Ownership: "OWN"},
			ci:     newTestInterpreter(),
		}
	})

	f.mock.ExpectQuery("SELECT DISTINCT ledger_type FROM TOKENS").
		WillReturnRows(sqlmock.NewRows([]string{"ledger_type"}).
			AddRow("a").
			AddRow("b").
			RowError(1, errors.New("connection reset by peer"))).
		RowsWillBeClosed()

	formats, err := f.store.unspendableTokenFormats(t.Context(), "w", "USD")

	require.ErrorContains(t, err, "connection reset by peer")
	require.Empty(t, formats)
}
