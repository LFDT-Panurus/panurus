/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package db_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/stretchr/testify/require"
)

type fakeConfigService struct{}

func (fakeConfigService) ConfigurationFor(string, string, string) (driver.Configuration, error) {
	return fakeConfiguration{}, nil
}

// fakeConfiguration names the persistence "p1". The embedded interface is never called otherwise.
type fakeConfiguration struct{ driver.Configuration }

func (fakeConfiguration) UnmarshalKey(_ string, rawVal any) error {
	if p, ok := rawVal.(*driver2.PersistenceName); ok {
		*p = "p1"
	}

	return nil
}

// fakeStore runs background work.
type fakeStore struct {
	stops int
	err   error
}

func (s *fakeStore) Stop() error {
	s.stops++

	return s.err
}

type stoppable interface{ Stop() error }

// TestStoreServiceManagerStopStopsTheStoresItBuilt checks that Stop reaches every store the manager
// built, once each, and that a second Stop stops nothing again.
func TestStoreServiceManagerStopStopsTheStoresItBuilt(t *testing.T) {
	var built []*fakeStore
	m := db.NewStoreServiceManager(
		fakeConfigService{},
		"prefix",
		func(driver2.PersistenceName, ...string) (*fakeStore, error) {
			s := &fakeStore{err: errors.New("stop_err")}
			built = append(built, s)

			return s, nil
		},
		func(s *fakeStore) (*fakeStore, error) { return s, nil },
	)
	for _, ns := range []string{"ns1", "ns2"} {
		_, err := m.StoreServiceByTMSId(token.TMSID{Network: "n", Channel: "c", Namespace: ns})
		require.NoError(t, err)
	}
	require.Len(t, built, 2)

	s, ok := m.(stoppable)
	require.True(t, ok, "the manager must expose Stop")
	require.ErrorContains(t, s.Stop(), "stop_err")
	require.NoError(t, s.Stop())
	for _, b := range built {
		require.Equal(t, 1, b.stops)
	}
}

// TestStoreServiceManagerStopSkipsStoresWithoutBackgroundWork checks that a store with no Stop is left alone.
func TestStoreServiceManagerStopSkipsStoresWithoutBackgroundWork(t *testing.T) {
	m := db.NewStoreServiceManager(
		fakeConfigService{},
		"prefix",
		func(driver2.PersistenceName, ...string) (string, error) { return "plain", nil },
		func(s string) (string, error) { return s, nil },
	)
	_, err := m.StoreServiceByTMSId(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"})
	require.NoError(t, err)

	require.NoError(t, m.(stoppable).Stop())
}
