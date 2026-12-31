/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"context"
	errors2 "errors"
	"sync/atomic"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	auditor2 "github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/auditor"
	wrapper2 "github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/wrapper"
	"github.com/LFDT-Panurus/panurus/token"
	ftscore "github.com/LFDT-Panurus/panurus/token/core"
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	ftsdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/internal/selector/sherdlock"
	"github.com/LFDT-Panurus/panurus/token/internal/selector/simple"
	"github.com/LFDT-Panurus/panurus/token/internal/selector/simple/inmemory"
	"github.com/LFDT-Panurus/panurus/token/sdk/db"
	"github.com/LFDT-Panurus/panurus/token/sdk/identity"
	network2 "github.com/LFDT-Panurus/panurus/token/sdk/network"
	"github.com/LFDT-Panurus/panurus/token/sdk/tms"
	"github.com/LFDT-Panurus/panurus/token/sdk/vault"
	"github.com/LFDT-Panurus/panurus/token/services/auditor"
	_ "github.com/LFDT-Panurus/panurus/token/services/certifier/dummy"
	ftsconfig "github.com/LFDT-Panurus/panurus/token/services/config"
	identity2 "github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	driver3 "github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/LFDT-Panurus/panurus/token/services/nfttx/uniqueness"
	"github.com/LFDT-Panurus/panurus/token/services/selector/config"
	sdriver "github.com/LFDT-Panurus/panurus/token/services/selector/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	auditdblocker "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker"
	db2 "github.com/LFDT-Panurus/panurus/token/services/storage/db"
	common2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/dbpool"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/memory"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/postgres"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/sqlite"
	"github.com/LFDT-Panurus/panurus/token/services/storage/endorserdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/identitydb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/keystoredb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/services/checks"
	"github.com/LFDT-Panurus/panurus/token/services/storage/services/cleanup"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokenlockdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/walletdb"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	fabricsdk "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	fscconfig "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/config"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/kvs"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/dig"
)

var logger = logging.MustGetLogger()

// The TMS provider stores the ledger public parameters only if its storage is a writer.
var _ ftscore.PublicParametersWriter = (*vault.PublicParamsStorage)(nil)

// selectorProviders maps selector driver types to their constructor functions.
var selectorProviders = map[sdriver.Driver]any{
	sdriver.Simple:    simple.NewService,
	sdriver.Sherdlock: sherdlock.NewService,
	"":                sherdlock.NewService,
}

// SDK wraps the base SDK and provides token platform functionality.
type SDK struct {
	driver.SDK
	m *Module
}

// TokenEnabled checks if the token platform is enabled in configuration.
func (p *SDK) TokenEnabled() bool {
	return p.ConfigService().GetBool("token.enabled")
}

// NewSDK creates a new Panurus from a service registry.
func NewSDK(registry driver.Registry) *SDK {
	return NewFrom(viewsdk.Compose(registry, &viewsdk.Module{}, &fabricsdk.Module{}))
}

// NewFrom wraps an existing SDK with token platform capabilities: viewsdk.Wrap installs,
// initializes and stops the token platform through Module, and SDK.Start starts it through
// Module.Start once the modules below have started.
func NewFrom(sdk driver.SDK) *SDK {
	m := &Module{}

	return &SDK{SDK: viewsdk.Wrap(sdk, nodeModule{m, m, m}), m: m}
}

// nodeModule is a Module without its Start: viewsdk.Wrap would run Module.Start before the
// modules below start, so SDK.Start calls it after them.
type nodeModule struct {
	driver.Module
	driver.Initializer
	driver.Stopper
}

// Module installs, initializes, starts and stops the token platform. The dry-run wiring tests
// compose it with sdktest.DryRunWiring; a node uses NewFrom, whose SDK.Start calls Module.Start
// after the modules below have started. Do not pass Module to viewsdk.Compose in a node: composed
// on top of the Chaguar module, it would start before Chaguar has set up finality, and the node
// would not start.
type Module struct {
	enabled bool
	c       *dig.Container
	// started is set once Start has begun, so that Stop stops what a failed Start left running.
	started atomic.Bool
	// stop stops the token services; nil means stopTokenServices. Tests replace it.
	stop func(*dig.Container) error
}

// Install registers the token platform dependencies in the DI container. viewsdk.Wrap runs it
// before the Install of the modules below. It does nothing else if the token platform is
// disabled in configuration.
func (m *Module) Install(c *dig.Container, cfg driver.ConfigService) error {
	m.enabled = cfg.GetBool("token.enabled")
	m.c = c
	if !m.enabled {
		logger.Infof("Token platform not enabled, skipping")

		return nil
	}
	logger.Infof("Token platform enabled, installing...")

	return provideTokenServices(c, cfg)
}

