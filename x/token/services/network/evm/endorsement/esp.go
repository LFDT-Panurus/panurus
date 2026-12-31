/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"context"
	"sync"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/abi"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
)

// ServiceFactory builds the endorsement service for a TMS, and caches it.
//
// The service is keyed by TMS because that is the unit RequestApproval works in, but it no longer
// holds anything derived from a TMS: the initiator collects signatures and takes the delta from the
// endorsers, so nothing on that side needs a validator. Validation lives entirely in the responder,
// which resolves its TMS when a request arrives.
//
// What the factory holds unconditionally is only what is genuinely shared by every TMS on this
// network: the chain client and the view manager that runs the initiator. Everything else - the
// endorser set, threshold, EIP-712 domain, TokenState and the parameters a delta binds to - is
// per-TMS, since two TMS sharing one network can each have their own TokenState clone and their own
// endorsement policy (design: every TMS's contracts.tokenState is documented as "this TMS's TokenState
// clone"). Register binds one TMS's configuration in; ForTMS and NewResponder's returned Responder
// both resolve it by TMS id rather than assuming the network has only one.
type ServiceFactory struct {
	client      client.EVMClient
	viewManager ViewManager
	ppValidator PublicParamsValidator
	rateLimiter ratelimit.Limiter

	mu       sync.Mutex
	perTMS   map[string]TMSConfig
	services map[string]*Service
}

// FactoryConfig carries what a ServiceFactory needs that is genuinely shared across every TMS on this
// network.
type FactoryConfig struct {
	// Client reads the chain during validation.
	Client client.EVMClient
	// ViewManager runs the initiator.
	ViewManager ViewManager
	// PPValidator deserializes and validates a KindSetup request's new public parameters. It is
	// resolved from what the bytes themselves declare, so it needs no TMS - unlike Client, it is used
	// only for setup requests, never for reading token state.
	PPValidator PublicParamsValidator
	// RateLimiter enforces per-peer failure-weighted verification rate limiting on responders
	// created by this factory. Nil disables rate limiting.
	RateLimiter ratelimit.Limiter
}

// TMSConfig is what one TMS contributes to the endorsement factory: its own endorser set, quorum,
// EIP-712 domain and the contract and parameters a delta binds to.
type TMSConfig struct {
	// Registry binds each endorser's address to the identity that speaks for it.
	Registry *Registry
	// Threshold is how many distinct endorsements a transaction needs.
	Threshold int
	// Domain is the EIP-712 domain, bound to the chain and this TMS's TokenState.
	Domain eip712.Domain
	// TokenState is the contract validation reads through.
	TokenState client.Address
	// BlockTag is the tag validation reads at.
	BlockTag string
	// PublicParams supplies the parameters a delta is bound to.
	PublicParams PublicParamsProvider
	// Authorizer is this TMS's allowlist of requesters, the identities this node endorses for on its
	// behalf for ordinary token approvals (KindApproval). Nil means this node is not an endorser for
	// the TMS, and every request for it is refused.
	Authorizer *Authorizer
	// SetupAuthorizer is the separate, fail-closed allowlist of identities permitted to request
	// public-parameters updates (KindSetup). Nil means this node refuses all KindSetup requests for
	// this TMS; it never falls back to Authorizer.
	SetupAuthorizer *Authorizer
}

// NewServiceFactory returns a factory for the given network. Register must be called once per TMS
// before ForTMS or the Responder NewResponder returns can serve that TMS's requests.
func NewServiceFactory(cfg FactoryConfig) (*ServiceFactory, error) {
	if cfg.Client == nil {
		return nil, errors.New("endorsement factory: nil evm client")
	}
	if cfg.ViewManager == nil {
		return nil, errors.New("endorsement factory: nil view manager")
	}
	if cfg.PPValidator == nil {
		return nil, errors.New("endorsement factory: nil public parameters validator")
	}

	return &ServiceFactory{
		client:      cfg.Client,
		viewManager: cfg.ViewManager,
		ppValidator: cfg.PPValidator,
		rateLimiter: cfg.RateLimiter,
		perTMS:      map[string]TMSConfig{},
		services:    map[string]*Service{},
	}, nil
}

