/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"slices"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	config3 "github.com/LFDT-Panurus/panurus/token/services/network/fabric/config"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/finality"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/lookup"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/endorserdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/services/cleanup"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	vdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	sdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	view "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/viewservice"
	"go.opentelemetry.io/otel/trace"
)

// NetworkPublicParamsFetcher models a public parameters fetcher per network.
type NetworkPublicParamsFetcher interface {
	// Fetch fetches the public parameters for the given network, channel, and namespace
	Fetch(network string, channel string, namespace sdriver.Namespace) ([]byte, error)
}

type Driver struct {
	fnsProvider                     *fabric.NetworkServiceProvider
	tokensManager                   *tokens.ServiceManager
	configService                   *config.Service
	viewManager                     view.Manager
	tmsProvider                     *token.ManagementServiceProvider
	identityProvider                view.IdentityProvider
	tracerProvider                  trace.TracerProvider
	defaultPublicParamsFetcher      NetworkPublicParamsFetcher
	tokenQueryExecutorProvider      driver.TokenQueryExecutorProvider
	spentTokenQueryExecutorProvider driver.SpentTokenQueryExecutorProvider
	supportedDrivers                []string
	keyTranslator                   translator.KeyTranslator
	flmProvider                     finality.ListenerManagerProvider
	llmProvider                     lookup.ListenerManagerProvider
	EndorsementServiceProvider      EndorsementServiceProvider
	setupListenerProvider           SetupListenerProvider
	ttxStoreServiceManager          ttxdb.StoreServiceManager
	auditStoreServiceManager        auditdb.StoreServiceManager
	cleanupServiceManager           cleanup.ServiceManager
	metricsProvider                 metrics.Provider
	endorserSelectionProvider       config3.EndorserSelectionProvider
}

func NewGenericDriver(
	fnsProvider *fabric.NetworkServiceProvider,
	tokensManager *tokens.ServiceManager,
	configProvider *config.Service,
	viewManager view.Manager,
	viewRegistry *view.Registry,
	tmsProvider *token.ManagementServiceProvider,
	tracerProvider trace.TracerProvider,
	identityProvider view.IdentityProvider,
	configService vdriver.ConfigService,
	ttxStoreServiceManager ttxdb.StoreServiceManager,
	auditStoreServiceManager auditdb.StoreServiceManager,
	cleanupServiceManager cleanup.ServiceManager,
	endorserStoreServiceManager endorserdb.StoreServiceManager,
	metricsProvider metrics.Provider,
	ppValidator fsc.PublicParamsValidator,
	rateLimiter ratelimit.Limiter,
) driver.Driver {
	keyTranslator := &keys.Translator{}
	endorserSelectionProvider := NewConfigEndorserSelectionProvider(configProvider)

	return NewDriver(
		fnsProvider,
		tokensManager,
		configProvider,
		viewManager,
		tmsProvider,
		tracerProvider,
		identityProvider,
		NewChaincodePublicParamsFetcher(viewManager, endorserSelectionProvider),
		NewTokenExecutorProvider(fnsProvider, endorserSelectionProvider),
		NewSpentTokenExecutorProvider(fnsProvider, keyTranslator, endorserSelectionProvider),
		keyTranslator,
		finality.NewListenerManagerProvider(fnsProvider, tracerProvider, keyTranslator, config3.NewListenerManagerConfig(configService)),
		lookup.NewListenerManagerProvider(fnsProvider, tracerProvider, keyTranslator, config3.NewListenerManagerConfig(configService), lookup.WithEndorserSelection(endorserSelectionProvider)),
		endorsement.NewServiceProvider(
			fnsProvider,
			tmsProvider,
			configProvider,
			viewManager,
			viewRegistry,
			nil,
			keyTranslator,
			endorserStoreServiceManager,
			ppValidator,
			rateLimiter,
		),
		NewSetupListenerProvider(tmsProvider, tokensManager),
		ttxStoreServiceManager,
		auditStoreServiceManager,
		cleanupServiceManager,
		metricsProvider,
		endorserSelectionProvider,
		fabric.DriverName,
	)
}