// Init registers the token platform services that need every module installed. viewsdk.Wrap
// runs it after the Install of the modules below.
func (m *Module) Init(_ context.Context, c *dig.Container) error {
	if !m.enabled {
		return nil
	}

	return initTokenServices(c)
}

// Start starts the token platform services. A node built with NewFrom runs it from SDK.Start,
// after the modules below have started.
func (m *Module) Start(_ context.Context, c *dig.Container) error {
	if !m.enabled {
		logger.Infof("Token platform not enabled, skipping start")

		return nil
	}
	logger.Infof("Token platform enabled, starting...")
	m.started.Store(true)
	if err := startTokenServices(c); err != nil {
		return err
	}
	logger.Infof("Token platform enabled, starting...done")

	return nil
}

// Stop stops the token platform services, including the background ledger
// drift checks sweeps started as a side effect of building each TMS's check
// service in Module.Start, and the connection-pool metrics sampler. viewsdk.Wrap runs it
// before stopping the modules below. It does nothing if Start has not run, and returns once
// ctx is done even if the services have not stopped, so that the modules below can stop.
// The services then keep stopping in the background.
//
// Without this, a running sweep - and on Postgres its dedicated advisory-lock
// connection - outlives an in-process SDK restart: the old sweep keeps
// holding the lock and the new one never acquires leadership. The sampler's
// goroutine would leak the same way.
func (m *Module) Stop(ctx context.Context) error {
	if !m.started.Swap(false) {
		return nil
	}
	stop := m.stop
	if stop == nil {
		stop = stopTokenServices
	}
	done := make(chan error, 1)
	go func() { done <- stop(m.c) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return errors.Wrap(ctx.Err(), "token services did not stop")
	}
}

