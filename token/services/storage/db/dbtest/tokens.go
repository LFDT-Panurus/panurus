/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package dbtest

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	driver2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cfgProvider func(string) driver2.Driver

func TokensTest(t *testing.T, cfgProvider cfgProvider) {
	t.Helper()
	for _, c := range tokensCases {
		TokensTestCase(t, cfgProvider, c.Name, c.Fn)
	}

	for _, c := range TokenNotifierCases {
		t.Run(c.Name, func(xt *testing.T) {
			driver := cfgProvider(c.Name)
			db, err := driver.NewToken("", c.Name)
			require.NoError(xt, err)
			tokenDB, ok := db.(TestTokenDB)
			assert.True(xt, ok)
			defer utils.IgnoreError(tokenDB.Close)
			notifier, err := db.Notifier()
			if err != nil && errors.Is(err, storage.ErrNotSupported) {
				xt.Logf("notifier not supported, skip test")

				return
			}
			require.NoError(xt, err)
			c.Fn(xt, db.(TestTokenDB), notifier)
		})
	}
}

// TokensTestCase runs a single token store test case against a store built by cfgProvider.
// Use it for cases that only some backends can satisfy and that are therefore not part of
// the shared tokensCases list.
func TokensTestCase(t *testing.T, cfgProvider cfgProvider, name string, fn func(*testing.T, TestTokenDB)) {
	t.Helper()
	t.Run(name, func(xt *testing.T) {
		driver := cfgProvider(name)
		db, err := driver.NewToken("")
		require.NoError(xt, err)
		tokenDB, ok := db.(TestTokenDB)
		assert.True(xt, ok)
		defer utils.IgnoreError(tokenDB.Close)
		fn(xt, tokenDB)
	})
}

var tokensCases = []struct {
	Name string
	Fn   func(*testing.T, TestTokenDB)
}{
	{"Transaction", TTokenTransaction},
	{"SaveAndGetToken", TSaveAndGetToken},
	{"DeleteAndMine", TDeleteAndMine},
	{"GetTokenMetadata", TGetTokenInfos},
	{"ListAuditTokens", TListAuditTokens},
	{"ListIssuedTokens", TListIssuedTokens},
	{"IssuerBalance", TIssuerBalance},
	{"DeleteMultiple", TDeleteMultiple},
	{"PublicParams", TPublicParams},
	{"Certification", TCertification},
	{"QueryTokenDetails", TQueryTokenDetails},
	{"QueryTokenDetailsOwnerWalletOnly", TQueryTokenDetailsOwnerWalletOnly},
	{"AmountValidation", TAmountValidation},
	{"TTokenTypes", TTokenTypes},
	{"QuerySpendableTokens", TQuerySpendableTokens},
	{"GetDeletedTokensPendingSKICleanup", TGetDeletedTokensPendingSKICleanup},
}

// listUnspentTokens drains the unspent-tokens iterator into a materialised list
// for assertions (ListUnspentTokens was removed in favour of the iterator).
func listUnspentTokens(db TestTokenDB, ctx context.Context) (*token.UnspentTokens, error) {
	it, err := db.UnspentTokensIterator(ctx)
	if err != nil {
		return nil, err
	}
	toks, err := iterators.ReadAllPointers(it)
	if err != nil {
		return nil, err
	}

	return &token.UnspentTokens{Tokens: toks}, nil
}

// listHistoryIssuedTokens drains the issued-tokens iterator for assertions.
func listHistoryIssuedTokens(db TestTokenDB, ctx context.Context) (*token.IssuedTokens, error) {
	it, err := db.ListHistoryIssuedTokens(ctx)
	if err != nil {
		return nil, err
	}
	toks, err := iterators.ReadAllPointers(it)
	if err != nil {
		return nil, err
	}

	return &token.IssuedTokens{Tokens: toks}, nil
}

// queryTokenDetails drains the token-details iterator for assertions.
func queryTokenDetails(db TestTokenDB, ctx context.Context, params driver2.QueryTokenDetailsParams) ([]driver2.TokenDetails, error) {
	it, err := db.QueryTokenDetails(ctx, params)
	if err != nil {
		return nil, err
	}

	return iterators.ReadAllValues(it)
}

func TTokenTransaction(t *testing.T, db TestTokenDB) {
	t.Helper()
	tx, err := db.NewTokenDBTransaction()
	if err != nil {
		t.Fatal(err)
	}
	err = tx.StoreToken(t.Context(), driver2.TokenRecord{
		TxID:           "tx1",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           TST,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}, []string{"alice"})
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	tx, err = db.NewTokenDBTransaction()
	if err != nil {
		t.Fatal(err)
	}
	tok, owners, err := tx.GetToken(t.Context(), token.ID{TxId: "tx1"}, false)
	require.NoError(t, err, "get token")
	assert.Equal(t, "0x02", tok.Quantity)
	assert.Equal(t, []string{"alice"}, owners)

	require.NoError(t, tx.Delete(t.Context(), token.ID{TxId: "tx1"}, "me"))
	tok, owners, err = tx.GetToken(t.Context(), token.ID{TxId: "tx1"}, false)
	require.NoError(t, err)
	assert.Nil(t, tok)
	assert.Empty(t, owners)

	tok, _, err = tx.GetToken(t.Context(), token.ID{TxId: "tx1"}, true) // include deleted
	require.NoError(t, err)
	assert.Equal(t, "0x02", tok.Quantity)
	require.NoError(t, tx.Rollback())

	tx, err = db.NewTokenDBTransaction()
	if err != nil {
		t.Fatal(err)
	}
	tok, owners, err = tx.GetToken(t.Context(), token.ID{TxId: "tx1"}, false)
	require.NoError(t, err)
	assert.NotNil(t, tok)
	assert.Equal(t, "0x02", tok.Quantity)
	assert.Equal(t, []string{"alice"}, owners)
	require.NoError(t, tx.Delete(t.Context(), token.ID{TxId: "tx1"}, "me"))
	require.NoError(t, tx.Commit())

	tx, err = db.NewTokenDBTransaction()
	if err != nil {
		t.Fatal(err)
	}
	tok, owners, err = tx.GetToken(t.Context(), token.ID{TxId: "tx1"}, false)
	require.NoError(t, err)
	assert.Nil(t, tok)
	assert.Equal(t, []string(nil), owners)
	require.NoError(t, tx.Commit())
}

func TSaveAndGetToken(t *testing.T, db TestTokenDB) {
	t.Helper()
	for i := range 20 {
		tr := driver2.TokenRecord{
			TxID:           fmt.Sprintf("tx%d", i),
			Index:          0,
			IssuerRaw:      []byte{},
			OwnerRaw:       []byte{1, 2, 3},
			OwnerType:      "idemix",
			OwnerIdentity:  []byte{},
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       "0x02",
			Type:           TST,
			Amount:         big.NewInt(2),
			Owner:          true,
			Auditor:        false,
			Issuer:         false,
		}
		require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))
	}
	tr := driver2.TokenRecord{
		TxID:           fmt.Sprintf("tx%d", 100),
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           TST,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"dan"}))

	tr = driver2.TokenRecord{
		TxID:           fmt.Sprintf("tx%d", 100), // only txid + index + ns is unique together
		Index:          1,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           TST,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice", "bob"}))

	tr = driver2.TokenRecord{
		TxID:           fmt.Sprintf("tx%d", 101),
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           ABC,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))

	tok, err := listUnspentTokens(db, t.Context())
	require.NoError(t, err)
	assert.Len(t, tok.Tokens, 24, "unspentTokensIterator: expected all tokens to be returned (2 for the one owned by alice and bob)")
	assert.Equal(t, "48", tok.Sum(64).Decimal(), "expect sum to be 2*22")
	assert.Len(t, tok.ByType(TST).Tokens, 23, "expect filter on type to work")
	for _, token := range tok.Tokens {
		assert.NotNil(t, token.Owner, "expected owner to not be nil")
		assert.NotEmpty(t, token.Owner, "expected owner raw to not be empty")
	}

	tokens := getTokensBy(t, db, "alice", "")
	require.NoError(t, err)
	assert.Len(t, tokens, 22, "unspentTokensIteratorBy: expected only Alice tokens to be returned")

	tokens = getTokensBy(t, db, "", ABC)
	assert.Len(t, tokens, 1, "unspentTokensIteratorBy: expected only ABC tokens to be returned")

	tokens = getTokensBy(t, db, "alice", ABC)
	assert.Len(t, tokens, 1, "unspentTokensIteratorBy: expected only Alice ABC tokens to be returned")

	unsp, err := db.GetTokens(t.Context(), &token.ID{TxId: "tx101", Index: 0})
	require.NoError(t, err)
	assert.Len(t, unsp, 1)
	assert.Equal(t, "0x02", unsp[0].Quantity)
	assert.Equal(t, ABC, unsp[0].Type)

	tr = driver2.TokenRecord{
		TxID:           fmt.Sprintf("tx%d", 2000),
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		OwnerWalletID:  "pineapple",
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           ABC,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, nil))
	_, err = db.GetTokens(t.Context(), &token.ID{TxId: fmt.Sprintf("tx%d", 2000)})
	require.NoError(t, err)

	tx, err := db.NewTokenDBTransaction()
	require.NoError(t, err)
	_, owners, err := tx.GetToken(t.Context(), token.ID{TxId: fmt.Sprintf("tx%d", 2000)}, true)
	require.NoError(t, err)
	assert.Len(t, owners, 1)
	require.NoError(t, tx.Rollback())
}

