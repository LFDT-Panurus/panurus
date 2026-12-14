/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cleanup

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type blockingSKIProvider struct {
	entered   chan struct{}
	exited    chan struct{}
	closeOnce sync.Once
}

func (p *blockingSKIProvider) GetSKIsFromIdentity(ctx context.Context, _ []byte, _ string) ([]string, error) {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	p.closeOnce.Do(func() { close(p.exited) })

	return nil, ctx.Err()
}

type noopKeystoreProvider struct{}

func (noopKeystoreProvider) Keystore(token.TMSID) (Keystore, error) { return nil, nil }

func TestCleanupTokens_RespectsCallerContextAndWaitsForWorkers(t *testing.T) {
	skiProv := &blockingSKIProvider{
		entered: make(chan struct{}, 1),
		exited:  make(chan struct{}),
	}
	// Deliberately leave m.ctx nil to verify cleanupTokens selects on ctx.Done(), not m.ctx.Done().
	m := NewManager(
		logging.MustGetLogger(),
		nil,
		skiProv,
		noopKeystoreProvider{},
		token.TMSID{Network: "n", Channel: "c", Namespace: "ns"},
		Config{WorkerCount: 1},
	)

	ctx, cancel := context.WithCancel(context.Background())
	tokens := []DeletedToken{
		{TxID: "tx1", Index: 0, OwnerIdentity: []byte("id1")},
		{TxID: "tx2", Index: 0, OwnerIdentity: []byte("id2")},
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- m.cleanupTokens(ctx, tokens)
	}()

	select {
	case <-skiProv.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("worker never started")
	}

	cancel()

	select {
	case err := <-errCh:
		require.ErrorIs(t, err, context.Canceled)
		assert.Contains(t, err.Error(), "cleanup tokens cancelled")
	case <-time.After(2 * time.Second):
		t.Fatal("cleanupTokens did not return after ctx cancellation")
	}

	// Worker must have already exited before cleanupTokens returned.
	select {
	case <-skiProv.exited:
	default:
		t.Fatal("cleanupTokens returned before worker finished")
	}
}
