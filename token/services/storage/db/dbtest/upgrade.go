/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package dbtest

import (
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// UpgradePrefix is the table prefix of the databases of the upgrade fixtures.
	UpgradePrefix = "legacy"
	// UpgradeDir is the directory of the upgrade fixtures, relative to the sql packages.
	UpgradeDir = "../../dbtest/testdata/upgrade"
)

// UpgradeReleases are the releases that have a fixture: a database that the release created, with
// the rows its stores wrote.
var UpgradeReleases = []string{"v0.21.0", "v0.29.0"}

// UpgradeScript returns the script of a fixture of release: "schema.sql", or "data.sql".
func UpgradeScript(t *testing.T, release, name string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(UpgradeDir, release, name))
	require.NoError(t, err)

	return string(raw)
}

// UpgradeTest opens the stores of d, the driver of a database that a release created, with the
// current code, and reads the rows the release wrote back. It then writes through the columns that
// the release lacked, to check that the migration added them. d must use the table prefix
// UpgradePrefix and the TMS [n, c, ns], as the fixtures do.
func UpgradeTest(t *testing.T, d driver.Driver, release string) {
	t.Helper()
	ctx := t.Context()
	params := []string{"n", "c", "ns"}

	// The token store comes first: the token lock schema references the tokens table.
	tokens, err := d.NewToken("", params...)
	require.NoError(t, err)
	_, err = d.NewTokenLock("", params...)
	require.NoError(t, err)
	identity, err := d.NewIdentity("", params...)
	require.NoError(t, err)
	wallet, err := d.NewWallet("", params...)
	require.NoError(t, err)
	keys, err := d.NewKeyStore("", params...)
	require.NoError(t, err)
	owner, err := d.NewOwnerTransaction("", params...)
	require.NoError(t, err)
	audit, err := d.NewAuditTransaction("", params...)
	require.NoError(t, err)
	endorser, err := d.NewEndorser("", params...)
	require.NoError(t, err)

	// What the release wrote reads back.
	exists, err := tokens.TransactionExists(ctx, "tx2")
	require.NoError(t, err)
	assert.True(t, exists)
	pp, err := tokens.PublicParams(ctx)
	require.NoError(t, err)
	assert.Equal(t, []byte("publicparams"), pp)
	balance, err := tokens.Balance(ctx, "alice", "USD")
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(100), balance)
	unspent, err := iterators.ReadAllValues(mustIterator(t, tokens, "alice"))
	require.NoError(t, err)
	require.Len(t, unspent, 1)
	assert.Equal(t, token.ID{TxId: "tx2", Index: 0}, unspent[0].Id)

	status, _, err := owner.GetStatus(ctx, "tx1")
	require.NoError(t, err)
	assert.Equal(t, driver.Pending, status)
	status, msg, err := owner.GetStatus(ctx, "tx2")
	require.NoError(t, err)
	assert.Equal(t, driver.Confirmed, status)
	assert.Equal(t, "ok", msg)
	request, err := owner.GetTokenRequest(ctx, "tx2")
	require.NoError(t, err)
	assert.Equal(t, []byte("request2"), request)
	status, _, err = audit.GetStatus(ctx, "atx1")
	require.NoError(t, err)
	assert.Equal(t, driver.Confirmed, status)

	found, err := identity.ConfigurationExists(ctx, "alice", "idemix", "file:alice")
	require.NoError(t, err)
	assert.True(t, found)
	walletIDs, err := wallet.GetWalletIDs(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"alice"}, walletIDs)

	var v string
	require.NoError(t, keys.Get("k1", &v))
	assert.Equal(t, "v1", v)

	status, _, err = endorser.GetStatus(ctx, "etx1")
	require.NoError(t, err)
	assert.Equal(t, driver.Pending, status, "an approved request of the release stays approved: the column rejected defaults to false")

	// The columns that the release lacked work: spending the token of the release sets
	// ownership.spent, and the failure record of the endorser sets rejected and reason.
	require.NoError(t, tokens.DeleteTokens(ctx, "spender", &token.ID{TxId: "tx2", Index: 0}))
	balance, err = tokens.Balance(ctx, "alice", "USD")
	require.NoError(t, err)
	assert.Zero(t, balance.Sign(), "the token of the release is spent")
	unspent, err = iterators.ReadAllValues(mustIterator(t, tokens, "alice"))
	require.NoError(t, err)
	assert.Empty(t, unspent)
	require.NoError(t, endorser.RecordValidationFailure(ctx, "etx9", []byte("bad"), nil, "malformed"))
	failures, err := endorser.QueryValidationFailures(ctx, driver.QueryValidationFailureRecordsParams{})
	require.NoError(t, err)
	records, err := iterators.ReadAllValues(failures)
	require.NoError(t, err)
	require.NotEmpty(t, records)
	assert.Equal(t, "malformed", records[len(records)-1].Reason)
}

func mustIterator(t *testing.T, tokens driver.TokenStore, wallet string) iterators.Iterator[*token.UnspentToken] {
	t.Helper()

	it, err := tokens.UnspentTokensIteratorBy(t.Context(), wallet, "USD")
	require.NoError(t, err)

	return it
}