func getTokensBy(t *testing.T, db TestTokenDB, ownerEID string, typ token.Type) []*token.UnspentToken {
	t.Helper()
	it, err := db.UnspentTokensIteratorBy(t.Context(), ownerEID, typ)
	require.NoError(t, err)

	tokens, err := iterators.ReadAllPointers(it)
	require.NoError(t, err, "error iterating over tokens")

	return tokens
}

func TDeleteAndMine(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()
	tr := driver2.TokenRecord{
		TxID:           "tx101",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))
	tr = driver2.TokenRecord{
		TxID:           "tx101",
		Index:          1,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"bob"}))
	tr = driver2.TokenRecord{
		TxID:           "tx102",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))
	require.NoError(t, db.DeleteTokens(ctx, "tx103", &token.ID{TxId: "tx101", Index: 0}))

	tok, err := listUnspentTokens(db, t.Context())
	require.NoError(t, err)
	assert.Len(t, tok.Tokens, 2, "expected only tx101-0 to be deleted")

	mine, err := db.IsMine(ctx, "tx101", 0)
	require.NoError(t, err)
	assert.False(t, mine, "expected deleted token to not be mine")

	mine, err = db.IsMine(ctx, "tx101", 1)
	require.NoError(t, err)
	assert.True(t, mine, "expected existing token to be mine")

	tid := []*token.ID{
		{TxId: "tx101", Index: 0},
		{TxId: "tx101", Index: 1},
	}
	deletedBy, deleted, err := db.WhoDeletedTokens(ctx, tid...)
	require.NoError(t, err)
	assert.True(t, deleted[0], "expected tx101-0 to be deleted")
	assert.Equal(t, "tx103", deletedBy[0], "expected tx101-0 to be deleted by tx103")
	assert.False(t, deleted[1], "expected tx101-0 to not be deleted")
	assert.Empty(t, deletedBy[1], "expected tx101-0 to not be deleted by tx103")
}

// // ListAuditTokens returns the audited tokens associated to the passed ids
func TListAuditTokens(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()
	tr := driver2.TokenRecord{
		TxID:           "tx101",
		Index:          0,
		OwnerRaw:       []byte{1, 2},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		OwnerWalletID:  "idemix",
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          false,
		Auditor:        true,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, nil))
	tr = driver2.TokenRecord{
		TxID:           "tx101",
		Index:          1,
		OwnerRaw:       []byte{3, 4},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		OwnerWalletID:  "idemix",
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          false,
		Auditor:        true,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, nil))
	tr = driver2.TokenRecord{
		TxID:           "tx102",
		Index:          0,
		OwnerRaw:       []byte{5, 6},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		OwnerWalletID:  "idemix",
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x03",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          false,
		Auditor:        true,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, nil))

	tid := []*token.ID{
		{TxId: "tx101", Index: 0},
		{TxId: "tx101", Index: 1},
	}
	tok, err := db.ListAuditTokens(ctx, tid...)
	require.NoError(t, err)
	assert.Len(t, tok, 2)
	assert.Equal(t, "0x01", tok[0].Quantity, "expected tx101-0 to be returned")
	assert.Equal(t, "0x02", tok[1].Quantity, "expected tx101-1 to be returned")
	for _, token := range tok {
		assert.NotNil(t, token.Owner, "expected owner to not be nil")
		assert.NotEmpty(t, token.Owner, "expected owner raw to not be empty")
	}

	tok, err = db.ListAuditTokens(ctx)
	require.NoError(t, err)
	assert.Empty(t, tok)
}

func TListIssuedTokens(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()
	tr := driver2.TokenRecord{
		TxID:           "tx101",
		Index:          0,
		OwnerRaw:       []byte{1, 2},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		OwnerWalletID:  "idemix",
		IssuerRaw:      []byte{11, 12},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          false,
		Auditor:        false,
		Issuer:         true,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, nil))
	tr = driver2.TokenRecord{
		TxID:           "tx101",
		Index:          1,
		OwnerRaw:       []byte{3, 4},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		OwnerWalletID:  "idemix",
		IssuerRaw:      []byte{13, 14},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          false,
		Auditor:        false,
		Issuer:         true,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, nil))
	tr = driver2.TokenRecord{
		TxID:           "tx102",
		Index:          0,
		OwnerRaw:       []byte{5, 6},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		OwnerWalletID:  "idemix",
		IssuerRaw:      []byte{15, 16},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x03",
		Type:           "DEF",
		Amount:         big.NewInt(0),
		Owner:          false,
		Auditor:        false,
		Issuer:         true,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, nil))

	tok, err := listHistoryIssuedTokens(db, ctx)
	if err != nil {
		t.Fatal(err)
	}
	assert.Len(t, tok.Tokens, 3)
	assert.Equal(t, 3, tok.Count(), "expected 3 issued tokens")
	assert.Equal(t, "0x01", tok.Tokens[0].Quantity, "expected tx101-0 to be returned")
	assert.Equal(t, "0x02", tok.Tokens[1].Quantity, "expected tx101-1 to be returned")
	assert.Equal(t, "0x03", tok.Tokens[2].Quantity, "expected tx102-0 to be returned")
	for _, token := range tok.Tokens {
		assert.NotNil(t, token.Issuer, "expected issuer to not be nil")
		assert.NotEmpty(t, token.Issuer, "expected issuer raw to not be empty")
		assert.NotNil(t, token.Owner, "expected owner to not be nil")
		assert.NotEmpty(t, token.Owner, "expected owner raw to not be empty")
	}

	tok, err = listHistoryIssuedTokens(db, ctx)
	require.NoError(t, err)
	assert.Len(t, tok.ByType("DEF").Tokens, 1, "expected tx102-0 to be filtered")
	for _, token := range tok.Tokens {
		assert.NotNil(t, token.Issuer, "expected issuer to not be nil")
		assert.NotEmpty(t, token.Issuer, "expected issuer raw to not be empty")
		assert.NotNil(t, token.Owner, "expected owner to not be nil")
		assert.NotEmpty(t, token.Owner, "expected owner raw to not be empty")
	}
}

