/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"time"

	"github.com/LFDT-Panurus/panurus/token/core"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	cdriver "github.com/LFDT-Panurus/panurus/token/core/common/driver"
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	v1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1"
	v1setup "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/validator"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/observability"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// tokenDriver contains the non-static logic of the fabtoken driver (including services).
type tokenDriver struct {
	baseWalletServiceFactory
	metricsProvider        cdriver.MetricsProvider
	tracerProvider         cdriver.TracerProvider
	configService          cdriver.ConfigService
	storageProvider        cdriver.StorageProvider
	identityProvider       cdriver.IdentityProvider
	endpointService        cdriver.NetworkBinderService
	networkProvider        cdriver.NetworkProvider
	vaultProvider          cdriver.VaultProvider
	resourceLimitsProvider utils.ResourceLimitsProvider
}

// NewTokenDriver returns a new factory for the fabtoken driver.
func NewTokenDriver(
	metricsProvider cdriver.MetricsProvider,
	tracerProvider cdriver.TracerProvider,
	configService cdriver.ConfigService,
	storageProvider cdriver.StorageProvider,
	identityProvider cdriver.IdentityProvider,
	endpointService cdriver.NetworkBinderService,
	networkProvider cdriver.NetworkProvider,
	vaultProvider cdriver.VaultProvider,
	resourceLimitsProvider utils.ResourceLimitsProvider,
) core.NamedFactory[driver.Driver] {
	return core.NamedFactory[driver.Driver]{
		Name: core.DriverIdentifier(v1setup.FabTokenDriverName, 1),
		Driver: newTokenDriver(
			metricsProvider,
			tracerProvider,
			configService,
			storageProvider,
			identityProvider,
			endpointService,
			networkProvider,
			vaultProvider,
			resourceLimitsProvider,
		),
	}
}

func newTokenDriver(
	metricsProvider cdriver.MetricsProvider,
	tracerProvider cdriver.TracerProvider,
	configService cdriver.ConfigService,
	storageProvider cdriver.StorageProvider,
	identityProvider cdriver.IdentityProvider,
	endpointService cdriver.NetworkBinderService,
	networkProvider cdriver.NetworkProvider,
	vaultProvider cdriver.VaultProvider,
	resourceLimitsProvider utils.ResourceLimitsProvider,
) *tokenDriver {
	return &tokenDriver{
		metricsProvider:        metricsProvider,
		tracerProvider:         tracerProvider,
		configService:          configService,
		storageProvider:        storageProvider,
		identityProvider:       identityProvider,
		endpointService:        endpointService,
		networkProvider:        networkProvider,
		vaultProvider:          vaultProvider,
		resourceLimitsProvider: resourceLimitsProvider,
	}
}

// NewTokenService returns a new fabtoken token manager service for the passed TMS ID and public parameters.
func (d *tokenDriver) NewTokenService(tmsID driver.TMSID, publicParams []byte) (driver.TokenManagerService, error) {
	logger := logging.DriverLogger("panurus.driver.fabtoken", tmsID.Network, tmsID.Channel, tmsID.Namespace)

	logger.Debugf("creating new token service with public parameters [%s]", utils.Hashable(publicParams))

	if len(publicParams) == 0 {
		return nil, errors.Errorf("empty public parameters")
	}

	// get network
	n, err := d.networkProvider.GetNetwork(tmsID.Network, tmsID.Channel)
	if err != nil {
		return nil, errors.Errorf("failed getting network [%s]", err)
	}

	// get vault
	vault, err := d.vaultProvider.Vault(tmsID.Network, tmsID.Channel, tmsID.Namespace)
	if err != nil {
		return nil, errors.Errorf("failed getting vault [%s]", err)
	}

	tmsConfig, err := d.configService.ConfigurationFor(tmsID.Network, tmsID.Channel, tmsID.Namespace)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get config for token service for [%s:%s:%s]", tmsID.Network, tmsID.Channel, tmsID.Namespace)
	}

	publicParamsManager, err := common.NewPublicParamsManager[*v1setup.PublicParams](
		&publicParamsDeserializer{},
		v1setup.FabTokenDriverName,
		v1setup.ProtocolV1,
		publicParams,
	)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to initialize public params manager")
	}

	pp := publicParamsManager.PublicParams()
	logger.Infof("new token driver for tms id [%s] with label and version [%s:%d]: [%s]", tmsID, pp.TokenDriverName(), pp.TokenDriverVersion(), pp)

	networkLocalMembership := n.LocalMembership()
	qe := vault.QueryEngine()
	metricsProvider := metrics.NewTMSProvider(tmsConfig.ID(), d.metricsProvider)
	ws, err := d.newWalletService(
		tmsConfig,
		d.endpointService,
		d.storageProvider,
		qe,
		logger,
		d.identityProvider.DefaultIdentity(),
		driver.Identity(networkLocalMembership.DefaultIdentity()),
		publicParamsManager.PublicParams(),
		false,
		metricsProvider,
	)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to initialize wallet service for [%s:%s]", tmsID.Network, tmsID.Namespace)
	}
	deserializer := ws.Deserializer
	ip := ws.IdentityProvider
	// Decorate WalletService with circuit breaker protection loaded from TMS configuration and TMS-scoped Prometheus metrics.
	// Note: metricsProvider is scoped via metrics.NewTMSProvider with the TMS ID, which injects
	// the required network, channel, and namespace labels.
	cbConfig := observability.LoadCircuitBreakerConfig(tmsConfig)
	decoratedWS := observability.NewWalletServiceDecoratorWithConfig(ws, metricsProvider, cbConfig)

	authorization := common.NewStandardAuthorization(logger, publicParamsManager.PublicParams(), decoratedWS)
	tokensService, err := v1.NewTokensService(publicParamsManager.PublicParams(), deserializer)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to initialize token service for [%s:%s]", tmsID.Network, tmsID.Namespace)
	}
	limits, err := d.resourceLimitsProvider.ResourceLimits()
	if err != nil {
		return nil, errors.Wrapf(err, "failed resolving validator resource limits")
	}
	validator := validator.NewValidator(
		logger,
		publicParamsManager.PublicParams(),
		deserializer,
		limits,
		nil,
		nil,
		nil,
	)
	validator.SetClock(time.Now)
	issueService := v1.NewIssueService(publicParamsManager, decoratedWS, deserializer)
	issueService.Limits = &limits
	transferService := v1.NewTransferService(logger, publicParamsManager, decoratedWS, common.NewVaultTokenLoader(qe), deserializer)
	transferService.Limits = &limits
	service, err := v1.NewService(
		logger,
		decoratedWS,
		publicParamsManager,
		ip,
		deserializer,
		tmsConfig,
		metrics.NewIssueService(issueService, metricsProvider),
		metrics.NewTransferService(transferService, metricsProvider),
		metrics.NewAuditorService(v1.NewAuditorService(logger, publicParamsManager, deserializer, qe, d.tracerProvider, common.LoadAuditRetryConfig(tmsConfig), limits), metricsProvider),
		metrics.NewTokensService(tokensService, metricsProvider),
		metrics.NewTokensUpgradeService(&v1.TokensUpgradeService{}, metricsProvider),
		authorization,
		validator,
	)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to create token service")
	}

	return service, nil
}
