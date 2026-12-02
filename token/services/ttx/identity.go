/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// This file bridges the two Identity types this service sits between: the token
// API's token.Identity and the Fabric Smart Client's view.Identity. Both have
// []byte as their underlying type, so every conversion below is free at runtime -
// only slice headers are rebuilt.

// ToTokenIdentities converts FSC identities to token identities.
func ToTokenIdentities(ids []view.Identity) []token.Identity {
	if ids == nil {
		return nil
	}
	res := make([]token.Identity, len(ids))
	for i, id := range ids {
		res[i] = token.Identity(id)
	}

	return res
}

// ToViewIdentities converts token identities to FSC identities.
func ToViewIdentities(ids []token.Identity) []view.Identity {
	if ids == nil {
		return nil
	}
	res := make([]view.Identity, len(ids))
	for i, id := range ids {
		res[i] = view.Identity(id)
	}

	return res
}

// identityBinder adapts an FSC identity resolver to token.Binder, which the token
// API uses to bind ephemeral identities to their long-term ones.
type identityBinder struct {
	bind func(ctx context.Context, longTerm view.Identity, ephemeralIDs ...view.Identity) error
}

// Bind implements token.Binder.
func (b identityBinder) Bind(ctx context.Context, longTerm token.Identity, ephemeral ...token.Identity) error {
	return b.bind(ctx, view.Identity(longTerm), ToViewIdentities(ephemeral)...)
}