// TIssuerBalance verifies that IssuedBalance and RedeemedBalance sum the amounts of the
// issued and redeemed tokens respectively, honoring the token type filter, and that a
// redeemed token (empty owner) can be stored and is excluded from the issued balance.
func TIssuerBalance(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()

	// two issued tokens of type ABC (amounts 10 and 20) and one of type DEF (amount 5)
	issued := []struct {
		txID   string
		idx    uint64
		typ    token.Type
		amount uint64
	}{
		{"txi1", 0, ABC, 10},
		{"txi2", 0, ABC, 20},
		{"txi3", 0, "DEF", 5},
	}
	for _, i := range issued {
		require.NoError(t, db.StoreToken(ctx, driver2.TokenRecord{
			TxID:           i.txID,
			Index:          i.idx,
			OwnerRaw:       []byte{1, 2},
			OwnerType:      "idemix",
			OwnerIdentity:  []byte{},
			OwnerWalletID:  "idemix",
			IssuerRaw:      []byte{11, 12},
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       fmt.Sprintf("0x%02x", i.amount),
			Type:           i.typ,
			Amount:         new(big.Int).SetUint64(i.amount),
			Owner:          false,
			Auditor:        false,
			Issuer:         true,
			Redeemed:       false,
		}, nil))
	}

	// two redeemed tokens of type ABC (amounts 3 and 4): empty owner, issuer=true, redeemed=true
	redeemed := []struct {
		txID   string
		amount uint64
	}{
		{"txr1", 3},
		{"txr2", 4},
	}
	for _, r := range redeemed {
		require.NoError(t, db.StoreToken(ctx, driver2.TokenRecord{
			TxID:           r.txID,
			Index:          0,
			OwnerRaw:       []byte{},
			OwnerType:      "",
			OwnerIdentity:  []byte{},
			OwnerWalletID:  "",
			IssuerRaw:      []byte{11, 12},
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       fmt.Sprintf("0x%02x", r.amount),
			Type:           ABC,
			Amount:         new(big.Int).SetUint64(r.amount),
			Owner:          false,
			Auditor:        false,
			Issuer:         true,
			Redeemed:       true,
		}, nil))
	}

	// issued balance across all types = 10 + 20 + 5 = 35
	issuedBalance, err := db.IssuedBalance(ctx, tdriver.IssuerBalanceQuery{})
	require.NoError(t, err)
	assert.Equal(t, int64(35), issuedBalance.Int64())

	// issued balance for ABC = 10 + 20 = 30
	issuedABC, err := db.IssuedBalance(ctx, tdriver.IssuerBalanceQuery{TokenType: ABC})
	require.NoError(t, err)
	assert.Equal(t, int64(30), issuedABC.Int64())

	// redeemed balance across all types = 3 + 4 = 7
	redeemedBalance, err := db.RedeemedBalance(ctx, tdriver.IssuerBalanceQuery{})
	require.NoError(t, err)
	assert.Equal(t, int64(7), redeemedBalance.Int64())

	// redeemed balance for DEF = 0 (no redeems of that type)
	redeemedDEF, err := db.RedeemedBalance(ctx, tdriver.IssuerBalanceQuery{TokenType: "DEF"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), redeemedDEF.Int64())

	// Simulate a node that is both issuer and auditor: when a token is spent (transferred/redeemed),
	// DeleteTokens marks the issuer's record is_deleted=true. IssuedBalance must still count it —
	// issued balance is a permanent historical sum, not an unspent balance.
	require.NoError(t, db.DeleteTokens(ctx, "spender", &token.ID{TxId: "txi1", Index: 0}))
	issuedAfterDelete, err := db.IssuedBalance(ctx, tdriver.IssuerBalanceQuery{TokenType: ABC})
	require.NoError(t, err)
	assert.Equal(t, int64(30), issuedAfterDelete.Int64(), "issued balance must not drop when an issued token is spent")
}

// GetTokenMetadata retrieves the token information for the passed ids.
// For each id, the callback is invoked to unmarshal the token information
func TGetTokenInfos(t *testing.T, db TestTokenDB) {
	t.Helper()
	tr := driver2.TokenRecord{
		TxID:           "tx101",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("tx101l"),
		LedgerMetadata: []byte("tx101"),
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"bob"}))
	tr = driver2.TokenRecord{
		TxID:           "tx102",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("tx102l"),
		LedgerMetadata: []byte("tx102"),
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))
	tr = driver2.TokenRecord{
		TxID:           "tx102",
		Index:          1,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("tx102l"),
		LedgerMetadata: []byte("tx102"),
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(0),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))

	ids := []*token.ID{
		{TxId: "tx101", Index: 0},
		{TxId: "tx102", Index: 0},
	}

	infos, err := db.GetAllTokenInfos(t.Context(), ids)
	require.NoError(t, err)
	for i, info := range infos {
		assert.Equal(t, ids[i].TxId, string(info))
		assert.Equal(t, uint64(0), ids[i].Index)
	}
	assert.Len(t, infos, 2)
	assert.Equal(t, "tx101", string(infos[0]))
	assert.Equal(t, "tx102", string(infos[1]))

	// Order should match the provided order
	ids = []*token.ID{
		{TxId: "tx102", Index: 1},
		{TxId: "tx102", Index: 0},
		{TxId: "tx101", Index: 0},
		{TxId: "non existent", Index: 0},
	}
	_, err = db.GetTokenMetadata(t.Context(), ids)
	require.Error(t, err)

	ids = []*token.ID{
		{TxId: "tx102", Index: 1},
		{TxId: "tx102", Index: 0},
		{TxId: "tx101", Index: 0},
	}
	infos, err = db.GetTokenMetadata(t.Context(), ids)
	require.NoError(t, err)
	assert.Equal(t, "tx102", string(infos[0]))
	assert.Equal(t, "tx102", string(infos[1]))
	assert.Equal(t, "tx101", string(infos[2]))

	// infos and outputs
	toks, infos, _, err := db.GetTokenOutputsAndMeta(t.Context(), ids)
	require.NoError(t, err)
	assert.Len(t, infos, 3)
	assert.Equal(t, "tx102", string(infos[0]))
	assert.Equal(t, "tx102", string(infos[1]))
	assert.Equal(t, "tx101", string(infos[2]))
	assert.Len(t, toks, 3)
	assert.Equal(t, "tx102l", string(toks[0]))
	assert.Equal(t, "tx102l", string(toks[1]))
	assert.Equal(t, "tx101l", string(toks[2]))
}

func TDeleteMultiple(t *testing.T, db TestTokenDB) {
	t.Helper()
	tr := driver2.TokenRecord{
		TxID:           "tx101",
		Index:          0,
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(1),
		Owner:          true,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))
	tr = driver2.TokenRecord{
		TxID:           "tx101",
		Index:          1,
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(1),
		Owner:          true,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"bob"}))
	tr = driver2.TokenRecord{
		TxID:           "tx102",
		Index:          0,
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(1),
		Owner:          true,
	}
	require.NoError(t, db.StoreToken(t.Context(), tr, []string{"alice"}))
	require.NoError(t, db.DeleteTokens(t.Context(), "", &token.ID{TxId: "tx101", Index: 0}, &token.ID{TxId: "tx102", Index: 0}))

	tok, err := listUnspentTokens(db, t.Context())
	require.NoError(t, err)
	assert.Len(t, tok.Tokens, 1, "expected only tx101-0 and tx102-0 to be deleted", tok.Tokens)

	mine, err := db.IsMine(t.Context(), "tx101", 0)
	require.NoError(t, err)
	assert.False(t, mine, "expected deleted token to not be mine")

	mine, err = db.IsMine(t.Context(), "tx101", 1)
	require.NoError(t, err)
	assert.True(t, mine, "expected existing token to be mine")
}

func TPublicParams(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()
	b := []byte("test bytes")
	bHash := utils.Hashable(b).Raw()
	b1 := []byte("test bytes1")
	b1Hash := utils.Hashable(b1).Raw()

	res, err := db.PublicParams(ctx)
	require.NoError(t, err) // not found
	assert.Nil(t, res)

	err = db.StorePublicParams(ctx, b)
	require.NoError(t, err)

	res, err = db.PublicParams(ctx)
	require.NoError(t, err)
	assert.Equal(t, res, b)

	// retrieve by hash
	res, err = db.PublicParamsByHash(ctx, bHash)
	require.NoError(t, err)
	assert.Equal(t, res, b)

	err = db.StorePublicParams(ctx, b1)
	require.NoError(t, err)

	res, err = db.PublicParams(ctx)
	require.NoError(t, err)
	assert.Equal(t, res, b1)

	// retrieve by hash
	res, err = db.PublicParamsByHash(ctx, b1Hash)
	require.NoError(t, err)
	assert.Equal(t, res, b1)

	// the full history is kept, newest first
	hashes, err := db.PublicParamsHashes(ctx)
	require.NoError(t, err)
	assert.Equal(t, []tdriver.PPHash{b1Hash, bHash}, hashes)

	// storing the same public parameters twice does not add a new entry
	require.NoError(t, db.StorePublicParams(ctx, b1))
	hashes, err = db.PublicParamsHashes(ctx)
	require.NoError(t, err)
	assert.Equal(t, []tdriver.PPHash{b1Hash, bHash}, hashes)

	// storing known public parameters again makes them the current ones: storage follows the ledger
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, db.StorePublicParams(ctx, b))
	res, err = db.PublicParams(ctx)
	require.NoError(t, err)
	assert.Equal(t, b, res)
	hashes, err = db.PublicParamsHashes(ctx)
	require.NoError(t, err)
	assert.Equal(t, []tdriver.PPHash{bHash, b1Hash}, hashes)

	// A hash nothing was stored under must report nothing, not whichever row the
	// query happened to reach. Public parameters carry the issuer and auditor
	// keys every action is validated against, and a caller asking by hash is
	// asking for the setup a specific transaction was created under.
	res, err = db.PublicParamsByHash(ctx, utils.Hashable([]byte("never stored")).Raw())
	require.NoError(t, err)
	assert.Nil(t, res)

	// An empty hash must be rejected: it would make the hash comparison vacuous.
	_, err = db.PublicParamsByHash(ctx, nil)
	require.ErrorIs(t, err, integrity.ErrEmptyPublicParamsHash)
}

