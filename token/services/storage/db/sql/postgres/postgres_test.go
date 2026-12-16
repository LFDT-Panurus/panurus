/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/storagetest"

	dbtest2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/dbtest"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/postgres"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/postgres/postgrestest"
	"github.com/stretchr/testify/require"
)

func TestTokens(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	cfg := func(name string) driver.Driver { return NewDriver(postgresCfg(pgConnStr, name)) }
	dbtest2.TokensTest(t, cfg)
	// Only NUMERIC(78, 0) on Postgres keeps full precision for amounts wider than int64,
	// so this case is not part of the shared suite.
	dbtest2.TokensTestCase(t, cfg, "BigAmountRoundTrip", dbtest2.TBigAmountRoundTrip)
	dbtest2.TokensTestCase(t, cfg, "WideAmountBounds", dbtest2.TWideAmountBounds)
}

func TestTransactions(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	dbtest2.TransactionsTest(t, func(name string) driver.Driver { return NewDriver(postgresCfg(pgConnStr, name)) })
}

func TestTokenLocks(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	dbtest2.TokenLocksTest(t, func(name string) driver.Driver { return NewDriver(postgresCfg(pgConnStr, name)) })
}

func TestWallet(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	dbtest2.WalletTest(t, func(name string) driver.Driver { return NewDriver(postgresCfg(pgConnStr, name)) })
}

func TestIdentity(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	dbtest2.IdentityTest(t, func(name string) driver.Driver { return NewDriver(postgresCfg(pgConnStr, name)) })
}

func TestKeyStore(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	dbtest2.KeyStoreTest(t, func(name string) driver.Driver { return NewDriver(postgresCfg(pgConnStr, name)) })
}

func TestEndorser(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	dbtest2.EndorserTest(t, func(name string) driver.Driver { return NewDriver(postgresCfg(pgConnStr, name)) })
}

func postgresCfg(pgConnStr string, name string) driver.Config {
	return storagetest.MockTypeConfig(fscPostgres.Persistence, fscPostgres.Config{
		DataSource:   pgConnStr,
		TablePrefix:  name,
		MaxOpenConns: 10,
	})
}

func startContainer(t *testing.T) (func(), string) {
	t.Helper()
	cfg := postgrestest.DefaultConfig(postgrestest.WithDBName("test-db"))
	terminate, _, err := postgrestest.StartPostgres(t.Context(), cfg, nil)
	require.NoError(t, err)

	return terminate, cfg.DataSource()
}
