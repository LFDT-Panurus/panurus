/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/core"
	"github.com/LFDT-Panurus/panurus/token/core/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	drivermock "github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/pp"
	"github.com/stretchr/testify/require"
)

func newPriorityProvider(t *testing.T, stored, ledger []byte, fetchErr error) (*core.TMSProvider, *drivermock.Driver, *drivermock.PublicParamsFetcher) {
	t.Helper()
	const id = "test.v1"
	storage := &mock.PublicParametersStorage{}
	storage.PublicParamsReturns(stored, nil)
	fetcher := &drivermock.PublicParamsFetcher{}
	fetcher.FetchReturns(ledger, fetchErr)
	cfg := &mock.ConfigService{}
	cfg.ConfigurationForReturns(nil, errors.New("no config"))

	d := &drivermock.Driver{}
	ppm := &drivermock.PublicParameters{}
	ppm.TokenDriverNameReturns("test")
	ppm.TokenDriverVersionReturns(1)
	d.PublicParametersFromBytesReturns(ppm, nil)
	d.NewTokenServiceReturns(&drivermock.TokenManagerService{}, nil)

	return core.NewTMSProvider(cfg, storage, core.NewTokenDriverService([]core.NamedFactory[driver.Driver]{
		{Name: core.TokenDriverIdentifier(id), Driver: d},
	})), d, fetcher
}

func marshalPP(t *testing.T, raw string) []byte {
	t.Helper()
	b, err := json.Marshal(&pp.PublicParameters{Identifier: "test.v1", Raw: []byte(raw)})
	require.NoError(t, err)

	return b
}

// GHSA-5v9q-94r4-qm8h: at start a stored value that differs from the ledger's must not win.
func TestStartPrefersLedgerOverStorage(t *testing.T) {
	hostile, genuine := marshalPP(t, "hostile"), marshalPP(t, "genuine")
	provider, d, fetcher := newPriorityProvider(t, hostile, genuine, nil)

	_, err := provider.GetTokenManagerService(driver.ServiceOptions{
		Network: "n", Channel: "c", Namespace: "ns", PublicParamsFetcher: fetcher,
	})
	require.NoError(t, err)

	require.Equal(t, 1, d.NewTokenServiceCallCount())
	_, raw := d.NewTokenServiceArgsForCall(0)
	require.Equal(t, genuine, raw, "the ledger copy wins over the stored one")
}

// A node that cannot reach the ledger at start still comes up from its storage.
func TestStartFallsBackToStorageWhenLedgerUnreachable(t *testing.T) {
	stored := marshalPP(t, "stored")
	provider, d, fetcher := newPriorityProvider(t, stored, nil, errors.New("peers unreachable"))

	_, err := provider.GetTokenManagerService(driver.ServiceOptions{
		Network: "n", Channel: "c", Namespace: "ns", PublicParamsFetcher: fetcher,
	})
	require.NoError(t, err)

	_, raw := d.NewTokenServiceArgsForCall(0)
	require.Equal(t, stored, raw)
}

// An unreachable ledger must not hold the start beyond the fetch timeout.
func TestStartDoesNotWaitForeverForLedger(t *testing.T) {
	stored := marshalPP(t, "stored")
	provider, d, fetcher := newPriorityProvider(t, stored, nil, nil)
	release := make(chan struct{})
	defer close(release)
	fetcher.FetchStub = func() ([]byte, error) {
		<-release

		return nil, errors.New("late")
	}
	provider.SetFetchTimeout(20 * time.Millisecond)

	start := time.Now()
	_, err := provider.GetTokenManagerService(driver.ServiceOptions{
		Network: "n", Channel: "c", Namespace: "ns", PublicParamsFetcher: fetcher,
	})
	require.NoError(t, err)
	require.Less(t, time.Since(start), 5*time.Second)

	_, raw := d.NewTokenServiceArgsForCall(0)
	require.Equal(t, stored, raw)
}

type writableStorage struct {
	*mock.PublicParametersStorage
	stored [][]byte
	err    error
}

func (w *writableStorage) StorePublicParams(_ context.Context, _, _, _ string, raw []byte) error {
	w.stored = append(w.stored, raw)

	return w.err
}

func newWritableProvider(t *testing.T, ledger []byte, storeErr error) (*core.TMSProvider, *writableStorage, *drivermock.PublicParamsFetcher) {
	t.Helper()
	fetcher := &drivermock.PublicParamsFetcher{}
	fetcher.FetchReturns(ledger, nil)
	base := &mock.PublicParametersStorage{}
	base.PublicParamsReturns(marshalPP(t, "hostile"), nil)
	ws := &writableStorage{PublicParametersStorage: base, err: storeErr}
	cfg := &mock.ConfigService{}
	cfg.ConfigurationForReturns(nil, errors.New("no config"))
	d := &drivermock.Driver{}
	ppm := &drivermock.PublicParameters{}
	ppm.TokenDriverNameReturns("test")
	ppm.TokenDriverVersionReturns(1)
	d.PublicParametersFromBytesReturns(ppm, nil)
	d.NewTokenServiceReturns(&drivermock.TokenManagerService{}, nil)

	return core.NewTMSProvider(cfg, ws, core.NewTokenDriverService([]core.NamedFactory[driver.Driver]{
		{Name: core.TokenDriverIdentifier("test.v1"), Driver: d},
	})), ws, fetcher
}

// GHSA-5v9q-94r4-qm8h: the ledger public parameters accepted at start replace the stored copy.
func TestStartStoresLedgerPublicParams(t *testing.T) {
	genuine := marshalPP(t, "genuine")
	provider, ws, fetcher := newWritableProvider(t, genuine, nil)

	_, err := provider.GetTokenManagerService(driver.ServiceOptions{
		Network: "n", Channel: "c", Namespace: "ns", PublicParamsFetcher: fetcher,
	})
	require.NoError(t, err)
	require.Equal(t, [][]byte{genuine}, ws.stored)
}

// A storage failure does not stop the start.
func TestStartSurvivesStoreFailure(t *testing.T) {
	provider, ws, fetcher := newWritableProvider(t, marshalPP(t, "genuine"), errors.New("disk full"))

	_, err := provider.GetTokenManagerService(driver.ServiceOptions{
		Network: "n", Channel: "c", Namespace: "ns", PublicParamsFetcher: fetcher,
	})
	require.NoError(t, err)
	require.Len(t, ws.stored, 1)
}

// Public parameters that do not come from the ledger are not written back.
func TestStartDoesNotStoreStoragePublicParams(t *testing.T) {
	provider, ws, _ := newWritableProvider(t, nil, nil)

	_, err := provider.GetTokenManagerService(driver.ServiceOptions{Network: "n", Channel: "c", Namespace: "ns"})
	require.NoError(t, err)
	require.Empty(t, ws.stored)
}