func TCertification(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()
	wg := sync.WaitGroup{}
	wg.Add(40)
	for i := range 40 {
		go func(i int) {
			tokenID := &token.ID{
				TxId:  fmt.Sprintf("tx_%d", i),
				Index: 0,
			}
			err := db.StoreToken(t.Context(), driver2.TokenRecord{
				TxID:           tokenID.TxId,
				Index:          tokenID.Index,
				OwnerRaw:       []byte{1, 2, 3},
				OwnerType:      "idemix",
				OwnerIdentity:  []byte{},
				Quantity:       "0x01",
				Ledger:         []byte("ledger"),
				LedgerMetadata: []byte{},
				Type:           ABC,
				Amount:         big.NewInt(1),
				Owner:          true,
			}, []string{"alice"})
			if err != nil {
				t.Error(err)
			}

			assert.NoError(t, db.StoreCertifications(ctx, map[*token.ID][]byte{
				tokenID: fmt.Appendf(nil, "certification_%d", i),
			}))
			assert.True(t, db.ExistsCertification(ctx, tokenID))
			certifications, err := db.GetCertifications(ctx, []*token.ID{tokenID})
			assert.NoError(t, err)
			for _, bytes := range certifications {
				assert.Equal(t, fmt.Sprintf("certification_%d", i), string(bytes))
			}
			wg.Done()
		}(i)
	}
	wg.Wait()

	for i := range 40 {
		tokenID := &token.ID{
			TxId:  fmt.Sprintf("tx_%d", i),
			Index: 0,
		}
		assert.True(t, db.ExistsCertification(ctx, tokenID))
		certifications, err := db.GetCertifications(ctx, []*token.ID{tokenID})
		require.NoError(t, err)
		for _, bytes := range certifications {
			assert.Equal(t, fmt.Sprintf("certification_%d", i), string(bytes))
		}
	}

	// check the certification of a token that was never stored
	tokenID := &token.ID{
		TxId:  "pineapple",
		Index: 0,
	}
	assert.False(t, db.ExistsCertification(ctx, tokenID))

	certifications, err := db.GetCertifications(ctx, []*token.ID{tokenID})
	require.Error(t, err)
	assert.Empty(t, certifications)

	// Certifying a token that was never stored violates the Certifications ->
	// Tokens foreign key. It must be reported as a missing token rather than as
	// an opaque failure: this is what pins the driver-error classification
	// against the real PostgreSQL and SQLite drivers.
	err = db.StoreCertifications(ctx, map[*token.ID][]byte{
		tokenID: {},
	})
	require.ErrorIs(t, err, driver2.ErrTokenDoesNotExist)
	certifications, err = db.GetCertifications(ctx, []*token.ID{tokenID})
	require.Error(t, err)
	assert.Empty(t, certifications)
}

// bigAmountRecord returns a token record whose amount is 2^64 + 1, one more than the
// largest value a uint64 can hold.
func bigAmountRecord() driver2.TokenRecord {
	amount := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(1))

	return driver2.TokenRecord{
		TxID:           "txBig",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x" + amount.Text(16),
		Type:           TST,
		Amount:         amount,
		Owner:          true,
	}
}

// TAmountValidation verifies that an amount the amount column cannot hold is refused at
// write time instead of being stored as a value that disagrees with the quantity column.
func TAmountValidation(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()

	// 2^256 does not fit in NUMERIC(78, 0) and must be refused.
	tooBig := bigAmountRecord()
	tooBig.TxID = "txTooBig"
	tooBig.Amount = new(big.Int).Lsh(big.NewInt(1), 256)
	tooBig.Quantity = "0x" + tooBig.Amount.Text(16)
	require.ErrorIs(t, db.StoreToken(ctx, tooBig, []string{"alice"}), driver2.ErrAmountOutOfRange)

	// A missing amount is refused as well: the column is NOT NULL.
	noAmount := bigAmountRecord()
	noAmount.TxID = "txNoAmount"
	noAmount.Amount = nil
	require.ErrorIs(t, db.StoreToken(ctx, noAmount, []string{"alice"}), driver2.ErrAmountMissing)

	// A negative amount cannot come from token.ToQuantity, but a record built by hand could
	// carry one: the magnitude alone would pass the range check, so the sign is refused too.
	negative := bigAmountRecord()
	negative.TxID = "txNegative"
	negative.Amount = big.NewInt(-1)
	require.ErrorIs(t, db.StoreToken(ctx, negative, []string{"alice"}), driver2.ErrAmountNegative)

	// A record whose amount fits is accepted, and the authoritative quantity is preserved.
	record := bigAmountRecord()
	require.NoError(t, db.StoreToken(ctx, record, []string{"alice"}))
	toks, err := listUnspentTokens(db, ctx)
	require.NoError(t, err)
	require.Len(t, toks.Tokens, 1)
	assert.Equal(t, record.Quantity, toks.Tokens[0].Quantity)
}

// TBigAmountRoundTrip verifies that an amount that does not fit in a uint64 survives a
// write/read round-trip unchanged. It is not part of the shared tokensCases list because it
// requires a backend that keeps full precision in the amount column: SQLite gives a
// NUMERIC column NUMERIC affinity and silently converts an integer literal wider than
// int64 to REAL, so only Postgres can honour it.
func TBigAmountRoundTrip(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()

	record := bigAmountRecord()
	require.NoError(t, db.StoreToken(ctx, record, []string{"alice"}))

	res, err := queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{WalletID: "alice"})
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Zero(t, res[0].Amount.Cmp(record.Amount),
		"amount [%s] was not stored as-is, got [%s]", record.Amount, res[0].Amount)
}

func TQueryTokenDetails(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.NewTokenDBTransaction()
	if err != nil {
		t.Fatal(err)
	}
	tx1 := driver2.TokenRecord{
		TxID:           "tx1",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           "TST1",
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	tx2 := driver2.TokenRecord{
		TxID:           "tx2",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "htlc",
		OwnerIdentity:  []byte("{}"),
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           TST,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	tx21 := driver2.TokenRecord{
		TxID:           "tx2",
		Index:          1,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "htlc",
		OwnerIdentity:  []byte("{}"),
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           TST,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}

	err = tx.StoreToken(t.Context(), tx1, []string{"alice"})
	if err != nil {
		t.Fatal(err)
	}
	err = tx.StoreToken(t.Context(), tx2, []string{"alice"})
	if err != nil {
		t.Fatal(err)
	}
	err = tx.StoreToken(t.Context(), tx21, []string{"bob"})
	if err != nil {
		t.Fatal(err)
	}
	err = tx.Commit()
	if err != nil {
		t.Fatal(err)
	}

	// all
	res, err := queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{})
	require.NoError(t, err)
	assert.Len(t, res, 3)
	assertEqual(t, tx1, res[0])
	assertEqual(t, tx2, res[1])
	assertEqual(t, tx21, res[2])
	assert.Equal(t, "alice", res[0].OwnerEnrollment)
	assert.Equal(t, "alice", res[1].OwnerEnrollment)
	assert.Equal(t, "bob", res[2].OwnerEnrollment)
	assert.False(t, res[0].IsSpent, "tx1 is not spent")
	assert.False(t, res[1].IsSpent, "tx2-0 is not spent")
	assert.False(t, res[2].IsSpent, "tx2-1 is not spent")

	// alice
	res, err = queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{WalletID: "alice"})
	require.NoError(t, err)
	assert.Len(t, res, 2)
	assertEqual(t, tx1, res[0])
	assertEqual(t, tx2, res[1])

	// alice TST1
	res, err = queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{WalletID: "alice", TokenType: "TST1"})
	require.NoError(t, err)
	assert.Len(t, res, 1)
	assertEqual(t, tx1, res[0])
	balance, err := db.Balance(ctx, "alice", "TST1")
	require.NoError(t, err)
	assert.Equal(t, balance.Uint64(), res[0].Amount.Uint64())

	// alice TST
	res, err = queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{WalletID: "alice", TokenType: TST})
	require.NoError(t, err)
	assert.Len(t, res, 1)
	assertEqual(t, tx2, res[0])
	balance, err = db.Balance(ctx, "alice", TST)
	require.NoError(t, err)
	assert.Equal(t, balance.Uint64(), res[0].Amount.Uint64())

	// bob TST
	res, err = queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{WalletID: "bob", TokenType: TST})
	require.NoError(t, err)
	assert.Len(t, res, 1)
	assertEqual(t, tx21, res[0])
	balance, err = db.Balance(ctx, "bob", TST)
	require.NoError(t, err)
	assert.Equal(t, balance.Uint64(), res[0].Amount.Uint64())

	// spent
	require.NoError(t, db.DeleteTokens(ctx, "delby", &token.ID{TxId: "tx2", Index: 1}))
	res, err = queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{})
	require.NoError(t, err)
	assert.Len(t, res, 2)
	assert.False(t, res[0].IsSpent, "tx1 is not spent")
	assert.False(t, res[1].IsSpent, "tx2-0 is not spent")

	res, err = queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{IncludeDeleted: true})
	require.NoError(t, err)
	assert.Len(t, res, 3)
	assert.False(t, res[0].IsSpent, "tx1 is not spent")
	assert.False(t, res[1].IsSpent, "tx2-0 is not spent")
	assert.True(t, res[2].IsSpent, "tx2-1 is spent")
	assert.Equal(t, "delby", res[2].SpentBy)

	// by ids
	res, err = queryTokenDetails(db, ctx, driver2.QueryTokenDetailsParams{IDs: []*token.ID{{TxId: "tx1", Index: 0}, {TxId: "tx2", Index: 0}}, IncludeDeleted: true})
	require.NoError(t, err)
	assert.Len(t, res, 2)
	assertEqual(t, tx1, res[0])
	assertEqual(t, tx2, res[1])
}

