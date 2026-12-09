/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client/mock"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/pp"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

var _ driver.Stopper = (*Driver)(nil)

type countingStopper struct {
	stops atomic.Int32
	err   error
}

func (s *countingStopper) Stop() error {
	s.stops.Add(1)

	return s.err
}

// TestDriverStopEndsTheWatchersAndTheRecoveries checks that Stop ends the public-parameters watcher
// goroutine and every recovery sweep, returns the joined errors, and that a second Stop is harmless.
func TestDriverStopEndsTheWatchersAndTheRecoveries(t *testing.T) {
	c := validConfig()
	c.applyDefaults()
	c.Finality.PollInterval = 5 * time.Millisecond
	require.NoError(t, c.Validate())

	recovery := &countingStopper{err: errors.New("recovery_err")}
	d := &Driver{
		watchers:    map[string]*pp.Watcher{},
		recoveries:  map[string][]driver.Stopper{"tms": {recovery}},
		tmsProvider: token2.NewManagementServiceProvider(nil, &fakeTokenManagerServiceProvider{updateErr: map[string]error{}}, nil, nil, nil, nil),
	}
	var polls atomic.Int64
	evmClient := &mock.EVMClient{}
	evmClient.CallStub = func(context.Context, client.Address, []byte, string) ([]byte, error) {
		polls.Add(1)

		return nil, nil
	}
	d.watchPublicParams("evm-net", "", []NamespaceConfig{{Namespace: "token", Config: c}}, evmClient)
	require.Eventually(t, func() bool { return polls.Load() > 0 }, time.Second, 5*time.Millisecond)

	require.ErrorContains(t, d.Stop(), "recovery_err")
	require.NoError(t, d.Stop())

	require.Equal(t, int32(1), recovery.stops.Load())
	settled := polls.Load()
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, settled, polls.Load(), "the watcher must not poll after Stop")
}

// TestDriverStopStartsNothingAfterwards checks that a watcher or a recovery requested after Stop is not started.
func TestDriverStopStartsNothingAfterwards(t *testing.T) {
	c := validConfig()
	c.applyDefaults()
	c.Finality.PollInterval = 5 * time.Millisecond
	require.NoError(t, c.Validate())

	d := &Driver{
		watchers:    map[string]*pp.Watcher{},
		recoveries:  map[string][]driver.Stopper{},
		tmsProvider: token2.NewManagementServiceProvider(nil, &fakeTokenManagerServiceProvider{updateErr: map[string]error{}}, nil, nil, nil, nil),
	}
	require.NoError(t, d.Stop())

	var polls atomic.Int64
	evmClient := &mock.EVMClient{}
	evmClient.CallStub = func(context.Context, client.Address, []byte, string) ([]byte, error) {
		polls.Add(1)

		return nil, nil
	}
	d.watchPublicParams("evm-net", "", []NamespaceConfig{{Namespace: "token", Config: c}}, evmClient)
	time.Sleep(50 * time.Millisecond)

	require.Empty(t, d.watchers)
	require.Zero(t, polls.Load())
}
