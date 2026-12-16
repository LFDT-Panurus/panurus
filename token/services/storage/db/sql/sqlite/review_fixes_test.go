/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"fmt"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/LFDT-Panurus/panurus/token"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	common2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	cache2 "github.com/LFDT-Panurus/panurus/token/services/utils/cache"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/collections/iterators"
	scommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/sqlite"
)

func newTestSQLiteTokenStore(t *testing.T, limits common2.Limits) (*TokenStore, *scommon.RWDB, common2.TableNames) {
	t.Helper()
	db := openSQLiteDB(t)
	dbs := &scommon.RWDB{ReadDB: db, WriteDB: db}
	tables, err := common2.GetTableNames("test")
	require.NoError(t, err)
	store, err := NewTokenStore(dbs, tables)
	require.NoError(t, err)
	store.ApplyLimits(limits)
	require.NoError(t, store.CreateSchema(t.Context()))

	return store, dbs, tables
}

func newTestSQLiteTxStore(t *testing.T, limits common2.Limits) (*OwnerTransactionStore, *scommon.RWDB, common2.TableNames) {
	t.Helper()
	db := openSQLiteDB(t)
	dbs := &scommon.RWDB{ReadDB: db, WriteDB: db}
	tables, err := common2.GetTableNames("test")
	require.NoError(t, err)
	store, err := NewTransactionStore(dbs, tables)
	require.NoError(t, err)
	store.ApplyLimits(limits)
	require.NoError(t, store.CreateSchema(t.Context()))

	return store, dbs, tables
}

// Item 5: TokenStore.Balance must not multiply amount by the number of shared ownership rows.
func TestBalanceSharedOwnershipNotMultiplied(t *testing.T) {
	store, _, _ := newTestSQLiteTokenStore(t, common2.DefaultLimits())
	ctx := t.Context()

	require.NoError(t, store.StoreToken(ctx, dbdriver.TokenRecord{
		TxID:           "tx_shared",
		Index:          0,
		OwnerRaw:       []byte("owner"),
		OwnerType:      "idemix",
		OwnerIdentity:  []byte("owner"),
		OwnerWalletID:  "alice",
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte("meta"),
		Quantity:       "0x64", // 100
		Type:           "USD",
		Amount:         big.NewInt(100),
		Owner:          true,
	}, []string{"alice", "bob", "carol"}))

	for _, wallet := range []string{"alice", "bob", "carol", ""} {
		bal, err := store.Balance(ctx, wallet, "USD")
		require.NoError(t, err, "wallet=%q", wallet)
		require.Equal(t, int64(100), bal.Int64(), "shared-ownership token must be summed once for wallet=%q", wallet)
	}
}

// Item 6: UnsupportedTokensIteratorBy must return an empty iterator when 0 formats are unsupported.
func TestUnsupportedTokensIteratorByEmptyWhenAllSupported(t *testing.T) {
	store, _, _ := newTestSQLiteTokenStore(t, common2.DefaultLimits())
	ctx := t.Context()

	require.NoError(t, store.StoreToken(ctx, dbdriver.TokenRecord{
		TxID:           "tx1",
		Index:          0,
		OwnerRaw:       []byte("owner"),
		OwnerIdentity:  []byte("owner"),
		OwnerWalletID:  "alice",
		Ledger:         []byte("tok1"),
		LedgerMetadata: []byte("meta1"),
		LedgerFormat:   "fmt1",
		Quantity:       "0x0a",
		Type:           "USD",
		Amount:         big.NewInt(10),
		Owner:          true,
	}, []string{"alice"}))

	require.NoError(t, store.SetSupportedTokenFormats([]token2.Format{"fmt1"}))

	it, err := store.UnsupportedTokensIteratorBy(ctx, "alice", "USD")
	require.NoError(t, err)
	defer it.Close()
	got, err := iterators.ReadAllPointers(it)
	require.NoError(t, err)
	require.Empty(t, got, "must return 0 tokens when all stored formats are supported")

	// Add a token with an unsupported format and verify only it is returned.
	require.NoError(t, store.StoreToken(ctx, dbdriver.TokenRecord{
		TxID:           "tx2",
		Index:          0,
		OwnerRaw:       []byte("owner"),
		OwnerIdentity:  []byte("owner"),
		OwnerWalletID:  "alice",
		Ledger:         []byte("tok2"),
		LedgerMetadata: []byte("meta2"),
		LedgerFormat:   "fmt2",
		Quantity:       "0x14",
		Type:           "USD",
		Amount:         big.NewInt(20),
		Owner:          true,
	}, []string{"alice"}))

	it2, err := store.UnsupportedTokensIteratorBy(ctx, "alice", "USD")
	require.NoError(t, err)
	defer it2.Close()
	got2, err := iterators.ReadAllPointers(it2)
	require.NoError(t, err)
	require.Len(t, got2, 1)
	require.Equal(t, "tx2", got2[0].ID.TxId)
}