// TQueryTokenDetailsOwnerWalletOnly verifies that QueryTokenDetails returns a token that
// has an owner wallet but no Ownership row, alongside a token that has an Ownership row.
// OwnerEnrollment is the Ownership wallet id when present, else the owner wallet id.
func TQueryTokenDetailsOwnerWalletOnly(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()
	newRecord := func(txID, ownerWalletID, tokenType string) driver2.TokenRecord {
		return driver2.TokenRecord{
			TxID:           txID,
			Index:          0,
			IssuerRaw:      []byte{},
			OwnerRaw:       []byte{1, 2, 3},
			OwnerType:      "idemix",
			OwnerIdentity:  []byte{},
			OwnerWalletID:  ownerWalletID,
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       "0x01",
			Type:           token.Type(tokenType),
			Amount:         big.NewInt(1),
			Owner:          true,
		}
	}
	// plain owner wallet token: no Ownership row
	plain := newRecord("tx1", "alice", "TST1")
	// token with an Ownership row only
	escrow := newRecord("tx2", "", "TST2")
	// token with both: the Ownership wallet id takes precedence
	both := newRecord("tx3", "carol", "TST2")

	tx, err := db.NewTokenDBTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.StoreToken(ctx, plain, nil))
	require.NoError(t, tx.StoreToken(ctx, escrow, []string{"bob"}))
	require.NoError(t, tx.StoreToken(ctx, both, []string{"dave"}))
	require.NoError(t, tx.Commit())

	// check queries and compares results by tx id, as a map of tx id to OwnerEnrollment.
	check := func(params driver2.QueryTokenDetailsParams, expected map[string]string) []driver2.TokenDetails {
		t.Helper()
		res, err := queryTokenDetails(db, ctx, params)
		require.NoError(t, err, "params %+v", params)
		got := map[string]string{}
		for _, d := range res {
			got[d.TxID] = d.OwnerEnrollment
		}
		require.Len(t, res, len(expected), "params %+v", params)
		assert.Equal(t, expected, got, "params %+v", params)

		return res
	}

	all := map[string]string{"tx1": "alice", "tx2": "bob", "tx3": "dave"}
	res := check(driver2.QueryTokenDetailsParams{}, all)
	for _, d := range res {
		if d.TxID == "tx1" {
			assertEqual(t, plain, d)
		}
	}
	check(driver2.QueryTokenDetailsParams{WalletID: "alice"}, map[string]string{"tx1": "alice"})
	check(driver2.QueryTokenDetailsParams{WalletID: "bob"}, map[string]string{"tx2": "bob"})
	check(driver2.QueryTokenDetailsParams{WalletID: "carol"}, map[string]string{"tx3": "dave"})
	check(driver2.QueryTokenDetailsParams{WalletID: "eve"}, map[string]string{})
	check(driver2.QueryTokenDetailsParams{WalletIDs: []string{"alice", "bob"}}, map[string]string{"tx1": "alice", "tx2": "bob"})
	check(driver2.QueryTokenDetailsParams{TokenType: "TST1"}, map[string]string{"tx1": "alice"})
	check(driver2.QueryTokenDetailsParams{IDs: []*token.ID{{TxId: "tx1", Index: 0}}}, map[string]string{"tx1": "alice"})
	check(driver2.QueryTokenDetailsParams{IncludeDeleted: true}, all)

	// spend the plain token
	require.NoError(t, db.DeleteTokens(ctx, "delby", &token.ID{TxId: "tx1", Index: 0}))
	check(driver2.QueryTokenDetailsParams{}, map[string]string{"tx2": "bob", "tx3": "dave"})
	check(driver2.QueryTokenDetailsParams{WalletID: "alice"}, map[string]string{})
	res = check(driver2.QueryTokenDetailsParams{WalletID: "alice", IncludeDeleted: true}, map[string]string{"tx1": "alice"})
	assert.True(t, res[0].IsSpent)
	assert.Equal(t, "delby", res[0].SpentBy)
	check(driver2.QueryTokenDetailsParams{IncludeDeleted: true}, all)
}

func TTokenTypes(t *testing.T, db TestTokenDB) {
	t.Helper()
	tx, err := db.NewTokenDBTransaction()
	require.NoError(t, err)
	tx1 := driver2.TokenRecord{
		TxID:           "tx1",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte{},
		Ledger:         []byte("ledger"),
		LedgerFormat:   "CLEAR",
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           TST,
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	tx2 := driver2.TokenRecord{
		TxID:           "tx2",
		Index:          0,
		IssuerRaw:      []byte{},
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "htlc",
		OwnerIdentity:  []byte("{}"),
		Ledger:         []byte("ledger"),
		LedgerFormat:   "CLEAR1",
		LedgerMetadata: []byte{},
		Quantity:       "0x02",
		Type:           "TST1",
		Amount:         big.NewInt(2),
		Owner:          true,
		Auditor:        false,
		Issuer:         false,
	}
	require.NoError(t, tx.StoreToken(t.Context(), tx1, []string{"alice"}))
	require.NoError(t, tx.StoreToken(t.Context(), tx2, []string{"alice"}))
	require.NoError(t, tx.Commit())

	it, err := db.SpendableTokensIteratorBy(t.Context(), "", TST)
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, TST, 1)
	it, err = db.SpendableTokensIteratorBy(t.Context(), "", "TST1")
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, "TST1", 1)

	// make all non-spendable
	tx, err = db.NewTokenDBTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.SetSpendableBySupportedTokenFormats(t.Context(), []token.Format{"htlc"}))
	require.NoError(t, tx.Commit())

	it, err = db.SpendableTokensIteratorBy(t.Context(), "", TST)
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, TST, 0)
	it, err = db.SpendableTokensIteratorBy(t.Context(), "", "TST1")
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, "TST1", 0)

	// make TST spendable
	tx, err = db.NewTokenDBTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.SetSpendableBySupportedTokenFormats(t.Context(), []token.Format{"CLEAR"}))
	require.NoError(t, tx.Commit())

	it, err = db.SpendableTokensIteratorBy(t.Context(), "", TST)
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, TST, 1)
	it, err = db.SpendableTokensIteratorBy(t.Context(), "", "TST1")
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, "TST1", 0)

	// make TST1 spendable
	tx, err = db.NewTokenDBTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.SetSpendableBySupportedTokenFormats(t.Context(), []token.Format{"CLEAR1"}))
	require.NoError(t, tx.Commit())

	it, err = db.SpendableTokensIteratorBy(t.Context(), "", TST)
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, TST, 0)
	it, err = db.SpendableTokensIteratorBy(t.Context(), "", "TST1")
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, "TST1", 1)

	// make both spendable
	tx, err = db.NewTokenDBTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.SetSpendableBySupportedTokenFormats(t.Context(), []token.Format{"CLEAR", "CLEAR1"}))
	require.NoError(t, tx.Commit())

	it, err = db.SpendableTokensIteratorBy(t.Context(), "", TST)
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, TST, 1)
	it, err = db.SpendableTokensIteratorBy(t.Context(), "", "TST1")
	require.NoError(t, err)
	consumeSpendableTokensIterator(t, it, "TST1", 1)
}

