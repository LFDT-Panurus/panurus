/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"math/big"
	"testing"

	driver2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newSQLOnlyTokenStore returns a store wired with just enough state to render SQL. It has no
// database behind it, so only the query builders may be exercised against it.
func newSQLOnlyTokenStore() *TokenStore {
	return &TokenStore{
		table: tokenTables{Tokens: "tokens", TokenLocks: "token_locks"},
		ci:    newTestInterpreter(),
	}
}

// baseInner is the predicate HasTokenDetails renders for a wallet-and-type query, before
// the anti-join is combined with it.
const baseInner = "(owner = $1) AND (token_type = $2) AND (owner_wallet_id = $3) AND (is_deleted = $4) AND (spendable = $5)"

// antiJoinSQL is notLocked's rendering against newSQLOnlyTokenStore's table names. Every
// spendable-token query carries it: the selector must not be handed candidates another
// consumer already holds a lock on (#2395, mechanism 1).
const antiJoinSQL = "NOT EXISTS (SELECT 1 FROM token_locks WHERE (token_locks.tx_id = tokens.tx_id) AND (token_locks.idx = tokens.idx))"

// antiJoined combines an inner predicate with the anti-join the way cond.And renders it, so
// each expectation below states only the part that varies by shape.
func antiJoined(inner string) string {
	return "(" + inner + ") AND (" + antiJoinSQL + ")"
}

// TestBuildSpendableTokensQuery pins the SQL each SpendableTokensQuery shape renders. The
// point of the bounds, the ORDER BY and the LIMIT is that the database applies them, so a
// silently dropped clause would turn a bounded window back into the full-set scan #2020 is
// about without changing any result the dbtest suite checks.
func TestBuildSpendableTokensQuery(t *testing.T) {
	db := newSQLOnlyTokenStore()

	const selectFrom = "SELECT tx_id, idx, token_type, quantity, owner_wallet_id FROM tokens "
	baseWhere := "WHERE " + antiJoined(baseInner)

	for _, tc := range []struct {
		name         string
		params       driver2.SpendableTokensQuery
		expectedSQL  string
		expectedArgs []any
	}{
		{
			// The zero value must render exactly what SpendableTokensIteratorBy rendered
			// before: no amount predicate, no ORDER BY, no LIMIT.
			name:         "zero value",
			params:       driver2.SpendableTokensQuery{},
			expectedSQL:  selectFrom + "WHERE " + antiJoined("(owner = $1) AND (is_deleted = $2) AND (spendable = $3)"),
			expectedArgs: []any{true, false, true},
		},
		{
			name:         "wallet and type",
			params:       driver2.SpendableTokensQuery{WalletID: "alice", TokenType: token.Type("TST")},
			expectedSQL:  selectFrom + baseWhere,
			expectedArgs: []any{true, token.Type("TST"), "alice", false, true},
		},
		{
			name: "amount range",
			params: driver2.SpendableTokensQuery{
				WalletID:  "alice",
				TokenType: token.Type("TST"),
				MinAmount: big.NewInt(5),
				MaxAmount: big.NewInt(100),
			},
			expectedSQL:  selectFrom + "WHERE " + antiJoined(baseInner+" AND (amount >= $6) AND (amount <= $7)"),
			expectedArgs: []any{true, token.Type("TST"), "alice", false, true, "5", "100"},
		},
		{
			name: "ascending",
			params: driver2.SpendableTokensQuery{
				WalletID: "alice", TokenType: token.Type("TST"), Order: driver2.AmountAscending,
			},
			expectedSQL:  selectFrom + baseWhere + " ORDER BY amount ASC",
			expectedArgs: []any{true, token.Type("TST"), "alice", false, true},
		},
		{
			name: "descending with limit",
			params: driver2.SpendableTokensQuery{
				WalletID: "alice", TokenType: token.Type("TST"), Order: driver2.AmountDescending, Limit: 3,
			},
			expectedSQL:  selectFrom + baseWhere + " ORDER BY amount DESC LIMIT $6",
			expectedArgs: []any{true, token.Type("TST"), "alice", false, true, 3},
		},
		{
			// Zero means "no cap", so no LIMIT clause is emitted at all.
			name: "zero limit is no limit",
			params: driver2.SpendableTokensQuery{
				WalletID: "alice", TokenType: token.Type("TST"), Limit: 0,
			},
			expectedSQL:  selectFrom + baseWhere,
			expectedArgs: []any{true, token.Type("TST"), "alice", false, true},
		},
		{
			// A negative limit must not reach the builder: it reads common3.ZeroLimit (-1) as
			// an explicit LIMIT 0, which would return nothing instead of everything.
			name: "negative limit is no limit",
			params: driver2.SpendableTokensQuery{
				WalletID: "alice", TokenType: token.Type("TST"), Limit: -1,
			},
			expectedSQL:  selectFrom + baseWhere,
			expectedArgs: []any{true, token.Type("TST"), "alice", false, true},
		},
		{
			name: "everything",
			params: driver2.SpendableTokensQuery{
				WalletID:  "alice",
				TokenType: token.Type("TST"),
				MinAmount: big.NewInt(1),
				MaxAmount: big.NewInt(2),
				Order:     driver2.AmountDescending,
				Limit:     7,
			},
			expectedSQL:  selectFrom + "WHERE " + antiJoined(baseInner+" AND (amount >= $6) AND (amount <= $7)") + " ORDER BY amount DESC LIMIT $8",
			expectedArgs: []any{true, token.Type("TST"), "alice", false, true, "1", "2", 7},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, args := buildSpendableTokensQuery(db, tc.params, nil)
			assert.Equal(t, tc.expectedSQL, query)
			assert.Equal(t, tc.expectedArgs, args)
		})
	}
}

