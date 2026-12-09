/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package inmemory

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"

	"github.com/LFDT-Panurus/panurus/token/token"
)

// BenchmarkLockerContention measures lock/unlock throughput under concurrent
// load. Workers are spread over a varying number of owners: owners=1 puts
// every worker on one shard — approximating the old single global mutex —
// while owners=workers gives every worker its own shard.
func BenchmarkLockerContention(b *testing.B) {
	const workers = 32
	for _, owners := range []int{1, 8, 32} {
		b.Run(fmt.Sprintf("workers=%d/owners=%d", workers, owners), func(b *testing.B) {
			mock := newMockTXStatusProvider()
			d := NewLocker(mock, 10*time.Minute, time.Minute).(*locker)
			b.Cleanup(func() { _ = d.Stop() })

			ownerOf := make([]string, workers)
			for w := range workers {
				ownerOf[w] = fmt.Sprintf("owner-%d", w%owners)
			}
			runWorkers(b, workers, func(w int, i int64) bool {
				owner := ownerOf[w]
				id := &token.ID{TxId: fmt.Sprintf("tok-%s-%d", owner, i), Index: 0}
				if _, err := d.Lock(context.Background(), owner, id, fmt.Sprintf("tx-%d", i), false); err != nil {
					b.Error(err)

					return false
				}
				d.UnlockIDs(context.Background(), owner, id)

				return true
			})
		})
	}
}

// BenchmarkLockerContentionWithSlowReclaim is the scenario the sharding
// targets: one owner is stuck in a reclaim whose status lookup is slow
// (e.g. a database round trip), while other owners keep locking. With one
// shared lock, everybody waits behind the slow reclaim; with per-owner
// shards, only the slow owner does.
func BenchmarkLockerContentionWithSlowReclaim(b *testing.B) {
	const workers = 8
	const statusDelay = 100 * time.Microsecond
	for _, owners := range []int{1, workers} {
		b.Run(fmt.Sprintf("workers=%d/owners=%d", workers, owners), func(b *testing.B) {
			mock := newMockTXStatusProvider()
			mock.setGetStatusHook(func(string) { time.Sleep(statusDelay) })
			d := NewLocker(mock, 10*time.Minute, time.Minute).(*locker)
			b.Cleanup(func() { _ = d.Stop() })

			// Every worker's tokens are pre-locked by a Pending tx, so each
			// Lock attempt takes the reclaim path and pays the status lookup.
			mock.setStatus("tx-holder", dbdriver.Pending)
			ids := make([]*token.ID, workers)
			ownersOf := make([]string, workers)
			for w := range workers {
				ownersOf[w] = fmt.Sprintf("owner-%d", w%owners)
				ids[w] = &token.ID{TxId: fmt.Sprintf("tok-%d", w), Index: 0}
				if _, err := d.Lock(context.Background(), ownersOf[w], ids[w], "tx-holder", false); err != nil {
					b.Fatal(err)
				}
			}

			runWorkers(b, workers, func(w int, i int64) bool {
				// reclaim fails (holder is Pending) after paying the
				// status lookup under the shard lock
				_, _ = d.Lock(context.Background(), ownersOf[w], ids[w], fmt.Sprintf("tx-%d", i), true)

				return true
			})
		})
	}
}

// runWorkers resets the timer and runs b.N operations spread over workers goroutines. op
// gets the worker's index and the operation's index, and returns false to stop its worker.
func runWorkers(b *testing.B, workers int, op func(w int, i int64) bool) {
	b.Helper()
	var next atomic.Int64
	b.ResetTimer()
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for {
				i := next.Add(1) - 1
				if i >= int64(b.N) || !op(w, i) {
					return
				}
			}
		})
	}
	wg.Wait()
}