// TQuerySpendableTokens exercises the bounded spendable-token query: the amount bounds, the
// ordering and the limit that let a caller ask for a window of a wallet's spendable set
// instead of all of it (see #2020).
//
// Amounts stay inside int64 on purpose. SQLite gives the NUMERIC amount column NUMERIC
// affinity and converts a wider integer literal to REAL, so comparisons there are exact only
// up to int64 — the same limit that already applies to the stored values, which is why
// TBigAmountRoundTrip is Postgres-only.
func TQuerySpendableTokens(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()

	store := func(txID string, walletID string, typ token.Type, amount int64) {
		a := big.NewInt(amount)
		require.NoError(t, db.StoreToken(ctx, driver2.TokenRecord{
			TxID:           txID,
			Index:          0,
			OwnerRaw:       []byte{1, 2, 3},
			OwnerType:      "idemix",
			OwnerIdentity:  []byte{},
			OwnerWalletID:  walletID,
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       "0x" + a.Text(16),
			Type:           typ,
			Amount:         a,
			Owner:          true,
		}, []string{walletID}))
	}

	// Two tokens share an amount, so that the ordered assertions below cannot accidentally
	// depend on how ties are broken: either order spells the same list of amounts, which is
	// all the contract promises.
	store("alice1", "alice", TST, 1)
	store("alice5", "alice", TST, 5)
	store("alice10a", "alice", TST, 10)
	store("alice10b", "alice", TST, 10)
	store("alice100", "alice", TST, 100)
	store("aliceABC", "alice", ABC, 50)
	store("bob7", "bob", TST, 7)

	aliceTST := driver2.SpendableTokensQuery{WalletID: "alice", TokenType: TST}

	// The zero value is SpendableTokensIteratorBy: every spendable token, unbounded.
	assert.ElementsMatch(t,
		[]int64{1, 5, 10, 10, 100, 50, 7},
		querySpendableAmounts(t, db, driver2.SpendableTokensQuery{}))

	// Wallet and type narrow the set without any amount bound.
	assert.ElementsMatch(t, []int64{1, 5, 10, 10, 100}, querySpendableAmounts(t, db, aliceTST))

	// Both bounds are inclusive, so a token worth exactly the bound matches.
	minTen := aliceTST
	minTen.MinAmount = big.NewInt(10)
	assert.ElementsMatch(t, []int64{10, 10, 100}, querySpendableAmounts(t, db, minTen))

	maxTen := aliceTST
	maxTen.MaxAmount = big.NewInt(10)
	assert.ElementsMatch(t, []int64{1, 5, 10, 10}, querySpendableAmounts(t, db, maxTen))

	window := aliceTST
	window.MinAmount, window.MaxAmount = big.NewInt(5), big.NewInt(10)
	assert.ElementsMatch(t, []int64{5, 10, 10}, querySpendableAmounts(t, db, window))

	// An empty range matches nothing rather than erroring.
	empty := aliceTST
	empty.MinAmount, empty.MaxAmount = big.NewInt(1000), big.NewInt(2000)
	assert.Empty(t, querySpendableAmounts(t, db, empty))

	// A bound wider than any stored amount is still a valid comparison.
	all := aliceTST
	all.MinAmount = big.NewInt(0)
	assert.Len(t, querySpendableAmounts(t, db, all), 5)

	// Ordering is honoured in both directions.
	asc := aliceTST
	asc.Order = driver2.AmountAscending
	assert.Equal(t, []int64{1, 5, 10, 10, 100}, querySpendableAmounts(t, db, asc))

	desc := aliceTST
	desc.Order = driver2.AmountDescending
	assert.Equal(t, []int64{100, 10, 10, 5, 1}, querySpendableAmounts(t, db, desc))

	// A limit caps the rows read; combined with an order it yields the extremes without
	// materialising the rest of the wallet.
	descLimited := desc
	descLimited.Limit = 2
	assert.Equal(t, []int64{100, 10}, querySpendableAmounts(t, db, descLimited))

	ascLimited := asc
	ascLimited.Limit = 3
	assert.Equal(t, []int64{1, 5, 10}, querySpendableAmounts(t, db, ascLimited))

	// A limit larger than the result set is not an error.
	descOverLimited := desc
	descOverLimited.Limit = 100
	assert.Equal(t, []int64{100, 10, 10, 5, 1}, querySpendableAmounts(t, db, descOverLimited))

	// Zero and negative mean "no cap" — in particular a negative limit must not be passed
	// through as the builder's explicit-LIMIT-0 sentinel.
	unlimited := desc
	unlimited.Limit = -1
	assert.Equal(t, []int64{100, 10, 10, 5, 1}, querySpendableAmounts(t, db, unlimited))

	// Bounds compose with the spendable filter: a token made non-spendable drops out of a
	// query whose amount range still covers it.
	tx, err := db.NewTokenDBTransaction()
	require.NoError(t, err)
	require.NoError(t, tx.SetSpendable(ctx, token.ID{TxId: "alice100", Index: 0}, false))
	require.NoError(t, tx.Commit())
	assert.Equal(t, []int64{10, 10}, querySpendableAmounts(t, db, minTen))

	// So does deletion.
	require.NoError(t, db.DeleteTokens(ctx, "delby", &token.ID{TxId: "alice10a", Index: 0}))
	assert.Equal(t, []int64{10}, querySpendableAmounts(t, db, minTen))
}

// TWideAmountBounds verifies that an amount bound wider than int64 is compared exactly, so
// the indexed amount column is usable across its full NUMERIC(78, 0) range. Like
// TBigAmountRoundTrip it is Postgres-only: SQLite converts an integer literal wider than
// int64 to REAL, on both sides of the comparison.
func TWideAmountBounds(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()

	// Three amounts straddling 2^64, one apart at the top so an inexact comparison cannot
	// tell the largest two apart.
	small := big.NewInt(1)
	big1 := new(big.Int).Lsh(big.NewInt(1), 64)
	big2 := new(big.Int).Add(big1, big.NewInt(1))

	for i, amount := range []*big.Int{small, big1, big2} {
		require.NoError(t, db.StoreToken(ctx, driver2.TokenRecord{
			TxID:           fmt.Sprintf("tx%d", i),
			Index:          0,
			OwnerRaw:       []byte{1, 2, 3},
			OwnerType:      "idemix",
			OwnerIdentity:  []byte{},
			OwnerWalletID:  "alice",
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       "0x" + amount.Text(16),
			Type:           TST,
			Amount:         amount,
			Owner:          true,
		}, []string{"alice"}))
	}

	quantities := func(params driver2.SpendableTokensQuery) []string {
		it, err := db.QuerySpendableTokens(ctx, params)
		require.NoError(t, err)
		defer it.Close()

		var out []string
		for {
			tok, err := it.Next()
			require.NoError(t, err)
			if tok == nil {
				return out
			}
			out = append(out, tok.Quantity)
		}
	}

	base := driver2.SpendableTokensQuery{WalletID: "alice", TokenType: TST}
	hex := func(v *big.Int) string { return "0x" + v.Text(16) }

	// The bound excludes the small token and keeps both wide ones, inclusively.
	atLeastBig1 := base
	atLeastBig1.MinAmount = big1
	atLeastBig1.Order = driver2.AmountAscending
	assert.Equal(t, []string{hex(big1), hex(big2)}, quantities(atLeastBig1))

	// A bound one unit higher separates two amounts that differ only in their lowest bit,
	// which a comparison that went through a float could not do.
	atLeastBig2 := base
	atLeastBig2.MinAmount = big2
	assert.Equal(t, []string{hex(big2)}, quantities(atLeastBig2))

	// The same precision applies to the upper bound.
	atMostBig1 := base
	atMostBig1.MaxAmount = big1
	atMostBig1.Order = driver2.AmountDescending
	assert.Equal(t, []string{hex(big1), hex(small)}, quantities(atMostBig1))

	// And ordering over wide amounts is numeric, not lexicographic: "0x1" must not sort above
	// a 20-digit value.
	descending := base
	descending.Order = driver2.AmountDescending
	assert.Equal(t, []string{hex(big2), hex(big1), hex(small)}, quantities(descending))
}

