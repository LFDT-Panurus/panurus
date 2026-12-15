/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"sync"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// routeHints records, for one transaction, the node a counterparty answered from for the
// identities in its actions. A hint is not proof of ownership: it lives in memory, is never
// written to the endpoint store, and is used only when the store cannot resolve an identity.
// If two different nodes claim one identity, the hint is dropped: the identity is then unroutable
// and the transaction fails closed instead of going to either claimant. It is safe for concurrent use.
type routeHints struct {
	mu sync.Mutex
	m  map[string]view.Identity
}

// Bind implements token.Binder. It records node as the hint for each identity.
// Empty node or identity entries are ignored so they cannot poison routing state.
func (h *routeHints) Bind(_ context.Context, node token.Identity, identities ...token.Identity) error {
	if node.IsNone() {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = make(map[string]view.Identity, len(identities))
	}
	for _, id := range identities {
		if id.IsNone() {
			continue
		}
		prev, ok := h.m[id.UniqueID()]
		switch {
		case !ok:
			h.m[id.UniqueID()] = view.Identity(node)
		case !prev.IsNone() && !prev.Equal(view.Identity(node)):
			h.m[id.UniqueID()] = nil
		}
	}

	return nil
}

// get returns the hint of id.
func (h *routeHints) get(id view.Identity) (view.Identity, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	node, ok := h.m[id.UniqueID()]
	if !ok || node.IsNone() {
		return nil, false
	}

	return node, true
}