func NewDriver(
	fnsProvider *fabric.NetworkServiceProvider,
	tokensManager *tokens.ServiceManager,
	configService *config.Service,
	viewManager view.Manager,
	tmsProvider *token.ManagementServiceProvider,
	tracerProvider trace.TracerProvider,
	identityProvider view.IdentityProvider,
	defaultPublicParamsFetcher NetworkPublicParamsFetcher,
	tokenQueryExecutorProvider driver.TokenQueryExecutorProvider,
	spentTokenQueryExecutorProvider driver.SpentTokenQueryExecutorProvider,
	keyTranslator translator.KeyTranslator,
	flmProvider finality.ListenerManagerProvider,
	llmProvider lookup.ListenerManagerProvider,
	endorsementServiceProvider EndorsementServiceProvider,
	setupListenerProvider SetupListenerProvider,
	ttxStoreServiceManager ttxdb.StoreServiceManager,
	auditStoreServiceManager auditdb.StoreServiceManager,
	cleanupServiceManager cleanup.ServiceManager,
	metricsProvider metrics.Provider,
	endorserSelectionProvider config3.EndorserSelectionProvider,
	supportedDrivers ...string,
) *Driver {
	return &Driver{
		fnsProvider:                     fnsProvider,
		tokensManager:                   tokensManager,
		configService:                   configService,
		viewManager:                     viewManager,
		tmsProvider:                     tmsProvider,
		identityProvider:                identityProvider,
		tracerProvider:                  tracerProvider,
		defaultPublicParamsFetcher:      defaultPublicParamsFetcher,
		tokenQueryExecutorProvider:      tokenQueryExecutorProvider,
		spentTokenQueryExecutorProvider: spentTokenQueryExecutorProvider,
		supportedDrivers:                supportedDrivers,
		keyTranslator:                   keyTranslator,
		flmProvider:                     flmProvider,
		llmProvider:                     llmProvider,
		EndorsementServiceProvider:      endorsementServiceProvider,
		setupListenerProvider:           setupListenerProvider,
		ttxStoreServiceManager:          ttxStoreServiceManager,
		auditStoreServiceManager:        auditStoreServiceManager,
		cleanupServiceManager:           cleanupServiceManager,
		metricsProvider:                 metricsProvider,
		endorserSelectionProvider:       endorserSelectionProvider,
	}
}

func (d *Driver) New(network, channel string) (driver.Network, error) {
	fns, err := d.fnsProvider.FabricNetworkService(network)
	if err != nil {
		return nil, errors.WithMessagef(err, "fabric network [%s] not found", network)
	}
	if !slices.Contains(d.supportedDrivers, fns.ConfigService().DriverName()) {
		return nil, errors.Errorf("only drivers [%s] supported. [%s] provided", d.supportedDrivers, fns.ConfigService().DriverName())
	}
	ch, err := fns.Channel(channel)
	if err != nil {
		return nil, errors.WithMessagef(err, "fabric channel [%s:%s] not found", network, channel)
	}

	tokenQueryExecutor, err := d.tokenQueryExecutorProvider.GetExecutor(fns.Name(), ch.Name())
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get token query executor for [%s:%s]", fns.Name(), ch.Name())
	}
	spentTokenQueryExecutor, err := d.spentTokenQueryExecutorProvider.GetSpentExecutor(fns.Name(), ch.Name())
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get spent token query executor")
	}
	flm, err := d.flmProvider.NewManager(network, channel)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to create a new flm")
	}
	llm, err := d.llmProvider.NewManager(network, channel)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to create a new llm")
	}

	return NewNetwork(
		fns,
		ch,
		d.configService,
		d.tokensManager,
		d.viewManager,
		d.tmsProvider,
		d.EndorsementServiceProvider,
		tokenQueryExecutor,
		d.tracerProvider,
		d.defaultPublicParamsFetcher,
		spentTokenQueryExecutor,
		d.keyTranslator,
		flm,
		llm,
		d.setupListenerProvider,
		d.ttxStoreServiceManager,
		d.auditStoreServiceManager,
		d.cleanupServiceManager,
		d.metricsProvider,
		NewLedger(ch, fns.Name(), d.keyTranslator, d.endorserSelectionProvider),
	), nil
}
