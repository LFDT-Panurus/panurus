/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"database/sql"
	"fmt"
	"math/big"
	"path"
	"strings"
	"testing"
	"time"

	driver2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	common2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnershipSpentLifecycleAndQueries(t *testing.T) {
	const name = "ownspent"
	ctx := t.Context()
	dir := t.TempDir()

	store, err := NewDriver(sqliteCfg(dir, name)).NewToken("", name)
	require.NoError(t, err)
	tokenDB, ok := store.(*TokenStore)
	require.True(t, ok)
	t.Cleanup(func() { assert.NoError(t, tokenDB.Close()) })

	record := func(txID, ownerWalletID string, qty string, amt int64) driver2.TokenRecord {
		return driver2.TokenRecord{
			TxID:           txID,
			OwnerRaw:       []byte{1, 2, 3},
			OwnerType:      "idemix",
			OwnerIdentity:  []byte{},
			IssuerRaw:      []byte{},
			OwnerWalletID:  ownerWalletID,
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       qty,
			Type:           "USD",
			Amount:         big.NewInt(amt),
			Owner:          true,
		}
	}

	// tx1 & tx2: reached only via ownership (e.g. policy / multi-owner wallets).
	// tx3: unspent ownership-only token for bob.
	// tx4: unspent token with owner_wallet_id only (no ownership row).
	require.NoError(t, tokenDB.StoreToken(ctx, record("tx1", "", "0x0a", 10), []string{"bob", "carol"}))
	require.NoError(t, tokenDB.StoreToken(ctx, record("tx2", "", "0x14", 20), []string{"bob"}))
	require.NoError(t, tokenDB.StoreToken(ctx, record("tx3", "", "0x1e", 30), []string{"bob"}))
	require.NoError(t, tokenDB.StoreToken(ctx, record("tx4", "alice", "0x28", 40), nil))

	// Spend tx1 via TokenTransaction.Delete.
	tx, err := tokenDB.NewTokenDBTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.Delete(ctx, token.ID{TxId: "tx1", Index: 0}, "spend-tx1"))
	require.NoError(t, tx.Commit())

	// Spend tx2 via TokenStore.DeleteTokens.
	require.NoError(t, tokenDB.DeleteTokens(ctx, "spend-tx2", &token.ID{TxId: "tx2", Index: 0}))

	// Verify ownership rows remain present with spent=true for tx1 and tx2, and spent=false for tx3.
	tables, err := common2.GetTableNames(name, name)
	require.NoError(t, err)
	raw, err := sql.Open("sqlite", "file:"+path.Join(dir, "db.sqlite")+"?_pragma=busy_timeout(20000)")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, raw.Close()) })

	spentByKey := map[string]bool{}
	rows, err := raw.QueryContext(ctx, "SELECT tx_id, wallet_id, spent FROM "+tables.Ownership) //nolint:gosec // table name comes from GetTableNames
	require.NoError(t, err)
	for rows.Next() {
		var txID, walletID string
		var spent bool
		require.NoError(t, rows.Scan(&txID, &walletID, &spent))
		spentByKey[txID+":"+walletID] = spent
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	assert.Equal(t, map[string]bool{
		"tx1:bob":   true,
		"tx1:carol": true,
		"tx2:bob":   true,
		"tx3:bob":   false,
	}, spentByKey)

	// GetToken(..., true) must still return the owners of spent tokens (for delete-event replay).
	readTx, err := tokenDB.NewTokenDBTransaction()
	require.NoError(t, err)
	_, owners, err := readTx.GetToken(ctx, token.ID{TxId: "tx1", Index: 0}, true)
	require.NoError(t, err)
	require.NoError(t, readTx.Rollback())
	assert.ElementsMatch(t, []string{"bob", "carol"}, owners)

	// UnspentTokensIteratorBy and Balance must see only tx3 for bob and tx4 for alice.
	it, err := tokenDB.UnspentTokensIteratorBy(ctx, "bob", "USD")
	require.NoError(t, err)
	var bobTxIDs []string
	for {
		tok, nextErr := it.Next()
		require.NoError(t, nextErr)
		if tok == nil {
			break
		}
		bobTxIDs = append(bobTxIDs, tok.Id.TxId)
	}
	it.Close()
	assert.Equal(t, []string{"tx3"}, bobTxIDs)

	bobBal, err := tokenDB.Balance(ctx, "bob", "USD")
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(30), bobBal)

	aliceBal, err := tokenDB.Balance(ctx, "alice", "USD")
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(40), aliceBal)

	// QueryTokenDetails(IncludeDeleted: false) returns only unspent tx3 for bob,
	// while IncludeDeleted: true still returns tx1, tx2, and tx3.
	collectDetails := func(includeDeleted bool) []string {
		dit, qErr := tokenDB.QueryTokenDetails(ctx, driver2.QueryTokenDetailsParams{
			WalletID:       "bob",
			IncludeDeleted: includeDeleted,
		})
		require.NoError(t, qErr)
		defer dit.Close()
		var ids []string
		for {
			d, nextErr := dit.Next()
			require.NoError(t, nextErr)
			if d == nil {
				break
			}
			ids = append(ids, d.TxID)
		}

		return ids
	}
	assert.ElementsMatch(t, []string{"tx3"}, collectDetails(false))
	assert.ElementsMatch(t, []string{"tx1", "tx2", "tx3"}, collectDetails(true))

	// Populate enough rows and run ANALYZE so SQLite's planner reflects realistic
	// selectivity when explaining the actual production UNION ALL query.
	for i := range 60 {
		txID := fmt.Sprintf("hist-%d", i)
		require.NoError(t, tokenDB.StoreToken(ctx, record(txID, fmt.Sprintf("other-%d", i), "0x01", 1), []string{"bob"}))
		if i < 50 {
			require.NoError(t, tokenDB.DeleteTokens(ctx, "spend-hist", &token.ID{TxId: txID, Index: 0}))
		}
	}
	_, err = raw.ExecContext(ctx, "ANALYZE")
	require.NoError(t, err)

	// Explain the exact SQL and bound arguments generated by the production
	// UnspentTokensIteratorBy builder and confirm branch 2 selects idx_wallet_unspent_*.
	planRows, err := common2.ExplainUnspentTokensIteratorByQuery(ctx, raw, tokenDB, "EXPLAIN QUERY PLAN ", "bob", "USD")
	require.NoError(t, err)
	var plan []string
	for planRows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, planRows.Scan(&id, &parent, &notUsed, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, planRows.Err())
	require.NoError(t, planRows.Close())
	assert.Contains(t, strings.Join(plan, "\n"), "idx_wallet_unspent_"+tables.Ownership)
}

