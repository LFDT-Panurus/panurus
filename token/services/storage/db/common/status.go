/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"sync"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
)

// StatusEvent models an event related to the status of a transaction
type StatusEvent struct {
	//nolint:containedctx // per-event context carried through the notification channel, not a per-request context on a service
	Ctx               context.Context
	TxID              string
	ValidationCode    driver.TxStatus
	ValidationMessage string
}

type StatusSupport struct {
	listeners      map[string][]chan StatusEvent
	mutex          sync.RWMutex
	pollingTimeout time.Duration
}

func NewStatusSupport() *StatusSupport {
	return &StatusSupport{
		listeners:      map[string][]chan StatusEvent{},
		pollingTimeout: 1 * time.Second,
	}
}

func (c *StatusSupport) AddStatusListener(txID string, ch chan StatusEvent) {
	if ch == nil {
		return
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()

	ls, ok := c.listeners[txID]
	if !ok {
		ls = []chan StatusEvent{}
	}
	ls = append(ls, ch)
	c.listeners[txID] = ls
}

// ListenerTxIDs returns the tx ids that currently have at least one
// registered status listener. Used by fallback pollers to scope batch
// status lookups to transactions someone is actually waiting on.
func (c *StatusSupport) ListenerTxIDs() []string {
	c.mutex.RLock()
	defer c.mutex.RUnlock()

	txIDs := make([]string, 0, len(c.listeners))
	for txID := range c.listeners {
		txIDs = append(txIDs, txID)
	}

	return txIDs
}

func (c *StatusSupport) DeleteStatusListener(txID string, ch chan StatusEvent) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	ls, ok := c.listeners[txID]
	if !ok {
		return
	}
	for i, l := range ls {
		if l == ch {
			// Remove element using copy instead of append for better performance
			// copy shifts elements left in-place without allocations
			copy(ls[i:], ls[i+1:])
			// Zero out the last element to allow garbage collector to reclaim the memory
			ls[len(ls)-1] = nil
			// Shrink the slice
			ls = ls[:len(ls)-1]
			if len(ls) == 0 {
				// Remove the map entry when no listeners remain
				// to prevent memory leak from accumulating empty slices
				delete(c.listeners, txID)
			} else {
				c.listeners[txID] = ls
			}

			return
		}
	}
}

func (c *StatusSupport) Notify(event StatusEvent) {
	if event.Ctx == nil {
		event.Ctx = context.Background()
	}
	logger.DebugfContext(event.Ctx, "Start notify for [%s]", event.TxID)
	defer logger.DebugfContext(event.Ctx, "Notified for [%s]", event.TxID)
	c.mutex.RLock()
	listeners := c.listeners[event.TxID]
	if len(listeners) == 0 {
		c.mutex.RUnlock()

		return
	}
	// clone listeners and release lock
	clone := make([]chan StatusEvent, len(listeners))
	copy(clone, listeners)
	c.mutex.RUnlock()

	for _, listener := range clone {
		c.safeSend(event, listener)
	}
}

// safeSend sends the event to the listener channel without panicking if the
// channel has been concurrently closed by its consumer. After the RLock in
// Notify is released, a consumer may call DeleteStatusListener followed by
// close(ch); a bare send would panic on a closed channel, which the deferred
// recover below turns into a log line instead of a crash.
//
// event.Ctx.Done() and pollingTimeout are escape hatches for a stuck listener.
// Current callers of Notify (ttxdb, auditdb and endorserdb) pass a
// context.WithoutCancel-derived Ctx so a caller's expiring deadline cannot drop
// a notification for a write that already succeeded - see #2316. When the
// listener channel is full and never drained, pollingTimeout bounds the wait so
// the notifier goroutine cannot block indefinitely.
func (c *StatusSupport) safeSend(event StatusEvent, listener chan StatusEvent) {
	if listener == nil {
		return
	}
	ctx := event.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	defer func() {
		if r := recover(); r != nil {
			logger.WarnfContext(ctx, "listener channel closed for tx [%s], skipping", event.TxID)
		}
	}()

	// Fast path: avoid allocating a timer when the buffered channel has room.
	select {
	case listener <- event:
		return
	default:
	}

	timeout := c.pollingTimeout
	if timeout <= 0 {
		timeout = 1 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case listener <- event:
	case <-ctx.Done():
		logger.WarnfContext(ctx, "context canceled while notifying listener for tx [%s]", event.TxID)
	case <-timer.C:
		logger.WarnfContext(ctx, "timed out notifying listener for tx [%s], skipping", event.TxID)
	}
}
