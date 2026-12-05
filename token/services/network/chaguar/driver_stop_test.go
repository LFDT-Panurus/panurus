/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package chaguar

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/finality/queue"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

var _ driver.Stopper = (*Driver)(nil)

// TestDriverStopShutsDownTheEventQueue checks that Stop ends the queue workers NewDriver starts,
// and that a second Stop returns no error.
func TestDriverStopShutsDownTheEventQueue(t *testing.T) {
	ignore := goleak.IgnoreCurrent()
	q, err := queue.NewEventQueue(queue.Config{Workers: 2, QueueSize: 4, MetricsProvider: &disabled.Provider{}})
	require.NoError(t, err)
	require.Error(t, goleak.Find(ignore), "the workers run until the queue shuts down")
	d := &Driver{queue: q}

	require.NoError(t, d.Stop())
	require.NoError(t, d.Stop())
	require.True(t, q.Stats().IsClosed)
	require.NoError(t, goleak.Find(ignore))
}
