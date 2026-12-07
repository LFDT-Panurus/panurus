/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"database/sql"
	"fmt"
	"path"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// GHSA-5v9q-94r4-qm8h: concurrent stores must not tie on the storage time, or PublicParams
// would not follow the ledger.
func TestStorePublicParamsConcurrentStoresDoNotTie(t *testing.T) {
	const name = "ppconc"
	dir := t.TempDir()
	store, err := NewDriver(sqliteCfg(dir, name)).NewToken("", name)
	require.NoError(t, err)
	ctx := t.Context()

	const n = 40
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			require.NoError(t, store.StorePublicParams(ctx, fmt.Appendf(nil, "pp-%d", i)))
		})
	}
	wg.Wait()

	db, err := sql.Open("sqlite", path.Join(dir, "db.sqlite"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	var total, distinct int
	require.NoError(t, db.QueryRow(
		"SELECT COUNT(*), COUNT(DISTINCT stored_at) FROM "+name+"_"+name+"_public_params").Scan(&total, &distinct))
	require.Equal(t, n, total)
	require.Equal(t, total, distinct, "storage times must be unique")
}
