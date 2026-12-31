/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc

import (
	"sync"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
)

// ResponderRegistrar registers the endorsement responders on a node.
// FSC keys responders by initiator view type, so a second registration replaces the first.
// The registrar therefore registers one TMS-agnostic responder, and dispatches on the TMS ID.
type ResponderRegistrar struct {
	registry    ViewRegistry
	rateLimiter ratelimit.Limiter

	mu         sync.RWMutex
	registered bool
	translator map[token.TMSID]TranslatorProviderFunc
}

// NewResponderRegistrar returns a registrar that registers its responders in the given registry.
func NewResponderRegistrar(registry ViewRegistry) *ResponderRegistrar {
	return &ResponderRegistrar{registry: registry, translator: map[token.TMSID]TranslatorProviderFunc{}}
}

// SetRateLimiter attaches a per-peer verification rate limiter to the endorsement responder
// registered by this registrar. Must be called before Register.
func (r *ResponderRegistrar) SetRateLimiter(l ratelimit.Limiter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rateLimiter = l
}

// Register enables the endorsement of the given TMS.
// The first call registers the responder built by newView. Later calls only add the TMS.
func (r *ResponderRegistrar) Register(
	tmsID token.TMSID,
	getTranslator TranslatorProviderFunc,
	newView func(getTranslator TMSTranslatorProviderFunc, tmsEnabled func(token.TMSID) bool) view.View,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	// If the second registration fails, registered stays false and a retry registers both again.
	if !r.registered {
		responder := newView(r.translatorFor, r.enabled)
		if rv, ok := responder.(*ResponderView); ok && r.rateLimiter != nil {
			rv.rateLimiter = r.rateLimiter
		}
		if err := r.registry.RegisterResponder(responder, &SetupPublicParamsView{}); err != nil {
			return errors.WithMessagef(err, "failed to register public params setup view for [%s]", tmsID)
		}
		if err := r.registry.RegisterResponder(responder, &RequestApprovalView{}); err != nil {
			return errors.WithMessagef(err, "failed to register approval view for [%s]", tmsID)
		}
		r.registered = true
	}
	r.translator[tmsID] = getTranslator

	return nil
}

func (r *ResponderRegistrar) enabled(tmsID token.TMSID) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.translator[tmsID]

	return ok
}

func (r *ResponderRegistrar) translatorFor(tmsID token.TMSID, txID string, rws *fabric.RWSet) (Translator, error) {
	r.mu.RLock()
	get, ok := r.translator[tmsID]
	r.mu.RUnlock()
	if !ok {
		return nil, errors.Errorf("this node is not an endorser for tms [%s]", tmsID)
	}

	// the provider of a TMS takes the namespace of that TMS
	return get(txID, tmsID.Namespace, rws)
}