// TestBuildSpendableTokensIteratorByQueryShape checks that SpendableTokensIteratorBy and its
// extracted query builder render the same SQL, and that the shape the selector depends on is
// the one they render: ascending by amount, anti-joined against TokenLocks, and unlimited.
//
// #2020 routed this path through buildSpendableTokensQuery and left it unordered, which was
// byte-identical to the SQL of the time. #2395 needs both clauses here - sherdlock's
// bucketedIterator and sufficiency window assume ascending candidates, and the anti-join is
// what stops selectors racing for a token someone already holds - so the assertion is now
// that they are present rather than that the SQL is unchanged. The LIMIT stays absent: the
// selector reads the whole remaining candidate set.
func TestBuildSpendableTokensIteratorByQueryShape(t *testing.T) {
	db := newSQLOnlyTokenStore()

	for _, walletID := range []string{"", "alice"} {
		for _, typ := range []token.Type{"", "TST"} {
			iteratorQuery, iteratorArgs := buildSpendableTokensIteratorByQuery(db, walletID, typ)
			query, args := buildSpendableTokensQuery(db, spendableTokensIteratorByParams(walletID, typ), nil)
			assert.Equal(t, query, iteratorQuery)
			assert.Equal(t, args, iteratorArgs)
			assert.Contains(t, iteratorQuery, "ORDER BY amount ASC")
			assert.Contains(t, iteratorQuery, antiJoinSQL)
			assert.NotContains(t, iteratorQuery, "LIMIT")
		}
	}
}

// TestSpendableTokensStmtKey checks that the prepared-statement cache key separates every
// pair of shapes whose SQL differs, and only those. A key that collided across shapes would
// hand a cached statement SQL that does not match its arguments.
func TestSpendableTokensStmtKey(t *testing.T) {
	db := newSQLOnlyTokenStore()

	one, two := big.NewInt(1), big.NewInt(2)
	shapes := []driver2.SpendableTokensQuery{
		{},
		{WalletID: "alice"},
		{TokenType: token.Type("TST")},
		{WalletID: "alice", TokenType: token.Type("TST")},
		{MinAmount: one},
		{MaxAmount: one},
		{MinAmount: one, MaxAmount: one},
		{Order: driver2.AmountAscending},
		{Order: driver2.AmountDescending},
		{Limit: 1},
		{WalletID: "alice", TokenType: token.Type("TST"), MinAmount: one, Order: driver2.AmountDescending, Limit: 1},
	}

	// Distinct SQL implies distinct keys (including across supported format counts).
	formatSets := [][]token.Format{
		nil,
		{"fmt1"},
		{"fmt1", "fmt2"},
	}
	keys := make(map[string]string, len(shapes)*len(formatSets))
	for _, fmts := range formatSets {
		for _, shape := range shapes {
			query, _ := buildSpendableTokensQuery(db, shape, fmts)
			key := spendableTokensStmtKey(shape, fmts)
			if previous, seen := keys[key]; seen {
				require.Equal(t, previous, query, "shapes sharing key %q must share SQL", key)

				continue
			}
			keys[key] = query
		}
	}
	assert.Len(t, keys, len(shapes)*len(formatSets))

	// Conversely, only the values differ between two calls of the same shape, so they share a
	// key and therefore a prepared statement.
	shape := driver2.SpendableTokensQuery{
		WalletID: "alice", TokenType: token.Type("TST"), MinAmount: one, Order: driver2.AmountDescending, Limit: 1,
	}
	other := shape
	other.WalletID, other.TokenType, other.MinAmount, other.Limit = "bob", token.Type("ABC"), two, 9
	assert.Equal(t, spendableTokensStmtKey(shape, []token.Format{"f1"}), spendableTokensStmtKey(other, []token.Format{"f2"}))

	// An unknown order keys as unordered, matching the SQL the builder emits for it.
	unknown := driver2.SpendableTokensQuery{Order: driver2.AmountOrder(99)}
	assert.Equal(t, spendableTokensStmtKey(driver2.SpendableTokensQuery{}, nil), spendableTokensStmtKey(unknown, nil))
	unknownSQL, _ := buildSpendableTokensQuery(db, unknown, nil)
	unorderedSQL, _ := buildSpendableTokensQuery(db, driver2.SpendableTokensQuery{}, nil)
	assert.Equal(t, unorderedSQL, unknownSQL)
}