// Item 7: QuerySpendableTokens must not reuse a stale prepared statement when
// SetSupportedTokenFormats changes the number of supported formats.
func TestQuerySpendableTokensSupportedFormatsChange(t *testing.T) {
	store, _, _ := newTestSQLiteTokenStore(t, common2.DefaultLimits())
	ctx := t.Context()

	for i, fmtName := range []token2.Format{"fmt1", "fmt2"} {
		require.NoError(t, store.StoreToken(ctx, dbdriver.TokenRecord{
			TxID:           fmt.Sprintf("tx%d", i),
			Index:          0,
			OwnerRaw:       []byte("owner"),
			OwnerIdentity:  []byte("owner"),
			OwnerWalletID:  "alice",
			Ledger:         []byte("tok"),
			LedgerMetadata: []byte("meta"),
			LedgerFormat:   fmtName,
			Quantity:       "0x0a",
			Type:           "USD",
			Amount:         big.NewInt(10),
			Owner:          true,
		}, []string{"alice"}))
	}

	params := dbdriver.SpendableTokensQuery{
		WalletID:  "alice",
		TokenType: "USD",
		Order:     dbdriver.AmountAscending,
	}

	// Before SetSupportedTokenFormats: 0 formats => returns both tokens.
	it0, err := store.QuerySpendableTokens(ctx, params)
	require.NoError(t, err)
	rows0, err := iterators.ReadAllPointers(it0)
	require.NoError(t, err)
	require.Len(t, rows0, 2)

	// After setting 1 supported format: must return only fmt1.
	require.NoError(t, store.SetSupportedTokenFormats([]token2.Format{"fmt1"}))
	it1, err := store.QuerySpendableTokens(ctx, params)
	require.NoError(t, err)
	rows1, err := iterators.ReadAllPointers(it1)
	require.NoError(t, err)
	require.Len(t, rows1, 1)
	require.Equal(t, "tx0", rows1[0].Id.TxId)

	// After setting 2 supported formats: must return both tokens.
	require.NoError(t, store.SetSupportedTokenFormats([]token2.Format{"fmt1", "fmt2"}))
	it2, err := store.QuerySpendableTokens(ctx, params)
	require.NoError(t, err)
	rows2, err := iterators.ReadAllPointers(it2)
	require.NoError(t, err)
	require.Len(t, rows2, 2)
}

