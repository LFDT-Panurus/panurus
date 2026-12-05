/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"testing"
	"time"

	tokensdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/guard"
	"github.com/stretchr/testify/require"
)

type stopper interface{ Stop() error }

// TestTokenStoreStopEndsTheNotifier checks, on a real Postgres, that Stop on the store the driver
// hands out ends the LISTEN goroutine the first Subscribe started, and leaves the pool usable.
func TestTokenStoreStopEndsTheNotifier(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	d := NewDriver(postgresCfg(pgConnStr, "stoptoken"))
	store, err := d.NewToken("")
	require.NoError(t, err)
	guarded := guard.WrapToken(store, guard.DefaultPolicy())

	n, err := guarded.Notifier()
	require.NoError(t, err)
	tn, ok := n.(*TokenNotifier)
	require.True(t, ok)
	require.NoError(t, n.Subscribe(func(_ tokensdriver.Operation, _ tokensdriver.TokenRecordReference) {}))
	require.True(t, listenerStarted(tn.Notifier), "Subscribe starts the LISTEN goroutine")

	s, ok := guarded.(stopper)
	require.True(t, ok)
	require.NoError(t, s.Stop())
	require.NoError(t, s.Stop())

	select {
	case _, open := <-tn.ListenerError():
		require.False(t, open, "the notifier is closed")
	case <-time.After(5 * time.Second):
		t.Fatal("the notifier is still open after Stop")
	}
	require.ErrorIs(t, n.Subscribe(func(_ tokensdriver.Operation, _ tokensdriver.TokenRecordReference) {}), ErrNotifierClosed)

	// the pool stays open: it belongs to FSC
	_, err = guarded.GetTokens(t.Context())
	require.NoError(t, err)
}

func listenerStarted(n *Notifier) bool {
	n.mu.Lock()
	defer n.mu.Unlock()

	return n.listenerStarted
}
