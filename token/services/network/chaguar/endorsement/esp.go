/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"context"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/pp"
	"github.com/LFDT-Panurus/panurus/token/services/network/common"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/LFDT-Panurus/panurus/token/services/storage/endorserdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/lazy"
	"github.com/hyperledger-labs/fabric-smart-client/platform/chaguar/services/queryservice"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
)

// IdentityProvider models an identity provider.
type IdentityProvider interface {
	// Identity returns the identity associated with the given ID.
	Identity(string) view.Identity
}

// ViewManager models a view manager.
type ViewManager interface {
	// InitiateView initiates the given view.
	InitiateView(ctx context.Context, view view.View) (any, error)
}

type ViewRegistry = fsc.ViewRegistry

// ServiceProvider models a service provider for endorsement services.
type ServiceProvider struct {
	lazy.Provider[token2.TMSID, endorsement.Service]
}

// NewServiceProvider returns a new ServiceProvider instance for Chaguar endorsement.
// It uses a lazy provider to load endorsement services for different TMS IDs
// based on their configuration and requirements.
func NewServiceProvider(
	configService common.Configuration,
	viewManager ViewManager,
	viewRegistry ViewRegistry,
	identityProvider IdentityProvider,
	keyTranslator translator.KeyTranslator,
	versionKeeperProvider pp.VersionKeeperProvider,
	tokenManagementSystemProvider *token2.ManagementServiceProvider,
	storeServiceManager endorserdb.StoreServiceManager,
	fabricProvider *fabric.NetworkServiceProvider,
	queryServiceProvider queryservice.Provider,
	ppValidator fsc.PublicParamsValidator,
	rateLimiter ratelimit.Limiter,
) *ServiceProvider {
	responders := fsc.NewResponderRegistrar(viewRegistry)
	responders.SetRateLimiter(rateLimiter)
	l := &loader{
		configService:                 configService,
		viewManager:                   viewManager,
		responders:                    responders,
		identityProvider:              identityProvider,
		keyTranslator:                 keyTranslator,
		versionKeeperProvider:         versionKeeperProvider,
		tokenManagementSystemProvider: tokenManagementSystemProvider,
		storeServiceManager:           storeServiceManager,
		fabricProvider:                fabricProvider,
		queryServiceProvider:          queryServiceProvider,
		ppValidator:                   ppValidator,
	}

	return &ServiceProvider{Provider: lazy.NewProvider(l.load)}
}

type loader struct {
	configService                 common.Configuration
	viewManager                   ViewManager
	responders                    *fsc.ResponderRegistrar
	identityProvider              IdentityProvider
	keyTranslator                 translator.KeyTranslator
	versionKeeperProvider         pp.VersionKeeperProvider
	storeServiceManager           endorserdb.StoreServiceManager
	tokenManagementSystemProvider *token2.ManagementServiceProvider
	fabricProvider                *fabric.NetworkServiceProvider
	queryServiceProvider          queryservice.Provider
	ppValidator                   fsc.PublicParamsValidator
}

// load creates and returns an endorsement.Service for the specified TMS ID.
// It retrieves the necessary configuration, initializes an FSC endorsement service,
// and sets up a translator factory that uses the current public parameters version
// from the version keeper.
func (l *loader) load(tmsID token2.TMSID) (endorsement.Service, error) {
	configuration, err := l.configService.ConfigurationFor(tmsID.Network, tmsID.Channel, tmsID.Namespace)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get configuration for [%s]", tmsID)
	}
	vk, err := l.versionKeeperProvider.Get(tmsID)
	if err != nil {
		return nil, err
	}

	fns, err := l.fabricProvider.FabricNetworkService(tmsID.Network)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get fabric network service for [%s]", tmsID.Network)
	}

	return fsc.NewEndorsementService(
		&NamespaceTxProcessor{},
		tmsID,
		configuration,
		l.responders,
		l.viewManager,
		fns.IdentityProvider(),
		l.keyTranslator,
		func(txID string, namespace string, rws *fabric.RWSet) (fsc.Translator, error) {
			ppVersion, err := vk.GetVersion()
			if err != nil {
				return nil, errors.Wrapf(err, "failed to get public parameters version for [%s]", tmsID)
			}

			return translator.New(
				txID,
				NewRWSetWrapper(rws, namespace, txID, ppVersion),
				l.keyTranslator,
			), nil
		},
		endorsement.NewEndorserService(l.tokenManagementSystemProvider, l.fabricProvider),
		l.tokenManagementSystemProvider,
		endorsement.NewStorageProvider(l.storeServiceManager),
		endorsement.NewChannelProvider(l.fabricProvider),
		NewQueryServiceEndorserSelector(l.queryServiceProvider, endorsement.NewChannelProvider(l.fabricProvider)),
		l.ppValidator,
	)
}

// NamespaceTxProcessor models a namespace transaction processor for Chaguar
type NamespaceTxProcessor struct{}

// EnableTxProcessing is a no-op implementation because for Chaguar
// the endorser service is stateless and does not require pre-processing.
func (n *NamespaceTxProcessor) EnableTxProcessing(tmsID token2.TMSID) error {
	return nil
}