func TestDeleteTokensRetriesOnSQLiteBusy(t *testing.T) {
	ctx := t.Context()
	dsn := "file:" + path.Join(t.TempDir(), "busy.sqlite") + "?_pragma=busy_timeout(0)"

	holder, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, holder.Close()) })

	writer, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, writer.Close()) })

	tables, err := common2.GetTableNames("busy")
	require.NoError(t, err)
	retryWrite := retryDBWithDelay(writer, 10, 5*time.Millisecond)
	store, err := common2.NewTokenStoreWithNotifier(writer, retryWrite, tables, NewConditionInterpreter(), nil, 0)
	require.NoError(t, err)
	require.NoError(t, store.CreateSchema(t.Context()))

	require.NoError(t, store.StoreToken(ctx, driver2.TokenRecord{
		TxID:           "tx-busy",
		OwnerRaw:       []byte{1},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		IssuerRaw:      []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x0a",
		Type:           "USD",
		Amount:         big.NewInt(10),
		Owner:          true,
	}, []string{"bob"}))

	// Hold an IMMEDIATE write lock on holder so DeleteTokens's transaction hits SQLITE_BUSY,
	// then release it while BusyRetryWriteDB.ExecTx is retrying.
	lockTx, err := holder.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = lockTx.ExecContext(ctx, "UPDATE "+tables.Tokens+" SET spent_by = 'noop' WHERE tx_id = 'missing'") //nolint:gosec // table name comes from GetTableNames
	require.NoError(t, err)

	releaseErr := make(chan error, 1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		releaseErr <- lockTx.Rollback()
	}()

	err = store.DeleteTokens(ctx, "spender", &token.ID{TxId: "tx-busy", Index: 0})
	require.NoError(t, <-releaseErr)
	require.NoError(t, err)

	var isDeleted, spent bool
	require.NoError(t, writer.QueryRowContext(ctx, "SELECT is_deleted FROM "+tables.Tokens+" WHERE tx_id = 'tx-busy'").Scan(&isDeleted))
	require.NoError(t, writer.QueryRowContext(ctx, "SELECT spent FROM "+tables.Ownership+" WHERE tx_id = 'tx-busy'").Scan(&spent))
	assert.True(t, isDeleted)
	assert.True(t, spent)
}
