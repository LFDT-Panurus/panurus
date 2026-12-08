/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/LFDT-Panurus/panurus/token/driver"
)

var (
	managementServiceProviderIndex = &ManagementServiceProvider{}
)

// Normalizer is used to set default values of ServiceOptions struct, if needed.
type Normalizer interface {
	// Normalize normalizes the given ServiceOptions struct.
	Normalize(opt *ServiceOptions) (*ServiceOptions, error)
}

type TMSNormalizer Normalizer

//go:generate counterfeiter -o ../internal/mock/token/mock/vp.go -fake-name VaultProvider . VaultProvider

// VaultProvider provides token vault instances
type VaultProvider interface {
	// Vault returns a token vault instance for the passed inputs
	Vault(network string, channel string, namespace string) (driver.Vault, error)
}

// SelectorManager handles token selection operations
type SelectorManager interface {
	// NewSelector returns a new Selector instance bound the passed id.
	NewSelector(id string) (Selector, error)
	// Unlock unlocks the tokens bound to the passed id, if any
	Unlock(ctx context.Context, id string) error
	// Close closes the selector and releases its memory/cpu resources
	Close(id string) error
}

// SelectorManagerProvider provides instances of SelectorManager
type SelectorManagerProvider interface {
	// SelectorManager returns a SelectorManager instance for the passed inputs.
	SelectorManager(tms *ManagementService) (SelectorManager, error)
}

// CertificationClientProvider provides instances of CertificationClient
type CertificationClientProvider interface {
	// New returns a new CertificationClient instance for the passed inputs
	New(ctx context.Context, tms *ManagementService) (driver.CertificationClient, error)
}

// providerLoggerName is the sub-component name the provider logs under.
const providerLoggerName = "tms"

// ManagementServiceProvider provides instances of the management service
type ManagementServiceProvider struct {
	loggerFactory               LoggerFactory
	logger                      Logger
	tmsProvider                 driver.TokenManagerServiceProvider
	normalizer                  TMSNormalizer
	certificationClientProvider CertificationClientProvider
	selectorManagerProvider     SelectorManagerProvider
	vaultProvider               VaultProvider

	// lock guards services only. It is never held while a management service is built.
	lock     sync.RWMutex
	services map[TMSID]*ManagementService
	// building serialises the creation and the update of each TMS, one key at a time.
	building keyedMutex
}

// keyedMutex hands out one mutex per key. Mutexes are never removed.
type keyedMutex struct{ m sync.Map }

// lock locks the mutex of key and returns its unlock function.
func (k *keyedMutex) lock(key any) func() {
	v, _ := k.m.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()

	return mu.Unlock
}

// NewManagementServiceProvider returns a new instance of ManagementServiceProvider
func NewManagementServiceProvider(
	loggerFactory LoggerFactory,
	tmsProvider driver.TokenManagerServiceProvider,
	normalizer TMSNormalizer,
	vaultProvider VaultProvider,
	certificationClientProvider CertificationClientProvider,
	selectorManagerProvider SelectorManagerProvider,
) *ManagementServiceProvider {
	p := &ManagementServiceProvider{
		loggerFactory:               loggerFactory,
		tmsProvider:                 tmsProvider,
		normalizer:                  normalizer,
		certificationClientProvider: certificationClientProvider,
		selectorManagerProvider:     selectorManagerProvider,
		vaultProvider:               vaultProvider,
		services:                    map[TMSID]*ManagementService{},
	}
	// Built once, and with the provider's own name rather than the empty one: the
	// factory is only contracted to handle a sub-component name.
	p.logger = p.newLogger(providerLoggerName)
	if _, ok := p.logger.(DebugEnabler); !ok && loggerFactory != nil {
		p.logger.Infof("logger [%T] does not implement token.DebugEnabler: debug-only self-checks are skipped", p.logger)
	}

	return p
}

// newLogger returns the Logger for the sub-component named by the non-empty parts,
// joined with ".". It falls back to a discarding logger when no factory was supplied,
// or when the factory returns nil. The provider's own logger is built once, in the
// constructor: a factory call is not free (it may derive a name, take a global lock
// and allocate a logger), and these run on the per-transaction path.
func (p *ManagementServiceProvider) newLogger(parts ...string) Logger {
	if p.loggerFactory == nil {
		return noopLogger{}
	}
	name := strings.Join(slices.DeleteFunc(slices.Clone(parts), func(s string) bool { return len(s) == 0 }), ".")
	if l := p.loggerFactory(name); l != nil {
		return l
	}

	return noopLogger{}
}

