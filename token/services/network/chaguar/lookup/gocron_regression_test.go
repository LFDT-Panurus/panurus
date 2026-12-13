/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/lookup"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubLookupCfg struct{}

func (stubLookupCfg) OnceInterval() time.Duration      { return 10 * time.Millisecond }
func (stubLookupCfg) OnceDeadline() time.Duration      { return 500 * time.Millisecond }
func (stubLookupCfg) PermanentInterval() time.Duration { return 10 * time.Millisecond }

func TestCronListenerManager_ImmediateCompletionRemovesJobAndOverwriteDoesNotLeak(t *testing.T) {
	t.Parallel()

	qs := &QueryService{}
	qs.GetStateReturns(&driver.VaultValue{Raw: []byte("found")}, nil)

	mgr, err := lookup.NewCronListenerManager(qs, stubLookupCfg{})
	require.NoError(t, err)
	defer func() { _ = mgr.Stop() }()

	var calls atomic.Int32
	listener := &Listener{}
	listener.OnStatusStub = func(_ context.Context, _ string, _ []byte) {
		calls.Add(1)
	}

	require.NoError(t, mgr.AddLookupListener("ns", "k1", listener))
	require.Eventually(t, func() bool { return calls.Load() == 1 }, time.Second, 5*time.Millisecond)
	// Wait several intervals to verify the job was removed and does not keep polling
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int32(1), calls.Load())

	// Overwriting a permanent listener with the same listener must remove the previous job
	// so only a single job continues polling.
	var permCalls atomic.Int32
	permListener := &Listener{}
	permListener.OnStatusStub = func(_ context.Context, _ string, _ []byte) {
		permCalls.Add(1)
	}
	require.NoError(t, mgr.AddPermanentLookupListener("ns", "k1", permListener))
	require.NoError(t, mgr.AddPermanentLookupListener("ns", "k2", permListener))
	require.Eventually(t, func() bool { return permCalls.Load() >= 1 }, time.Second, 5*time.Millisecond)
	require.NoError(t, mgr.RemoveLookupListener("k2", permListener))
	afterRemove := permCalls.Load()
	time.Sleep(50 * time.Millisecond)
	// If the overwritten job for k1 had leaked, it would still be firing after RemoveLookupListener.
	assert.Equal(t, afterRemove, permCalls.Load())
}

func TestCronListenerManager_StaleJobCompletionDoesNotKillReplacementJob(t *testing.T) {
	t.Parallel()

	k1Started := make(chan struct{})
	releaseK1 := make(chan struct{})
	var k2Found atomic.Bool

	qs := &QueryService{}
	qs.GetStateStub = func(_ context.Context, _ string, key string) (*driver.VaultValue, error) {
		switch key {
		case "k1":
			select {
			case <-k1Started:
			default:
				close(k1Started)
			}
			<-releaseK1

			return &driver.VaultValue{Raw: []byte("v1")}, nil
		case "k2":
			if k2Found.Load() {
				return &driver.VaultValue{Raw: []byte("v2")}, nil
			}

			return nil, nil
		default:
			return nil, nil
		}
	}

	mgr, err := lookup.NewCronListenerManager(qs, stubLookupCfg{})
	require.NoError(t, err)
	defer func() { _ = mgr.Stop() }()

	gotK2 := make(chan []byte, 1)
	listener := &Listener{}
	listener.OnStatusStub = func(_ context.Context, key string, val []byte) {
		if key == "k2" {
			select {
			case gotK2 <- val:
			default:
			}
		}
	}

	require.NoError(t, mgr.AddLookupListener("ns", "k1", listener))
	<-k1Started

	// Overwrite listener with k2 while k1's task is still in-flight
	require.NoError(t, mgr.AddLookupListener("ns", "k2", listener))
	// Let k1 complete and run its self-removal
	close(releaseK1)
	time.Sleep(30 * time.Millisecond)

	// Now make k2 available: its job must still be alive and notify listener
	k2Found.Store(true)
	select {
	case v := <-gotK2:
		assert.Equal(t, []byte("v2"), v)
	case <-time.After(time.Second):
		t.Fatal("replacement job for k2 was killed by stale k1 completion")
	}
}