// querySpendableAmounts runs params and returns the amount of each returned token, decoded
// from the authoritative hex quantity the iterator carries.
func querySpendableAmounts(t *testing.T, db TestTokenDB, params driver2.SpendableTokensQuery) []int64 {
	t.Helper()
	it, err := db.QuerySpendableTokens(t.Context(), params)
	require.NoError(t, err)
	defer it.Close()

	var amounts []int64
	for {
		tok, err := it.Next()
		require.NoError(t, err)
		if tok == nil {
			break
		}
		q, err := token.ToQuantity(tok.Quantity, 64)
		require.NoError(t, err)
		v := q.ToBigInt()
		require.True(t, v.IsInt64(), "amount %s does not fit in an int64; use the hex quantity directly instead", v)
		amounts = append(amounts, v.Int64())
	}

	return amounts
}

func consumeSpendableTokensIterator(t *testing.T, it tdriver.SpendableTokensIterator, tokenType token.Type, count int) {
	t.Helper()
	defer it.Close()
	for range count {
		tok, err := it.Next()
		require.NoError(t, err)
		assert.Equal(t, tokenType, tok.Type)
	}
	tok, err := it.Next()
	require.NoError(t, err)
	assert.Nil(t, tok)
}

func assertEqual(t *testing.T, r driver2.TokenRecord, d driver2.TokenDetails) {
	t.Helper()
	assert.Equal(t, r.TxID, d.TxID)
	assert.Equal(t, r.Index, d.Index)
	assert.Zero(t, r.Amount.Cmp(d.Amount), "amount [%s] != [%s]", r.Amount, d.Amount)
	assert.Equal(t, r.OwnerType, d.OwnerType)
}

func TGetDeletedTokensPendingSKICleanup(t *testing.T, db TestTokenDB) {
	t.Helper()
	ctx := t.Context()

	// the subtests share the database, so they run in order
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, ctx context.Context, db TestTokenDB)
	}{
		{"EmptyDatabase", tSKICleanupEmptyDatabase},
		{"NoDeletedTokens", tSKICleanupNoDeletedTokens},
		{"BasicFunctionality", tSKICleanupBasicFunctionality},
		{"ExcludeCleanedTokens", tSKICleanupExcludeCleanedTokens},
		{"TimeFiltering", tSKICleanupTimeFiltering},
		{"LimitParameter", tSKICleanupLimitParameter},
		{"OrderingBySpentAt", tSKICleanupOrderingBySpentAt},
		{"MultipleOwnerTypes", tSKICleanupMultipleOwnerTypes},
		{"ZeroLimit", tSKICleanupZeroLimit},
		{"AllTokensCleaned", tSKICleanupAllTokensCleaned},
		{"MultipleIndices", tSKICleanupMultipleIndices},
		{"ExcludeNonOwnedTokens", tSKICleanupExcludeNonOwnedTokens},
		{"SharedOwnerIdentity", tSKICleanupSharedOwnerIdentity},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(t, ctx, db) })
	}
}

// createAndDeleteSKIToken stores an owned token and deletes it.
func createAndDeleteSKIToken(t *testing.T, ctx context.Context, db TestTokenDB, txID string, index uint64, ownerType string) {
	t.Helper()
	tr := driver2.TokenRecord{
		TxID:           txID,
		Index:          index,
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      ownerType,
		OwnerIdentity:  fmt.Appendf(nil, "owner_%s_%d", txID, index),
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(1),
		Owner:          true,
	}
	require.NoError(t, db.StoreToken(ctx, tr, []string{"alice"}))
	require.NoError(t, db.DeleteTokens(ctx, "deleter_tx", &token.ID{TxId: txID, Index: index}))
}

// tSKICleanupEmptyDatabase: Empty database - should return empty slice
func tSKICleanupEmptyDatabase(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 10)
	require.NoError(t, err, "query on empty database should not error")
	assert.Empty(t, tokens, "empty database should return empty slice")
}

// tSKICleanupNoDeletedTokens: No deleted tokens - only active tokens
func tSKICleanupNoDeletedTokens(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	tr := driver2.TokenRecord{
		TxID:           "active1",
		Index:          0,
		OwnerRaw:       []byte{1, 2, 3},
		OwnerType:      "idemix",
		OwnerIdentity:  []byte("active_owner"),
		Ledger:         []byte("ledger"),
		LedgerMetadata: []byte{},
		Quantity:       "0x01",
		Type:           ABC,
		Amount:         big.NewInt(1),
		Owner:          true,
	}
	require.NoError(t, db.StoreToken(ctx, tr, []string{"alice"}))

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 10)
	require.NoError(t, err, "query with only active tokens should not error")
	assert.Empty(t, tokens, "active tokens should not be returned")
}

// tSKICleanupBasicFunctionality: Basic functionality - deleted tokens without cleanup records
func tSKICleanupBasicFunctionality(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	// Create deleted tokens
	createAndDeleteSKIToken(t, ctx, db, "basic1", 0, "idemix")
	createAndDeleteSKIToken(t, ctx, db, "basic2", 0, "x509")

	// Query with very short duration to get recently deleted tokens
	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 10)
	require.NoError(t, err, "query should not error")

	// Find our test tokens
	found := make(map[string]bool)
	for _, tok := range tokens {
		if tok.TxID == "basic1" || tok.TxID == "basic2" {
			found[tok.TxID] = true
			// Verify token fields are populated correctly
			assert.NotEmpty(t, tok.TxID, "TxID should be populated")
			assert.NotEmpty(t, tok.OwnerIdentity, "OwnerIdentity should be populated")
			assert.NotEmpty(t, tok.OwnerType, "OwnerType should be populated")
			assert.False(t, tok.DeletedAt.IsZero(), "DeletedAt should be populated")
		}
	}

	assert.True(t, found["basic1"], "basic1 token should be found")
	assert.True(t, found["basic2"], "basic2 token should be found")
}

// tSKICleanupExcludeCleanedTokens: Exclusion logic - tokens with cleanup records should be excluded
func tSKICleanupExcludeCleanedTokens(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	// Create two deleted tokens
	createAndDeleteSKIToken(t, ctx, db, "cleaned1", 0, "idemix")
	createAndDeleteSKIToken(t, ctx, db, "uncleaned1", 0, "idemix")

	// Mark one as cleaned
	require.NoError(t, db.MarkTokenCleaned(ctx, "cleaned1", 0, "test_cleaner"))

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 100)
	require.NoError(t, err, "query should not error")

	// Verify cleaned token is not in results
	for _, tok := range tokens {
		assert.NotEqual(t, "cleaned1", tok.TxID, "cleaned token should not be returned")
	}

	// Verify uncleaned token is in results
	found := false
	for _, tok := range tokens {
		if tok.TxID == "uncleaned1" && tok.Index == 0 {
			found = true

			break
		}
	}
	assert.True(t, found, "uncleaned token should be in results")
}

// tSKICleanupTimeFiltering: Time filtering - only tokens older than duration
func tSKICleanupTimeFiltering(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	const gap = 1 * time.Second
	const duration = 500 * time.Millisecond

	// Create an old token
	createAndDeleteSKIToken(t, ctx, db, "old_token", 0, "idemix")

	// Wait long enough that old_token is comfortably older than `duration`.
	time.Sleep(gap)

	// Create a recent token
	createAndDeleteSKIToken(t, ctx, db, "recent_token", 0, "idemix")

	// Query with duration that should exclude the recent token
	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, duration, 100)
	require.NoError(t, err, "query should not error")

	// Verify old token is in results
	foundOld := false
	foundRecent := false
	for _, tok := range tokens {
		if tok.TxID == "old_token" {
			foundOld = true
		}
		if tok.TxID == "recent_token" {
			foundRecent = true
		}
	}

	assert.True(t, foundOld, "old token should be in results")
	assert.False(t, foundRecent, "recent token should not be in results")
}

// tSKICleanupLimitParameter: Limit parameter
func tSKICleanupLimitParameter(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	// Create more tokens than limit
	for i := range 10 {
		createAndDeleteSKIToken(t, ctx, db, fmt.Sprintf("limit_test_%d", i), 0, "idemix")
	}

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 5)
	require.NoError(t, err, "query should not error")

	// Count our test tokens in results
	count := 0
	for _, tok := range tokens {
		if strings.HasPrefix(tok.TxID, "limit_test_") {
			count++
		}
	}
	assert.LessOrEqual(t, count, 5, "should respect limit parameter")
}