// Item 3 & Item 11: IterateSigners with offset > 0 and limit == 0 works on SQLite
// (even with MaxResultRows disabled) and fails closed when MaxResultRows is exceeded.
func TestIterateSignersSQLiteOffsetWithoutLimitAndResultCap(t *testing.T) {
	db := openSQLiteDB(t)
	tables, err := common2.GetTableNames("test")
	require.NoError(t, err)
	store, err := common2.NewIdentityStoreWithNotifier(
		db, db, tables,
		cache2.NewSecondChanceCache[bool](100, 1),
		cache2.NewSecondChanceCache[[]byte](100, 1),
		NewConditionInterpreter(), &fscSqlite.ErrorMapper{}, nil, 0,
	)
	require.NoError(t, err)
	require.NoError(t, store.CreateSchema(t.Context()))

	ctx := t.Context()
	for i := range 5 {
		id := token.Identity([]byte(fmt.Sprintf("signer-%d", i)))
		require.NoError(t, store.StoreSignerInfo(ctx, id, []byte("info")))
	}

	// With MaxResultRows == 0 (unbounded), SQLite emits LIMIT -1 OFFSET $1 and succeeds.
	store.ApplyLimits(common2.Limits{MaxResultRows: 0})
	entries, err := store.IterateSigners(ctx, 2, 0)
	require.NoError(t, err)
	require.Len(t, entries, 3)

	// With MaxResultRows == 2 and limit == 0, 3 remaining rows exceeds the cap and fails closed.
	store.ApplyLimits(common2.Limits{MaxResultRows: 2})
	_, err = store.IterateSigners(ctx, 2, 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum 2 rows")

	// With explicit limit == 2, it succeeds and returns 2 rows.
	entries, err = store.IterateSigners(ctx, 2, 2)
	require.NoError(t, err)
	require.Len(t, entries, 2)
}

// Item 10: TransactionStoreTransaction guards against empty AddTransaction and nil txn on Commit/SetStatus.
func TestTransactionStoreTransactionGuards(t *testing.T) {
	store, _, _ := newTestSQLiteTxStore(t, common2.DefaultLimits())
	ctx := t.Context()

	tx, err := store.NewTransactionStoreTransaction()
	require.NoError(t, err)

	// Empty AddTransaction is a no-op (no SQL syntax error / panic).
	require.NoError(t, tx.AddTransaction(ctx))

	// First Commit succeeds; second Commit returns an error instead of panicking.
	require.NoError(t, tx.Commit())
	err = tx.Commit()
	require.Error(t, err)
	require.Contains(t, err.Error(), "no db transaction in progress")

	// SetStatus after Commit returns an error instead of panicking.
	err = tx.SetStatus(ctx, "tx1", dbdriver.Confirmed, "ok")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no db transaction in progress")

	// SetStatus after Rollback returns an error instead of panicking.
	tx2, err := store.NewTransactionStoreTransaction()
	require.NoError(t, err)
	tx2.Rollback()
	err = tx2.SetStatus(ctx, "tx1", dbdriver.Confirmed, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no db transaction in progress")
}

// Item 11: Limits enforcement across TokenStore, TransactionStore, TokenLockStore, Findings.
func TestLimitsEnforcementReviewFixes(t *testing.T) {
	ctx := t.Context()
	limits := common2.Limits{MaxQueryIDs: 2, MaxResultRows: 2}

	t.Run("TokenStore checkIDCount and ListUnspentTokensBy", func(t *testing.T) {
		store, _, _ := newTestSQLiteTokenStore(t, limits)
		for i := range 3 {
			require.NoError(t, store.StoreToken(ctx, dbdriver.TokenRecord{
				TxID:           fmt.Sprintf("tx%d", i),
				Index:          0,
				OwnerRaw:       []byte("owner"),
				OwnerIdentity:  []byte("owner"),
				OwnerWalletID:  "alice",
				Ledger:         []byte("tok"),
				LedgerMetadata: []byte("meta"),
				Quantity:       "0x0a",
				Type:           "USD",
				Amount:         big.NewInt(10),
				Owner:          true,
			}, []string{"alice"}))
		}

		threeIDs := []*token2.ID{
			{TxId: "tx0", Index: 0},
			{TxId: "tx1", Index: 0},
			{TxId: "tx2", Index: 0},
		}

		err := store.GetTokenOutputs(ctx, threeIDs, func(*token2.ID, []byte) error { return nil })
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, _, _, err = store.GetTokenOutputsAndMeta(ctx, threeIDs)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, _, err = store.WhoDeletedTokens(ctx, threeIDs...)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		err = store.StoreCertifications(ctx, map[*token2.ID][]byte{
			threeIDs[0]: []byte("c0"),
			threeIDs[1]: []byte("c1"),
			threeIDs[2]: []byte("c2"),
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, err = store.GetCertifications(ctx, threeIDs)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, err = store.ListUnspentTokensBy(ctx, "alice", "USD")
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2 rows")

		// Secondary IN (...) filters in QueryTokenDetails are also bounded by MaxQueryIDs.
		_, err = store.QueryTokenDetails(ctx, dbdriver.QueryTokenDetailsParams{
			TransactionIDs: []string{"tx0", "tx1", "tx2"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, err = store.QueryTokenDetails(ctx, dbdriver.QueryTokenDetailsParams{
			WalletIDs: []string{"w0", "w1", "w2"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, err = store.QueryTokenDetails(ctx, dbdriver.QueryTokenDetailsParams{
			LedgerTokenFormats: []token2.Format{"f0", "f1", "f2"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")
	})

	t.Run("TransactionStore GetStatuses, QueryMovements, QueryFindings", func(t *testing.T) {
		store, _, _ := newTestSQLiteTxStore(t, limits)

		_, err := store.GetStatuses(ctx, []string{"tx0", "tx1", "tx2"})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		// Secondary IN (...) filters in QueryMovements and QueryTransactions are bounded by MaxQueryIDs.
		_, err = store.QueryMovements(ctx, dbdriver.QueryMovementsParams{
			EnrollmentIDs: []string{"e0", "e1", "e2"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, err = store.QueryMovements(ctx, dbdriver.QueryMovementsParams{
			TokenTypes: []token2.Type{"USD", "EUR", "GBP"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, err = store.QueryTransactions(ctx, dbdriver.QueryTransactionsParams{
			IDs: []string{"tx0", "tx1", "tx2"},
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		_, err = store.QueryTransactions(ctx, dbdriver.QueryTransactionsParams{
			TokenTypes: []token2.Type{"USD", "EUR", "GBP"},
		}, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2")

		tx, err := store.NewTransactionStoreTransaction()
		require.NoError(t, err)
		for i := range 3 {
			txID := fmt.Sprintf("tx%d", i)
			require.NoError(t, tx.AddTokenRequest(ctx, txID, []byte("req"), nil, nil, []byte("pphash")))
			require.NoError(t, tx.AddMovement(ctx, dbdriver.MovementRecord{
				TxID:         txID,
				EnrollmentID: "alice",
				TokenType:    "USD",
				Amount:       big.NewInt(10),
				Status:       dbdriver.Pending,
			}))
		}
		require.NoError(t, tx.Commit())

		// Unbounded QueryMovements (NumRecords == 0) fails closed at MaxResultRows.
		_, err = store.QueryMovements(ctx, dbdriver.QueryMovementsParams{MovementDirection: dbdriver.All})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2 rows")

		// Bounded QueryMovements (NumRecords == 2) succeeds.
		mvs, err := store.QueryMovements(ctx, dbdriver.QueryMovementsParams{MovementDirection: dbdriver.All, NumRecords: 2})
		require.NoError(t, err)
		require.Len(t, mvs, 2)

		// Findings: 3 findings => unbounded QueryFindings fails closed, explicit Limit=2 succeeds.
		now := time.Now().UTC()
		var toUpsert []dbdriver.FindingRecord
		for i := range 3 {
			toUpsert = append(toUpsert, dbdriver.FindingRecord{
				Key:      fmt.Sprintf("k%d", i),
				Checker:  "chk",
				Code:     "code",
				Severity: 1,
				Message:  "msg",
			})
		}
		require.NoError(t, store.UpsertFindings(ctx, toUpsert, now))
		_, err = store.QueryFindings(ctx, dbdriver.QueryFindingsParams{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2 rows")

		findings, err := store.QueryFindings(ctx, dbdriver.QueryFindingsParams{Limit: 2})
		require.NoError(t, err)
		require.Len(t, findings, 2)
	})

	t.Run("TokenLockStore ListLocks", func(t *testing.T) {
		tokenStore, dbs, tables := newTestSQLiteTokenStore(t, limits)
		txStore, err := NewTransactionStore(dbs, tables)
		require.NoError(t, err)
		require.NoError(t, txStore.CreateSchema(t.Context()))

		lockStore, err := NewTokenLockStore(dbs, tables)
		require.NoError(t, err)
		lockStore.ApplyLimits(limits)
		require.NoError(t, lockStore.CreateSchema(t.Context()))

		for i := range 3 {
			txID := fmt.Sprintf("tx%d", i)
			require.NoError(t, tokenStore.StoreToken(ctx, dbdriver.TokenRecord{
				TxID:           txID,
				Index:          0,
				OwnerRaw:       []byte("owner"),
				OwnerIdentity:  []byte("owner"),
				OwnerWalletID:  "alice",
				Ledger:         []byte("tok"),
				LedgerMetadata: []byte("meta"),
				Quantity:       "0x0a",
				Type:           "USD",
				Amount:         big.NewInt(10),
				Owner:          true,
			}, []string{"alice"}))
			require.NoError(t, lockStore.Lock(ctx, &token2.ID{TxId: txID, Index: 0}, fmt.Sprintf("consumer%d", i), "alice"))
		}

		_, err = lockStore.ListLocks(ctx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum 2 rows")
	})
}

// Item 12: Duplicate input IDs in GetTokens and WhoDeletedTokens, and nil target in HasEnoughSpendableTokens.
func TestTokenStoreDuplicateIDsAndNilTarget(t *testing.T) {
	store, _, _ := newTestSQLiteTokenStore(t, common2.DefaultLimits())
	ctx := t.Context()

	id1 := &token2.ID{TxId: "tx1", Index: 0}
	id2 := &token2.ID{TxId: "tx2", Index: 0}
	for _, id := range []*token2.ID{id1, id2} {
		require.NoError(t, store.StoreToken(ctx, dbdriver.TokenRecord{
			TxID:           id.TxId,
			Index:          id.Index,
			OwnerRaw:       []byte("alice"),
			OwnerIdentity:  []byte("alice"),
			OwnerWalletID:  "alice",
			Ledger:         []byte("tok"),
			LedgerMetadata: []byte("meta"),
			Quantity:       "0x0a",
			Type:           "USD",
			Amount:         big.NewInt(10),
			Owner:          true,
		}, []string{"alice"}))
	}

	// Duplicate input IDs in GetTokens fill all matching slots.
	toks, err := store.GetTokens(ctx, id1, id2, id1)
	require.NoError(t, err)
	require.Len(t, toks, 3)
	require.NotNil(t, toks[0])
	require.NotNil(t, toks[1])
	require.NotNil(t, toks[2])
	require.Equal(t, toks[0].Quantity, toks[2].Quantity)

	// Duplicate input IDs in WhoDeletedTokens fill all matching slots.
	require.NoError(t, store.DeleteTokens(ctx, "spender1", id1))
	spentBy, isSpent, err := store.WhoDeletedTokens(ctx, id1, id2, id1)
	require.NoError(t, err)
	require.Equal(t, []string{"spender1", "", "spender1"}, spentBy)
	require.Equal(t, []bool{true, false, true}, isSpent)

	// Nil target in HasEnoughSpendableTokens returns an error instead of panicking.
	_, err = store.HasEnoughSpendableTokens(ctx, "alice", "USD", nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "must not be nil")
}

// Item 9: SQLite driver honors token.storage.skipPrefix=true.
type mapConfig map[string]any

func (m mapConfig) IsSet(key string) bool {
	_, ok := m[key]

	return ok
}

func (m mapConfig) UnmarshalKey(key string, rawVal any) error {
	v, ok := m[key]
	if !ok {
		return nil
	}
	switch dst := rawVal.(type) {
	case *bool:
		*dst = v.(bool)
	case *string:
		*dst = v.(string)
	case *int:
		*dst = v.(int)
	case *fscSqlite.Config:
		*dst = v.(fscSqlite.Config)
	}

	return nil
}

func TestSQLiteDriverSkipPrefixHonored(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "skip_prefix.db")
	maxIdle := 1
	maxIdleTime := time.Minute
	persistenceCfg := fscSqlite.Config{
		DataSource:   dbPath,
		TablePrefix:  "myprefix",
		MaxOpenConns: 1,
		MaxIdleConns: &maxIdle,
		MaxIdleTime:  &maxIdleTime,
	}

	cfgSkip := mapConfig{
		common2.ConfigKeySkipPrefix: true,
		"fsc.persistences.p1.opts":  persistenceCfg,
	}
	dSkip := NewDriver(cfgSkip)
	tokStoreSkip, err := dSkip.NewToken("p1", "net", "ch", "ns")
	require.NoError(t, err)
	defer func() { _ = tokStoreSkip.Close() }()
	require.NotContains(t, tokStoreSkip.(*TokenStore).StoreName(), "myprefix")

	cfgNoSkip := mapConfig{
		common2.ConfigKeySkipPrefix: false,
		"fsc.persistences.p1.opts":  persistenceCfg,
	}
	dNoSkip := NewDriver(cfgNoSkip)
	tokStoreNoSkip, err := dNoSkip.NewToken("p1", "net", "ch", "ns")
	require.NoError(t, err)
	defer func() { _ = tokStoreNoSkip.Close() }()
	require.Contains(t, tokStoreNoSkip.(*TokenStore).StoreName(), "myprefix")
}

func TestSetStatusIfPendingAtomic(t *testing.T) {
	store, _, _ := newTestSQLiteTxStore(t, common2.DefaultLimits())
	ctx := t.Context()

	tx, err := store.NewTransactionStoreTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.AddTokenRequest(ctx, "tx-pending", []byte("req"), nil, nil, []byte("pp-hash")))
	require.NoError(t, tx.AddTokenRequest(ctx, "tx-confirmed", []byte("req"), nil, nil, []byte("pp-hash")))
	require.NoError(t, tx.Commit())

	require.NoError(t, store.SetStatus(ctx, "tx-confirmed", dbdriver.Confirmed, "committed"))

	// Pending -> Orphan succeeds atomically.
	updated, err := store.SetStatusIfPending(ctx, "tx-pending", dbdriver.Orphan, "not found")
	require.NoError(t, err)
	require.True(t, updated)
	status, msg, err := store.GetStatus(ctx, "tx-pending")
	require.NoError(t, err)
	require.Equal(t, dbdriver.Orphan, status)
	require.Equal(t, "not found", msg)

	// Confirmed -> Orphan is rejected without overwriting Confirmed.
	updated, err = store.SetStatusIfPending(ctx, "tx-confirmed", dbdriver.Orphan, "stale")
	require.NoError(t, err)
	require.False(t, updated)
	status, msg, err = store.GetStatus(ctx, "tx-confirmed")
	require.NoError(t, err)
	require.Equal(t, dbdriver.Confirmed, status)
	require.Equal(t, "committed", msg)

	// Missing tx returns false, nil.
	updated, err = store.SetStatusIfPending(ctx, "tx-missing", dbdriver.Orphan, "missing")
	require.NoError(t, err)
	require.False(t, updated)
}

func TestTokenStoreRejectsNilTokenID(t *testing.T) {
	store, _, _ := newTestSQLiteTokenStore(t, common2.DefaultLimits())
	ctx := t.Context()

	_, err := store.GetTokens(ctx, &token2.ID{TxId: "tx1", Index: 0}, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot be nil")

	_, _, err = store.WhoDeletedTokens(ctx, &token2.ID{TxId: "tx1", Index: 0}, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot be nil")

	_, err = store.QueryTokenDetails(ctx, dbdriver.QueryTokenDetailsParams{
		IDs: []*token2.ID{{TxId: "tx1", Index: 0}, nil},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot be nil")

	// Typed-nil *sql.Tx must be rejected rather than panicking later.
	_, err = store.ContinueTokenDBTransaction(nil)
	require.Error(t, err)
}