func provideTokenServices(c *dig.Container, cfg driver.ConfigService) error {
	err := errors2.Join(
		// config service
		c.Provide(
			viewsdk.Identity[*fscconfig.Service](),
			dig.As(new(ftsconfig.Provider), new(sherdlock.ConfigProvider), new(simple.ConfigProvider), new(auditdblocker.ReplicaIDProvider)),
		),
		c.Provide(ftsconfig.NewService),
		c.Provide(
			viewsdk.Identity[*ftsconfig.Service](),
			dig.As(new(cleanup.Configuration), new(checks.Configuration)),
		),
		c.Provide(tms.NewConfigServiceWrapper),
		c.Provide(
			viewsdk.Identity[*tms.ConfigServiceWrapper](),
			dig.As(new(ftscore.ConfigService), new(db2.ConfigService), new(tms.ConfigService)),
		),
		c.Provide(ftsconfig.NewResourceLimitsProvider, dig.As(new(utils.ResourceLimitsProvider))),
		c.Provide(ftsconfig.NewVerificationRateLimiter),

		// network service
		c.Provide(network.NewProvider),
		c.Provide(newTokenDriverService),
		c.Provide(
			viewsdk.Identity[*ftscore.TokenDriverService](),
			dig.As(new(fsc.PublicParamsValidator)),
		),
		c.Provide(newValidatorDriverService),
		c.Provide(
			viewsdk.Identity[*network.Provider](),
			dig.As(
				new(token.Normalizer),
				new(auditor.NetworkProvider),
				new(common2.NetworkProvider),
				new(tokens.NetworkProvider),
			),
		),
		c.Provide(func(vaultProvider *vault.Provider) *vault.PublicParamsStorage {
			return &vault.PublicParamsStorage{Provider: vaultProvider}
		}, dig.As(new(ftscore.PublicParametersStorage))),

		c.Provide(ftscore.NewTMSProvider),
		c.Provide(viewsdk.Identity[*ftscore.TMSProvider](), dig.As(new(ftsdriver.TokenManagerServiceProvider))),
		c.Provide(tms.NewPostInitializer),

		c.Provide(func(ttxStoreServiceManager ttxdb.StoreServiceManager) *inmemory.LockerProvider {
			return inmemory.NewLockerProvider(ttxStoreServiceManager, 2*time.Second, 5*time.Minute)
		}, dig.As(new(simple.LockerProvider))),
		c.Provide(selectorProviders[sdriver.Driver(cfg.GetString("token.selector.driver"))], dig.As(new(token.SelectorManagerProvider))),
		c.Provide(network2.NewCertificationClientProvider, dig.As(new(token.CertificationClientProvider))),
		c.Provide(func() token.LoggerFactory { return tokenLoggerFactory }),
		c.Provide(token.NewManagementServiceProvider),
		c.Provide(tms.NewTMSNormalizer, dig.As(new(token.TMSNormalizer))),
		c.Provide(
			viewsdk.Identity[*token.ManagementServiceProvider](),
			dig.As(
				new(tokens.TMSProvider),
				new(auditor.TokenManagementServiceProvider),
				new(common2.TokenManagementServiceProvider),
			),
		),

		// selector service
		c.Provide(func(tokenStoreServiceManager tokendb.StoreServiceManager, metricsProvider metrics.Provider, cp sherdlock.ConfigProvider) (sherdlock.FetcherProvider, error) {
			selectorCfg, err := config.New(cp)
			if err != nil {
				logger.Errorf("error getting selector config for fetcher, using defaults. %s", err.Error())
				selectorCfg = &config.Config{}
			}

			// An unrecognized token.selector.fetcherStrategy fails the container installation
			// rather than the process, the same way an unknown token.selector.driver does.
			return sherdlock.NewFetcherProvider(
				tokenStoreServiceManager,
				metricsProvider,
				sherdlock.FetcherStrategy(selectorCfg.GetFetcherStrategy()),
				selectorCfg.GetFetcherCacheSize(),
				selectorCfg.GetFetcherCacheRefresh(),
				selectorCfg.GetFetcherCacheMaxQueries(),
			)
		}),

		// storage
		c.Provide(func() viewsdk.StoreOpenerEntry { return newStoreOpenerEntry(c) }),
		c.Provide(ttxdb.NewStoreServiceManager),
		c.Provide(tokendb.NewStoreServiceManager),
		c.Provide(auditdb.NewStoreServiceManager),
		c.Provide(identitydb.NewStoreServiceManager, dig.As(new(identity.IdentityStoreServiceManager))),
		c.Provide(keystoredb.NewStoreServiceManager, dig.As(new(identity.KeystoreStoreServiceManager))),
		c.Provide(walletdb.NewStoreServiceManager, dig.As(new(identity.WalletStoreServiceManager))),
		c.Provide(tokenlockdb.NewStoreServiceManager),
		c.Provide(identity.NewDBStorageProvider),
		c.Provide(endorserdb.NewStoreServiceManager),
		c.Provide(viewsdk.Identity[*identity.DBStorageProvider](), dig.As(new(identity2.StorageProvider))),
		c.Provide(auditor.NewServiceManager),
		c.Provide(tokens.NewServiceManager),
		c.Provide(viewsdk.Identity[*tokens.ServiceManager](), dig.As(new(auditor.TokensServiceManager))),
		c.Provide(vault.NewVaultProvider),
		c.Provide(viewsdk.Identity[*vault.Provider](), dig.As(new(token.VaultProvider))),
		c.Provide(dbpool.NewSampler),
		c.Provide(sqlite.NewNamedDriver, dig.Group("token-db-drivers")),
		c.Provide(postgres.NewNamedDriver, dig.Group("token-db-drivers")),
		c.Provide(memory.NewNamedDriver, dig.Group("token-db-drivers")),
		c.Provide(newMultiplexedDriver),
		c.Provide(newStoragePolicy),
		c.Provide(NewAuditorCheckServiceProvider),
		c.Provide(viewsdk.Identity[*db.AuditorCheckServiceProvider](), dig.As(new(auditor.CheckServiceProvider))),
		c.Provide(NewOwnerCheckServiceProvider),

		// storage services
		c.Provide(cleanup.NewServiceManager),

		// ttx service
		c.Provide(wrapper2.NewTokenManagementServiceProvider, dig.As(new(dep.TokenManagementServiceProvider))),
		c.Provide(wrapper2.NewAuditServiceProvider, dig.As(new(auditor2.ServiceProvider))),
		c.Provide(wrapper2.NewNetworkProvider, dig.As(new(dep.NetworkProvider))),
		c.Provide(wrapper2.NewNetworkIdentityProvider),
		c.Provide(viewsdk.Identity[*wrapper2.NetworkIdentityProvider](), dig.As(new(dep.NetworkIdentityProvider))),
		c.Provide(wrapper2.NewTransactionDBProvider, dig.As(new(dep.TransactionDBProvider))),
		c.Provide(wrapper2.NewAuditDBProvider, dig.As(new(dep.AuditDBProvider))),
		c.Provide(wrapper2.NewStorageProvider),
		c.Provide(viewsdk.Identity[*tokens.ServiceManager](), dig.As(new(ttx.TokensServiceManager))),
		c.Provide(viewsdk.Identity[*db.OwnerCheckServiceProvider](), dig.As(new(ttx.CheckServiceProvider))),
		c.Provide(ttx.NewServiceManager),
		c.Provide(ttx.NewMetrics),
		c.Provide(jsession.NewEnvelopeMetrics),
		c.Provide(uniqueness.NewMemoryService),
	)
	if err != nil {
		return errors.WithMessagef(err, "failed setting up dig container")
	}

	return nil
}