// tSKICleanupOrderingBySpentAt: Ordering - results should be ordered by spent_at ascending
func tSKICleanupOrderingBySpentAt(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	// Create tokens with time delays to ensure different spent_at times
	createAndDeleteSKIToken(t, ctx, db, "order1", 0, "idemix")
	time.Sleep(10 * time.Millisecond)
	createAndDeleteSKIToken(t, ctx, db, "order2", 0, "idemix")
	time.Sleep(10 * time.Millisecond)
	createAndDeleteSKIToken(t, ctx, db, "order3", 0, "idemix")

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 100)
	require.NoError(t, err, "query should not error")

	// Find our test tokens in results
	var testTokens []driver2.DeletedToken
	for _, tok := range tokens {
		if tok.TxID == "order1" || tok.TxID == "order2" || tok.TxID == "order3" {
			testTokens = append(testTokens, tok)
		}
	}

	require.GreaterOrEqual(t, len(testTokens), 3, "should find all test tokens")

	// Verify ordering (oldest first)
	for i := 1; i < len(testTokens); i++ {
		assert.True(t, testTokens[i-1].DeletedAt.Before(testTokens[i].DeletedAt) ||
			testTokens[i-1].DeletedAt.Equal(testTokens[i].DeletedAt),
			"tokens should be ordered by DeletedAt ascending")
	}
}

// tSKICleanupMultipleOwnerTypes: Multiple owner types
func tSKICleanupMultipleOwnerTypes(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	createAndDeleteSKIToken(t, ctx, db, "idemix_token", 0, "idemix")
	createAndDeleteSKIToken(t, ctx, db, "x509_token", 0, "x509")
	createAndDeleteSKIToken(t, ctx, db, "htlc_token", 0, "htlc")

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 100)
	require.NoError(t, err, "query should not error")

	// Verify all owner types are present
	ownerTypes := make(map[string]bool)
	for _, tok := range tokens {
		if tok.TxID == "idemix_token" || tok.TxID == "x509_token" || tok.TxID == "htlc_token" {
			ownerTypes[tok.OwnerType] = true
		}
	}

	assert.True(t, ownerTypes["idemix"], "idemix owner type should be present")
	assert.True(t, ownerTypes["x509"], "x509 owner type should be present")
	assert.True(t, ownerTypes["htlc"], "htlc owner type should be present")
}

// tSKICleanupZeroLimit: Zero limit
func tSKICleanupZeroLimit(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	createAndDeleteSKIToken(t, ctx, db, "zero_limit", 0, "idemix")

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 0)
	require.NoError(t, err, "query with zero limit should not error")
	assert.Empty(t, tokens, "zero limit should return empty results")
}

// tSKICleanupAllTokensCleaned: All tokens already cleaned
func tSKICleanupAllTokensCleaned(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	// Create and immediately mark as cleaned
	createAndDeleteSKIToken(t, ctx, db, "all_cleaned1", 0, "idemix")
	createAndDeleteSKIToken(t, ctx, db, "all_cleaned2", 0, "idemix")

	require.NoError(t, db.MarkTokenCleaned(ctx, "all_cleaned1", 0, "cleaner"))
	require.NoError(t, db.MarkTokenCleaned(ctx, "all_cleaned2", 0, "cleaner"))

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 100)
	require.NoError(t, err, "query should not error")

	// Verify our cleaned tokens are not in results
	for _, tok := range tokens {
		assert.NotEqual(t, "all_cleaned1", tok.TxID, "cleaned token should not be returned")
		assert.NotEqual(t, "all_cleaned2", tok.TxID, "cleaned token should not be returned")
	}
}

// tSKICleanupMultipleIndices: Multiple indices for same transaction
func tSKICleanupMultipleIndices(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	createAndDeleteSKIToken(t, ctx, db, "multi_idx", 0, "idemix")
	createAndDeleteSKIToken(t, ctx, db, "multi_idx", 1, "idemix")
	createAndDeleteSKIToken(t, ctx, db, "multi_idx", 2, "idemix")

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 100)
	require.NoError(t, err, "query should not error")

	// Count how many indices we found
	count := 0
	for _, tok := range tokens {
		if tok.TxID == "multi_idx" {
			count++
		}
	}

	assert.Equal(t, 3, count, "should return all indices for the same transaction")
}

// tSKICleanupExcludeNonOwnedTokens: Non-owned tokens (auditor-only, issuer-only) must be excluded,
// since this node never holds the secret keys for tokens it does not own.
func tSKICleanupExcludeNonOwnedTokens(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	createAndDeleteNonOwnedToken := func(txID string, index uint64, ownerType string, auditor, issuer bool) {
		tr := driver2.TokenRecord{
			TxID:           txID,
			Index:          index,
			OwnerRaw:       []byte{1, 2, 3},
			OwnerType:      ownerType,
			OwnerIdentity:  fmt.Appendf(nil, "owner_%s_%d", txID, index),
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       "0x01",
			Type:           ABC,
			Amount:         big.NewInt(1),
			Owner:          false,
			Auditor:        auditor,
			Issuer:         issuer,
		}
		require.NoError(t, db.StoreToken(ctx, tr, nil))
		require.NoError(t, db.DeleteTokens(ctx, "deleter_tx", &token.ID{TxId: txID, Index: index}))
	}

	createAndDeleteNonOwnedToken("auditor_only", 0, "idemix", true, false)
	createAndDeleteNonOwnedToken("issuer_only", 0, "idemix", false, true)
	createAndDeleteSKIToken(t, ctx, db, "owned_control", 0, "idemix")

	tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 100)
	require.NoError(t, err, "query should not error")

	foundOwnedControl := false
	for _, tok := range tokens {
		assert.NotEqual(t, "auditor_only", tok.TxID, "auditor-only token should not be returned")
		assert.NotEqual(t, "issuer_only", tok.TxID, "issuer-only token should not be returned")
		if tok.TxID == "owned_control" {
			foundOwnedControl = true
		}
	}
	assert.True(t, foundOwnedControl, "owned token should still be returned")
}

// tSKICleanupSharedOwnerIdentity: an owner identity that owns several tokens keeps its keys until all
// of them are spent. The keys are derived from the owner identity alone, so they are shared by every
// token it owns, and deleting them while one is still unspent would make that token unspendable.
func tSKICleanupSharedOwnerIdentity(t *testing.T, ctx context.Context, db TestTokenDB) {
	t.Helper()
	storeOwnedToken := func(txID string, owner []byte, ownerType string) {
		require.NoError(t, db.StoreToken(ctx, driver2.TokenRecord{
			TxID:           txID,
			Index:          0,
			OwnerRaw:       []byte{1, 2, 3},
			OwnerType:      ownerType,
			OwnerIdentity:  owner,
			Ledger:         []byte("ledger"),
			LedgerMetadata: []byte{},
			Quantity:       "0x01",
			Type:           ABC,
			Amount:         big.NewInt(1),
			Owner:          true,
		}, []string{"alice"}))
	}
	pending := func() map[string]bool {
		tokens, err := db.GetDeletedTokensPendingSKICleanup(ctx, 0, 100)
		require.NoError(t, err, "query should not error")
		found := map[string]bool{}
		for _, tok := range tokens {
			found[tok.TxID] = true
		}

		return found
	}

	shared := []byte("shared_owner")
	storeOwnedToken("shared_a", shared, "idemix")
	storeOwnedToken("shared_b", shared, "idemix")
	require.NoError(t, db.DeleteTokens(ctx, "deleter_tx", &token.ID{TxId: "shared_a", Index: 0}))

	found := pending()
	assert.False(t, found["shared_a"], "a spent token must not be returned while its owner identity still owns an unspent token")

	require.NoError(t, db.DeleteTokens(ctx, "deleter_tx", &token.ID{TxId: "shared_b", Index: 0}))

	found = pending()
	assert.True(t, found["shared_a"], "once every token of the owner identity is spent, its tokens must be returned")
	assert.True(t, found["shared_b"], "once every token of the owner identity is spent, its tokens must be returned")

	// The same identity bytes under another owner type are a different identity and do not
	// hold the token back.
	other := []byte("other_type_owner")
	storeOwnedToken("other_type_a", other, "idemix")
	storeOwnedToken("other_type_b", other, "x509")
	require.NoError(t, db.DeleteTokens(ctx, "deleter_tx", &token.ID{TxId: "other_type_a", Index: 0}))

	found = pending()
	assert.True(t, found["other_type_a"], "an unspent token of another owner type must not hold the token back")
}
