/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/finality"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/lookup"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

type fakeStopper struct {
	stops int
	err   error
}

func (f *fakeStopper) Stop() error {
	f.stops++

	return f.err
}

type stoppableFLM struct {
	finality.ListenerManager
	fakeStopper
}

type stoppableLLM struct {
	lookup.ListenerManager
	fakeStopper
}

func TestNetworkStopStopsEveryBackgroundService(t *testing.T) {
	recovery := &fakeStopper{}
	cleanup := &fakeStopper{err: errors.New("cleanup_err")}
	flm := &stoppableFLM{}
	llm := &stoppableLLM{}
	n := &Network{flm: flm, llm: llm}
	n.track(recovery)
	n.track(cleanup)

	err := n.Stop()
	require.ErrorContains(t, err, "cleanup_err")
	require.Equal(t, 1, recovery.stops)
	require.Equal(t, 1, cleanup.stops)
	require.Equal(t, 1, flm.stops)
	require.Equal(t, 1, llm.stops)

	// idempotent
	require.NoError(t, n.Stop())
	require.Equal(t, 1, recovery.stops)
	require.Equal(t, 1, flm.stops)
}

func TestNetworkStopWithPlainListenerManagers(t *testing.T) {
	n := &Network{}
	require.NoError(t, n.Stop())
}

var _ driver.Stopper = (*Network)(nil)
