/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package vault_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core"
	coremock "github.com/LFDT-Panurus/panurus/token/core/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	drivermock "github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/sdk/vault"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	auditmock "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/mock"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/sqlite"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	tokenmock "github.com/LFDT-Panurus/panurus/token/services/storage/tokendb/mock"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	ttxmock "github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/multiplexed"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"
	"github.com/stretchr/testify/require"
)

func ppBytes(t *testing.T, raw string) []byte {
	t.Helper()
	b, err := json.Marshal(&pp.PublicParameters{Identifier: "test.v1", Raw: []byte(raw)})
	require.NoError(t, err)

	return b
}

// startTMS builds a fresh TMS provider over pps, as a node restart does, resolves the TMS, and
// returns the public parameters the driver was given.
func startTMS(t *testing.T, pps core.PublicParametersStorage, ledger []byte, fetchErr error) []byte {
	t.Helper()
	cfg := &coremock.ConfigService{}
	cfg.ConfigurationForReturns(nil, errors.New("no config"))
	d := &drivermock.Driver{}
	ppm := &drivermock.PublicParameters{}
	ppm.TokenDriverNameReturns("test")
	ppm.TokenDriverVersionReturns(1)
	d.PublicParametersFromBytesReturns(ppm, nil)
	d.NewTokenServiceReturns(&drivermock.TokenManagerService{}, nil)
	fetcher := &drivermock.PublicParamsFetcher{}
	fetcher.FetchReturns(ledger, fetchErr)

	provider := core.NewTMSProvider(cfg, pps, core.NewTokenDriverService([]core.NamedFactory[driver.Driver]{
		{Name: core.TokenDriverIdentifier("test.v1"), Driver: d},
	}))
	_, err := provider.GetTokenManagerService(driver.ServiceOptions{
		Network: "n", Channel: "c", Namespace: "ns", PublicParamsFetcher: fetcher,
	})
	require.NoError(t, err)
	require.Equal(t, 1, d.NewTokenServiceCallCount())
	_, raw := d.NewTokenServiceArgsForCall(0)

	return raw
}

// GHSA-5v9q-94r4-qm8h: a node whose storage was poisoned before the upgrade runs on the ledger's
// public parameters at the first start with a reachable peer, and keeps them at a later start
// where the ledger cannot be read.
func TestPoisonedStorageIsRepairedByTheLedger(t *testing.T) {
	ctx := t.Context()
	cfg := multiplexed.MockTypeConfig(fscSqlite.Persistence, fscSqlite.Config{
		DataSource:   (&url.URL{Scheme: "file", Path: path.Join(t.TempDir(), "db.sqlite"), RawQuery: "_pragma=busy_timeout(20000)"}).String(),
		TablePrefix:  "pps",
		MaxOpenConns: 10,
	})
	store, err := sqlite.NewDriver(cfg).NewToken("", "n", "c", "ns")
	require.NoError(t, err)

	genuine, forged := ppBytes(t, "genuine"), ppBytes(t, "forged")
	require.NoError(t, store.StorePublicParams(ctx, genuine))
	require.NoError(t, store.StorePublicParams(ctx, forged))

	tokenMgr := &tokenmock.TokenStoreServiceManager{}
	tokenMgr.StoreServiceByTMSIdReturns(&tokendb.StoreService{TokenStore: store}, nil)
	ttxMgr := &ttxmock.TTXStoreServiceManager{}
	ttxMgr.StoreServiceByTMSIdReturns(&ttxdb.StoreService{}, nil)
	auditMgr := &auditmock.AuditStoreServiceManager{}
	auditMgr.StoreServiceByTMSIdReturns(&auditdb.StoreService{}, nil)
	pps := &vault.PublicParamsStorage{Provider: vault.NewVaultProvider(tokenMgr, ttxMgr, auditMgr)}

	stored, err := pps.PublicParams(ctx, "n", "c", "ns")
	require.NoError(t, err)
	require.Equal(t, forged, stored, "precondition: the forged copy is the newest")

	require.Equal(t, genuine, startTMS(t, pps, genuine, nil), "start with the ledger reachable")
	stored, err = pps.PublicParams(ctx, "n", "c", "ns")
	require.NoError(t, err)
	require.Equal(t, genuine, stored, "the ledger copy is now the newest stored one")

	require.Equal(t, genuine, startTMS(t, pps, nil, errors.New("peers unreachable")), "restart with the ledger unreachable")
}
