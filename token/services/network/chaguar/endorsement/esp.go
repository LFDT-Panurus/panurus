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
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/LFDT-Panurus/panurus/token/services/storage/endorserdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/lazy"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabricx/core/committer/queryservice"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// identityProvider models an identity provider.
type identityProvider interface {
	// Identity returns the identity associated with the given ID.
	Identity(string) view.Identity
}

// viewManager models a view manager.
type viewManager interface {
	// InitiateView initiates the given view.
	InitiateView(ctx context.Context, view view.View) (any, error)
}

type viewRegistry = fsc.ViewRegistry

// serviceProvider models a service provider for endorsement services.
type serviceProvider struct {
	lazy.Provider[token2.TMSID, endorsement.Service]
}

// NewServiceProvider returns a new serviceProvider instance for Chaguar endorsement.
// It uses a lazy provider to load endorsement services for different TMS IDs
// based on their configuration and requirements.
func NewServiceProvider(
	configService common.Configuration,
	viewManager viewManager,
	viewRegistry viewRegistry,
	identityProvider identityProvider,
	keyTranslator translator.KeyTranslator,
	versionKeeperProvider pp.VersionKeeperProvider,
	tokenManagementSystemProvider *token2.ManagementServiceProvider,
	storeServiceManager endorserdb.StoreServiceManager,
	fabricProvider *fabric.NetworkServiceProvider,
	grpcClientProvider queryservice.GRPCClientProvider,
	ppValidator fsc.PublicParamsValidator,
) *serviceProvider {
	l := &loader{
		configService:                 configService,
		viewManager:                   viewManager,
		responders:                    fsc.NewResponderRegistrar(viewRegistry),
		identityProvider:              identityProvider,
		keyTranslator:                 keyTranslator,
		versionKeeperProvider:         versionKeeperProvider,
		tokenManagementSystemProvider: tokenManagementSystemProvider,
		storeServiceManager:           storeServiceManager,
		fabricProvider:                fabricProvider,
		grpcClientProvider:            grpcClientProvider,
		ppValidator:                   ppValidator,
	}

	return &serviceProvider{Provider: lazy.NewProvider(l.load)}
}

type loader struct {
	configService                 common.Configuration
	viewManager                   viewManager
	responders                    *fsc.ResponderRegistrar
	identityProvider              identityProvider
	keyTranslator                 translator.KeyTranslator
	versionKeeperProvider         pp.VersionKeeperProvider
	storeServiceManager           endorserdb.StoreServiceManager
	tokenManagementSystemProvider *token2.ManagementServiceProvider
	fabricProvider                *fabric.NetworkServiceProvider
	grpcClientProvider            queryservice.GRPCClientProvider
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
		&namespaceTxProcessor{},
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
				newRWSetWrapper(rws, namespace, txID, ppVersion),
				l.keyTranslator,
			), nil
		},
		endorsement.NewEndorserService(l.tokenManagementSystemProvider, l.fabricProvider),
		l.tokenManagementSystemProvider,
		endorsement.NewStorageProvider(l.storeServiceManager),
		endorsement.NewChannelProvider(l.fabricProvider),
		newQueryServiceEndorserSelector(l.grpcClientProvider, endorsement.NewChannelProvider(l.fabricProvider)),
		l.ppValidator,
	)
}

// namespaceTxProcessor models a namespace transaction processor for Chaguar
type namespaceTxProcessor struct{}

// EnableTxProcessing is a no-op implementation because for Chaguar
// the endorser service is stateless and does not require pre-processing.
func (n *namespaceTxProcessor) EnableTxProcessing(tmsID token2.TMSID) error {
	return nil
}
