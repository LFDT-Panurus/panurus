/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package queue_test

import (
	"context"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/finality/queue"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
	"github.com/stretchr/testify/require"
)

type blockingEvent struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingEvent) Process(_ context.Context) error {
	if b.started != nil {
		close(b.started)
	}
	<-b.release

	return nil
}

func TestEventQueue_ShutdownDoesNotDeadlockWithEnqueueBlocking(t *testing.T) {
	t.Parallel()

	eq, err := queue.NewEventQueue(queue.Config{
		Workers:         1,
		QueueSize:       1,
		MetricsProvider: &disabled.Provider{},
	})
	require.NoError(t, err)

	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	// Block the single worker and fill the queue buffer (size 1)
	require.NoError(t, eq.Enqueue(&blockingEvent{started: started, release: release}))
	<-started
	require.NoError(t, eq.Enqueue(&blockingEvent{release: release}))

	// EnqueueBlocking with context.Background() (no timeout!) blocks on the full queue
	enqErrCh := make(chan error, 1)
	go func() {
		enqErrCh <- eq.EnqueueBlocking(context.Background(), &blockingEvent{release: release})
	}()

	// Give EnqueueBlocking a moment to acquire RLock and enter select
	time.Sleep(20 * time.Millisecond)

	// Shutdown must NOT deadlock — it cancels eq.ctx first, unblocking EnqueueBlocking
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- eq.Shutdown(50 * time.Millisecond)
	}()

	select {
	case enqErr := <-enqErrCh:
		require.ErrorIs(t, enqErr, queue.ErrQueueClosed)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("EnqueueBlocking remained deadlocked after Shutdown")
	}

	select {
	case shutErr := <-shutdownDone:
		// Worker is still blocked until defer close(release), so timeout error is expected
		require.ErrorIs(t, shutErr, queue.ErrShutdownTimeout)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Shutdown deadlocked and never reached its timeout")
	}
}
