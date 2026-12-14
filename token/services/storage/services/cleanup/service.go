/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cleanup

import (
	"context"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/services"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var logger = logging.MustGetLogger()

type ServiceManager services.ServiceManager[*Manager]

type Configuration interface {
	// ConfigurationFor returns the configuration for the given coordinates
	ConfigurationFor(network, channel, namespace string) (*config.Configuration, error)
}

func NewServiceManager(
	configuration Configuration,
	identityStorageProvider identity.StorageProvider,
	tokensProvider *tokens.ServiceManager,
) ServiceManager {
	return services.NewServiceManager(func(tmsID token.TMSID) (*Manager, error) {
		// Get TMS configuration
		cfg, err := configuration.ConfigurationFor(tmsID.Network, tmsID.Channel, tmsID.Namespace)
		if err != nil {
			logger.Warnf("failed to get configuration for [%s], using default cleanup config: %v", tmsID, err)
			cfg = nil
		}

		// Load cleanup configuration
		var cleanupConfig Config
		if cfg != nil {
			cleanupConfig, err = LoadConfig(cfg)
			if err != nil {
				logger.Warnf("failed to load cleanup config for [%s], using defaults: %v", tmsID, err)
				cleanupConfig = DefaultConfig()
			}
		} else {
			cleanupConfig = DefaultConfig()
		}

		// Create keystore provider that wraps the TMS provider
		keystoreProvider := &tmsKeystoreProvider{
			identityStorageProvider: identityStorageProvider,
		}

		// Wrap the token storage to adapt the leadership interface
		tokensService, err := tokensProvider.ServiceByTMSId(tmsID)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to get tokens service for [%s]", tmsID)
		}

		storageAdapter := &cleanupStorageAdapter{storage: tokensService.Storage.TokenDB}

		identityStore, err := identityStorageProvider.IdentityStore(tmsID)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to get identity store for [%s]", tmsID)
		}
		extractor := newSKIExtractor(identityStore)

		manager := NewManager(
			logger,
			storageAdapter,
			extractor,
			keystoreProvider,
			tmsID,
			cleanupConfig,
		)

		// Start the cleanup manager
		if err := manager.Start(); err != nil {
			return nil, errors.Wrapf(err, "failed to start cleanup manager for [%s]", tmsID)
		}

		logger.Debugf("cleanup manager started for namespace [%s]", tmsID.Namespace)

		return manager, nil
	})
}

// legacyPolicyTypeString is the owner type of policy rows stored before TypeToString mapped policy.
const legacyPolicyTypeString = "Type (6)"

// newSKIExtractor returns the extractor used by the runtime cleanup.
func newSKIExtractor(identityStore idemixnym.IdentityStoreService) *SKIExtractor {
	extractor := NewSKIExtractor()
	extractor.RegisterProvider(idemix.IdentityTypeString, idemix.NewSKIProvider())
	extractor.RegisterProvider(idemixnym.IdentityTypeString, idemixnym.NewSKIProvider(identityStore))
	// X.509 is deliberately excluded: its key is the wallet's long-lived enrollment key,
	// shared by every token that wallet owns, so it must survive token deletion.
	// See NoopSKIProvider for the full rationale.
	extractor.RegisterProvider(x509.IdentityTypeString, NewNoopSKIProvider())
	// Composite owners are excluded too: their components may still own live tokens
	// (e.g. an htlc claim pays the recipient), so their keys must not be deleted here.
	for _, t := range []string{
		identity.TypeToString(htlc.ScriptType),
		identity.TypeToString(multisig.Multisig),
		identity.TypeToString(boolpolicy.Policy),
		legacyPolicyTypeString,
	} {
		extractor.RegisterProvider(t, NewNoopSKIProvider())
	}
	// Fail closed for any unregistered owner type: never guess a key to delete
	// by hashing raw identity bytes.
	extractor.SetDefaultProvider(NewNoopSKIProvider())

	return extractor
}

// tmsKeystoreProvider adapts the TMS provider to provide keystore access
type tmsKeystoreProvider struct {
	identityStorageProvider identity.StorageProvider
}

func (p *tmsKeystoreProvider) Keystore(tmsID token.TMSID) (Keystore, error) {
	return p.identityStorageProvider.Keystore(tmsID)
}

type cleanupStorage interface {
	AcquireCleanupLeadership(ctx context.Context) (dbdriver.CleanupLeadership, bool, error)
	GetDeletedTokensPendingSKICleanup(ctx context.Context, olderThan time.Duration, limit int) ([]dbdriver.DeletedToken, error)
	MarkTokenCleaned(ctx context.Context, txID string, index uint64, cleanedBy string) error
}

// cleanupStorageAdapter adapts the tokendb storage to the cleanup.Storage interface
type cleanupStorageAdapter struct {
	storage cleanupStorage
}

func (a *cleanupStorageAdapter) AcquireCleanupLeadership(ctx context.Context) (Leadership, bool, error) {
	leadership, acquired, err := a.storage.AcquireCleanupLeadership(ctx)
	if err != nil || !acquired {
		return nil, acquired, err
	}

	return &leadershipAdapter{leadership: leadership}, true, nil
}

func (a *cleanupStorageAdapter) GetDeletedTokensPendingSKICleanup(ctx context.Context, olderThan time.Duration, limit int) ([]DeletedToken, error) {
	driverTokens, err := a.storage.GetDeletedTokensPendingSKICleanup(ctx, olderThan, limit)
	if err != nil {
		return nil, err
	}
	// Convert driver.DeletedToken to DeletedToken
	tokens := make([]DeletedToken, len(driverTokens))
	for i, dt := range driverTokens {
		tokens[i] = DeletedToken{
			TxID:          dt.TxID,
			Index:         dt.Index,
			OwnerIdentity: dt.OwnerIdentity,
			OwnerType:     dt.OwnerType,
			DeletedAt:     dt.DeletedAt,
		}
	}

	return tokens, nil
}

func (a *cleanupStorageAdapter) MarkTokenCleaned(ctx context.Context, txID string, index uint64, cleanedBy string) error {
	return a.storage.MarkTokenCleaned(ctx, txID, index, cleanedBy)
}

// leadershipAdapter adapts driver.CleanupLeadership to Leadership
type leadershipAdapter struct {
	leadership dbdriver.CleanupLeadership
}

func (l *leadershipAdapter) Close() error {
	return l.leadership.Close()
}