// GetManagementServiceProvider returns the management service provider from the passed service provider.
// The function panics if an error occurs.
// An alternative way is to use `s, err := sp.GetService(&ManagementServiceProvider{}) and catch the error manually.`
func GetManagementServiceProvider(sp ServiceProvider) *ManagementServiceProvider {
	s, err := sp.GetService(managementServiceProviderIndex)
	if err != nil {
		panic(err)
	}

	return s.(*ManagementServiceProvider)
}

// GetManagementService returns an instance of the management service for the passed options.
// If the management service has not been created yet, it will be created.
func (p *ManagementServiceProvider) GetManagementService(opts ...ServiceOption) (*ManagementService, error) {
	return p.managementService(opts...)
}

// Update updates the public parameters of the given TMS.
// It evicts the cached management wrapper before updating the underlying TMS, even if the update fails.
// Subsequent lookups wait for the update and build a wrapper around the currently cached core service.
// If the public parameters are identical to those in the current TMS, the core service is reused.
// If a TMS does not exist for the given ID, one is created with the given public parameters.
func (p *ManagementServiceProvider) Update(tmsID TMSID, val []byte) error {
	key := tmsID
	defer p.building.lock(key)()

	// Evict before the core can unload the old service. Keep the cache empty on errors:
	// an update can fail after replacing the core service, while unloading the old one.
	p.lock.Lock()
	delete(p.services, key)
	p.lock.Unlock()

	p.logger.Infof("update tms [%s] with public params [%s]", tmsID, Hashable(val))
	err := p.tmsProvider.Update(driver.ServiceOptions{
		Network:      tmsID.Network,
		Channel:      tmsID.Channel,
		Namespace:    tmsID.Namespace,
		PublicParams: val,
	})
	if err != nil {
		return fmt.Errorf("failed updating tms [%s]: %w", tmsID, err)
	}

	p.logger.Infof("update tms [%s] with public params [%s]...done", tmsID, Hashable(val))

	return nil
}

// ConfigurationFor returns the configuration for the given TMS id without building a
// management service. It returns an error if no configuration is found.
func (p *ManagementServiceProvider) ConfigurationFor(tmsID TMSID) (driver.Configuration, error) {
	return p.tmsProvider.ConfigurationFor(tmsID.Network, tmsID.Channel, tmsID.Namespace)
}

func (p *ManagementServiceProvider) managementService(opts ...ServiceOption) (*ManagementService, error) {
	opt, err := CompileServiceOptions(opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to compile options: %w", err)
	}
	opt, err = p.normalizer.Normalize(opt)
	if err != nil {
		return nil, fmt.Errorf("failed to normalize options: %w", err)
	}

	key := TMSID{Network: opt.Network, Channel: opt.Channel, Namespace: opt.Namespace}
	p.logger.Debugf("check existence token manager service for [%s]", key)
	p.lock.RLock()
	service, ok := p.services[key]
	p.lock.RUnlock()
	if ok {
		return service, nil
	}

	p.logger.Debugf("lock to create token manager service for [%s]", key)

	defer p.building.lock(key)()

	p.lock.RLock()
	service, ok = p.services[key]
	p.lock.RUnlock()
	if ok {
		return service, nil
	}

	var tokenService driver.TokenManagerService
	driverOpts := driver.ServiceOptions{
		Network:             opt.Network,
		Channel:             opt.Channel,
		Namespace:           opt.Namespace,
		PublicParamsFetcher: opt.PublicParamsFetcher,
		PublicParams:        opt.PublicParams,
		Params:              opt.Params,
	}
	tokenService, err = p.tmsProvider.GetTokenManagerService(driverOpts)
	if err != nil {
		return nil, fmt.Errorf("failed getting TMS for [%s]: %w", opt, err)
	}

	p.logger.Debugf("returning tms for [%s,%s,%s]", opt.Network, opt.Channel, opt.Namespace)

	ms, err := NewManagementService(
		TMSID{
			Network:   opt.Network,
			Channel:   opt.Channel,
			Namespace: opt.Namespace,
		},
		tokenService,
		p.newLogger(opt.Network, opt.Channel, opt.Namespace),
		p.vaultProvider,
		p.certificationClientProvider,
		p.selectorManagerProvider,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize token management service: %w", err)
	}
	p.lock.Lock()
	p.services[key] = ms
	p.lock.Unlock()

	return ms, nil
}