func initTokenServices(c *dig.Container) error {
	// Backward compatibility with SP
	err := errors2.Join(
		viewsdk.Register[*kvs.KVS](c),
		viewsdk.Register[*uniqueness.Service](c),
		viewsdk.Register[*ftscore.TokenDriverService](c),
		viewsdk.Register[*ftscore.ValidatorDriverService](c),
		viewsdk.Register[*network.Provider](c),
		viewsdk.Register[*token.ManagementServiceProvider](c),
		viewsdk.Register[ttxdb.StoreServiceManager](c),
		viewsdk.Register[tokendb.StoreServiceManager](c),
		viewsdk.Register[auditdb.StoreServiceManager](c),
		viewsdk.Register[identity.IdentityStoreServiceManager](c),
		viewsdk.Register[identity.KeystoreStoreServiceManager](c),
		viewsdk.Register[identity.WalletStoreServiceManager](c),
		viewsdk.Register[*vault.Provider](c),
		viewsdk.Register[driver.ConfigService](c),
		viewsdk.Register[*identity.DBStorageProvider](c),
		viewsdk.Register[*ttx.Metrics](c),
		viewsdk.Register[*jsession.EnvelopeMetrics](c),
		viewsdk.Register[*auditor.ServiceManager](c),
		viewsdk.Register[*ftsconfig.Service](c),
		viewsdk.Register[*ttx.ServiceManager](c),
		viewsdk.Register[*tokens.ServiceManager](c),
		viewsdk.Register[trace.TracerProvider](c),
		viewsdk.Register[metrics.Provider](c),
		viewsdk.Register[dep.TokenManagementServiceProvider](c),
		viewsdk.Register[utils.ResourceLimitsProvider](c),
		viewsdk.Register[dep.NetworkProvider](c),
		viewsdk.Register[*wrapper2.StorageProvider](c),
		viewsdk.Register[*wrapper2.NetworkIdentityProvider](c),
		viewsdk.Register[dep.TransactionDBProvider](c),
		viewsdk.Register[dep.AuditDBProvider](c),
		viewsdk.Register[auditor2.ServiceProvider](c),
	)
	if err != nil {
		return errors.WithMessagef(err, "failed setting backward comaptibility with SP")
	}

	err = errors2.Join(
		c.Invoke(func(tmsProvider *ftscore.TMSProvider, postInitializer *tms.PostInitializer) {
			tmsProvider.SetCallback(postInitializer.PostInit)
		}),
	)
	if err != nil {
		return errors.WithMessagef(err, "failed post-inititialization")
	}

	return nil
}

func startTokenServices(c *dig.Container) error {
	if err := errors2.Join(
		c.Invoke(registerNetworkDrivers),
		c.Invoke(connectNetworks),
		c.Invoke(func(s *dbpool.Sampler) error { return s.Start() }),
	); err != nil {
		logger.Errorf("Token platform enabled, starting...failed with error [%s]", err)

		return err
	}

	return nil
}

func stopTokenServices(c *dig.Container) error {
	var stopErrs []error
	if err := c.Invoke(func(a *db.AuditorCheckServiceProvider, o *db.OwnerCheckServiceProvider) error {
		return errors.Join(a.Stop(), o.Stop())
	}); err != nil {
		stopErrs = append(stopErrs, errors.WithMessagef(err, "failed stopping the drift checks sweeps"))
	}
	if err := c.Invoke(func(s *dbpool.Sampler) error { return s.Stop() }); err != nil {
		stopErrs = append(stopErrs, errors.WithMessagef(err, "failed stopping the connection-pool metrics sampler"))
	}

	return errors.Join(stopErrs...)
}

// Start starts the SDK it wraps, then the token platform services through Module.Start.
// Module.Start skips the token services if the token platform is disabled in configuration.
//
// The token services start here, after the SDK it wraps, because viewsdk.Wrap would start a
// module before the modules below it: connecting the token networks needs the Chaguar module's
// Start to have initialized its finality provider, and must come before Fabric's PostStart
// starts delivery.
func (p *SDK) Start(ctx context.Context) error {
	if p.m == nil {
		return errors.New("token SDK was not built with NewFrom")
	}
	if err := p.SDK.Start(ctx); err != nil {
		return err
	}

	return p.m.Start(ctx, p.Container())
}

// connectNetworks establishes connections to all configured networks.
func connectNetworks(networkProvider *network.Provider) error {
	return networkProvider.Connect()
}

// registerNetworkDrivers registers all network drivers with the network provider.
func registerNetworkDrivers(in struct {
	dig.In
	NetworkProvider *network.Provider
	Drivers         []driver3.Driver `group:"network-drivers"`
},
) {
	for _, d := range in.Drivers {
		in.NetworkProvider.RegisterDriver(d)
	}
}

// tokenLoggerFactory names the token API loggers from the "panurus" root, e.g.
// "panurus.<network>.<channel>.<namespace>" for a TMS.
func tokenLoggerFactory(name string) token.Logger { return logging.TokenAPILogger(name) }
