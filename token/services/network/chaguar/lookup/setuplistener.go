/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/pp"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/lookup"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
)

// NewSetupListenerProvider returns a new setupListenerProvider instance
// that creates listeners capable of triggering version updates in a VersionKeeper.
func NewSetupListenerProvider(
	tmsProvider *token.ManagementServiceProvider,
	tokensProvider *tokens.ServiceManager,
	versionKeeperProvider pp.VersionKeeperProvider,
) *setupListenerProvider {
	return &setupListenerProvider{
		lp:  fabric.NewSetupListenerProvider(tmsProvider, tokensProvider),
		vkp: versionKeeperProvider,
	}
}

// setupListenerProvider models a provider for setup listeners.
type setupListenerProvider struct {
	lp  fabric.SetupListenerProvider
	vkp pp.VersionKeeperProvider
}

// GetListener returns a new listener for the given TMS ID.
// The listener wraps a standard Fabric setup listener and is linked to
// a VersionKeeper for the TMS.
func (p *setupListenerProvider) GetListener(tmsID token.TMSID) lookup.Listener {
	return &setupListener{
		Listener: p.lp.GetListener(tmsID),
		vk:       utils.MustGet(p.vkp.Get(tmsID)),
	}
}

// setupListener models a setup listener that updates a version keeper.
type setupListener struct {
	lookup.Listener
	vk *pp.VersionKeeper
}

// OnStatus notifies the wrapped listener of a status change and
// re-reads the public parameters version into the associated VersionKeeper.
// A failed read is only logged: the keeper retries on the next read, so a
// transient ledger error does not leave it stuck on a stale version.
func (l *setupListener) OnStatus(ctx context.Context, key driver.PKey, value []byte) {
	l.Listener.OnStatus(ctx, key, value)
	if err := l.vk.UpdateVersion(); err != nil {
		logger.ErrorfContext(ctx, "failed updating public parameters version for key [%s]: %s", key, err)
	}
}