// Register binds one TMS's endorsement configuration to the factory. Calling it again for the same
// TMS replaces the configuration but does not evict an already-built Service; that only happens
// through the usual public-parameters-update eviction path the driver drives separately.
func (f *ServiceFactory) Register(tmsID token2.TMSID, cfg TMSConfig) error {
	if tmsID.Network == "" {
		return errors.New("endorsement factory: tms id without a network")
	}
	if cfg.Registry == nil {
		return errors.New("endorsement factory: nil registry")
	}
	if cfg.PublicParams == nil {
		return errors.New("endorsement factory: nil public parameters provider")
	}
	if cfg.Threshold < 1 || cfg.Threshold > cfg.Registry.Len() {
		return errors.Errorf("endorsement factory: threshold %d out of range [1,%d]",
			cfg.Threshold, cfg.Registry.Len())
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.perTMS[tmsID.String()] = cfg

	return nil
}

// configFor returns the registered configuration for a TMS, or an error naming it if none was ever
// registered - the same refusal shape as a TMS this endorser genuinely does not serve.
func (f *ServiceFactory) configFor(tmsID token2.TMSID) (TMSConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cfg, ok := f.perTMS[tmsID.String()]
	if !ok {
		return TMSConfig{}, errors.Errorf("endorsement factory: no configuration registered for tms [%s]", tmsID)
	}

	return cfg, nil
}

// ForTMS returns the endorsement service for the given TMS, building it on first use.
func (f *ServiceFactory) ForTMS(tmsID token2.TMSID) (*Service, error) {
	if tmsID.Network == "" {
		return nil, errors.New("endorsement factory: tms id without a network")
	}
	key := tmsID.String()

	f.mu.Lock()
	if service, ok := f.services[key]; ok {
		f.mu.Unlock()

		return service, nil
	}
	f.mu.Unlock()

	cfg, err := f.configFor(tmsID)
	if err != nil {
		return nil, err
	}

	service, err := NewService(cfg.Registry, cfg.Threshold, cfg.Domain, f.viewManager)
	if err != nil {
		return nil, errors.Wrapf(err, "endorsement factory: failed to build the service for [%s]", tmsID)
	}

	f.mu.Lock()
	f.services[key] = service
	f.mu.Unlock()

	return service, nil
}

// TMSResolver returns the management service for a TMS id. It is called when a request arrives rather
// than at construction, for two reasons: it lets an endorser be registered before its TMS exists, and
// it keeps both sides off a management service that a public-parameters update has since replaced.
type TMSResolver func(tmsID token2.TMSID) (*token2.ManagementService, error)

// NewResponder builds the view that answers endorsement requests. The wiring registers it only on a
// node configured as an endorser; a node without a signing key has nothing to answer with.
//
// It is deliberately not tied to a TMS. An endorser has to be registered before any request reaches
// it, and that is before its TMS has necessarily been built, since building one goes through the
// network driver. The TMS is therefore resolved per request, from the id the request carries.
//
// Requests are authorized against the allowlist of the TMS they name (TMSConfig.Authorizer), since
// this one responder answers for every TMS on the node.
func (f *ServiceFactory) NewResponder(
	signer EndorserSigner,
	resolve TMSResolver,
) (*Responder, error) {
	if signer == nil {
		return nil, errors.New("endorsement factory: an endorser needs a signing key")
	}
	if resolve == nil {
		return nil, errors.New("endorsement factory: an endorser needs a way to resolve a tms")
	}

	r := NewResponder(
		func(tmsID token2.TMSID) (*Authorizer, error) {
			cfg, err := f.configFor(tmsID)
			if err != nil {
				return nil, err
			}
			if cfg.Authorizer == nil {
				return nil, errors.Errorf("this node is not an endorser for tms [%s]", tmsID)
			}

			return cfg.Authorizer, nil
		},
		func(tmsID token2.TMSID) (*Authorizer, error) {
			cfg, err := f.configFor(tmsID)
			if err != nil {
				return nil, err
			}
			if cfg.SetupAuthorizer == nil {
				return nil, errors.Errorf("this node does not accept setup requests for tms [%s]", tmsID)
			}

			return cfg.SetupAuthorizer, nil
		},
		func(tmsID token2.TMSID) (*DeltaFactory, error) {
			tms, err := resolve(tmsID)
			if err != nil {
				return nil, errors.Wrapf(err, "failed to resolve tms [%s]", tmsID)
			}
			validator, err := tms.Validator()
			if err != nil {
				return nil, errors.Wrapf(err, "failed to get the validator for [%s]", tmsID)
			}
			cfg, err := f.configFor(tmsID)
			if err != nil {
				return nil, err
			}

			return NewDeltaFactory(validator, tms.PublicParametersManager(), cfg.PublicParams, f.client, cfg.TokenState, cfg.BlockTag), nil
		},
		func(tmsID token2.TMSID) (*SetupDeltaFactory, error) {
			// Deliberately does not call resolve: a first-time setup request runs before any TMS exists
			// for tmsID, and configFor's registration is populated from this network's declared
			// namespaces (driver.go's installEndorsement), not from a built management service, so it is
			// available regardless.
			cfg, err := f.configFor(tmsID)
			if err != nil {
				return nil, err
			}

			// A re-setup is verified against the issuers' keys through the TMS, resolved only then: a
			// first-time setup has no TMS, and a re-setup with none to resolve is refused.
			verifiers := func() (IssuerVerifierProvider, error) {
				tms, err := resolve(tmsID)
				if err != nil {
					return nil, errors.Wrapf(err, "failed to resolve tms [%s]", tmsID)
				}
				if tms == nil {
					return nil, errors.Errorf("failed to resolve tms [%s]: nil management service", tmsID)
				}
				sig := tms.SigService()
				if sig == nil {
					return nil, errors.Errorf("failed to resolve signature service for tms [%s]", tmsID)
				}

				return sig, nil
			}

			sf := NewSetupDeltaFactory(f.ppValidator, cfg.PublicParams, cfg.Domain, verifiers)
			sf.checkGraphHiding = func(ctx context.Context) (bool, error) {
				raw, err := f.client.Call(ctx, cfg.TokenState, abi.MethodID("graphHiding()"), client.BlockTagLatest)
				if err != nil {
					return false, err
				}
				if len(raw) != 32 {
					return false, errors.Errorf("graphHiding: expected 32-byte bool word, got %d bytes", len(raw))
				}
				v, err := abi.DecodeUint64(raw)
				if err != nil {
					return false, err
				}
				if v > 1 {
					return false, errors.Errorf("graphHiding: invalid bool value %d", v)
				}

				return v == 1, nil
			}

			return sf, nil
		},
		signer,
		func(tmsID token2.TMSID) (eip712.Domain, error) {
			cfg, err := f.configFor(tmsID)
			if err != nil {
				return eip712.Domain{}, err
			}

			return cfg.Domain, nil
		},
	)
	r.knownCaller = f.isKnownCaller
	r.rateLimiter = f.rateLimiter

	return r, nil
}

// isKnownCaller reports whether caller is authorized by any registered TMS's approval or setup
// allowlist, allowing Responder.Call to reject completely unknown peers before reading and
// unmarshaling the wire payload.
func (f *ServiceFactory) isKnownCaller(caller view.Identity) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, cfg := range f.perTMS {
		if cfg.Authorizer != nil && cfg.Authorizer.Authorize(caller) == nil {
			return true
		}
		if cfg.SetupAuthorizer != nil && cfg.SetupAuthorizer.Authorize(caller) == nil {
			return true
		}
	}

	return false
}
