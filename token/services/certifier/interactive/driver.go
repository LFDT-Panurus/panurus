/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package interactive

import (
	"context"
	"sync"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/certifier/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/events"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

const (
	configurationKey = "certification.interactive"
)

// certification holds the configuration for the interactive certifier, parsed
// from the TMS configuration under the "certification.interactive" key.
type certification struct {
	// IDs lists the endpoint identifiers of the remote certifier nodes.
	IDs []string `yaml:"ids,omitempty"`

	// MaxAttempts is the maximum number of times a certification request is
	// retried before the batch is discarded. Zero uses DefaultMaxAttempts.
	MaxAttempts int `yaml:"maxAttempts,omitempty"`

	// WaitTime is the backoff duration between retry attempts.
	// Zero uses DefaultWaitTime.
	WaitTime time.Duration `yaml:"waitTime,omitempty"`

	// BatchSize is the maximum number of tokens assembled into a single
	// certification request. Zero uses DefaultBatchSize.
	BatchSize int `yaml:"batchSize,omitempty"`

	// BufferSize is the capacity of the incoming token channel. Tokens are
	// dropped (and counted) when the buffer is full. Zero uses DefaultBufferSize.
	BufferSize int `yaml:"bufferSize,omitempty"`

	// FlushInterval is the maximum time a partial batch waits before being
	// dispatched to the worker pool. Zero uses DefaultFlushInterval.
	FlushInterval time.Duration `yaml:"flushInterval,omitempty"`

	// Workers is the number of concurrent goroutines that process certification
	// batches. Zero uses DefaultWorkers.
	Workers int `yaml:"workers,omitempty"`

	// ResponseTimeout is the maximum time the client waits for the certifier to
	// respond before treating the request as failed. Zero uses DefaultResponseTimeout.
	ResponseTimeout time.Duration `yaml:"responseTimeout,omitempty"`
}

type BackendFactory func(tms *token.ManagementService, wallet string) (Backend, error)

type Resolver interface {
	ResolveIdentities(endpoints ...string) ([]view.Identity, error)
}

//go:generate counterfeiter -test -o fake_subscriber_test.go -fake-name SubscriberMock . Subscriber
type Subscriber = events.Subscriber

type Driver struct {
	BackendFactory    BackendFactory
	Resolver          Resolver
	Subscriber        Subscriber
	ViewManager       ViewManager
	ResponderRegistry ResponderRegistry
	MetricsProvider   metrics.Provider

	Sync                 sync.Mutex
	CertificationClients map[string]*CertificationClient
	CertificationService *CertificationService
}

func NewDriver(backendFactory BackendFactory, resolver Resolver, subscriber Subscriber, viewManager ViewManager, responderRegistry ResponderRegistry, metricsProvider metrics.Provider) *Driver {
	return &Driver{
		BackendFactory:       backendFactory,
		Resolver:             resolver,
		Subscriber:           subscriber,
		ViewManager:          viewManager,
		ResponderRegistry:    responderRegistry,
		MetricsProvider:      metricsProvider,
		CertificationClients: map[string]*CertificationClient{},
	}
}

func (d *Driver) NewCertificationClient(ctx context.Context, tms *token.ManagementService) (driver.CertificationClient, error) {
	d.Sync.Lock()
	defer d.Sync.Unlock()

	k := tms.Channel() + ":" + tms.Namespace()

	if cm, ok := d.CertificationClients[k]; ok {
		return cm, nil
	}

	certification := &certification{}
	if err := tms.Configuration().UnmarshalKey(configurationKey, &certification); err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling certification config")
	}

	certifiers, err := d.Resolver.ResolveIdentities(certification.IDs...)
	if err != nil {
		return nil, errors.WithMessagef(err, "cannot resolve certifier identities")
	}

	if len(certifiers) == 0 {
		return nil, errors.Errorf("no certifier id configured")
	}

	cfg := certification.withDefaults()
	certificationClient := newCertificationClient(
		ctx,
		tms.Network(),
		tms.Channel(),
		tms.Namespace(),
		tms.Vault().NewQueryEngine(),
		tms.Vault().CertificationStorage(),
		d.ViewManager,
		certifiers,
		d.Subscriber,
		cfg.MaxAttempts,
		cfg.WaitTime,
		cfg.BatchSize,
		cfg.BufferSize,
		cfg.FlushInterval,
		cfg.Workers,
		cfg.ResponseTimeout,
		d.MetricsProvider,
	)
	if err := certificationClient.Scan(); err != nil {
		logger.Warnf("failed to scan the vault for tokens to be certified [%s]", err)
	}

	certificationClient.Start()

	d.CertificationClients[k] = certificationClient

	return certificationClient, nil
}

// withDefaults returns a copy of c where every non-positive tunable is replaced by its default.
func (c *certification) withDefaults() certification {
	out := *c
	out.MaxAttempts = positiveOr(c.MaxAttempts, defaultMaxAttempts)
	out.WaitTime = positiveOr(c.WaitTime, defaultWaitTime)
	out.BatchSize = positiveOr(c.BatchSize, defaultBatchSize)
	out.BufferSize = positiveOr(c.BufferSize, defaultBufferSize)
	out.FlushInterval = positiveOr(c.FlushInterval, defaultFlushInterval)
	out.Workers = positiveOr(c.Workers, defaultWorkers)
	out.ResponseTimeout = positiveOr(c.ResponseTimeout, defaultResponseTimeout)

	return out
}

// positiveOr returns v if it is strictly positive, def otherwise.
func positiveOr[T int | time.Duration](v, def T) T {
	if v <= 0 {
		return def
	}

	return v
}

func (d *Driver) NewCertificationService(tms *token.ManagementService, wallet string) (driver.CertificationService, error) {
	d.Sync.Lock()
	defer d.Sync.Unlock()

	if d.CertificationService == nil {
		backend, err := d.BackendFactory(tms, wallet)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to create backend")
		}

		d.CertificationService = newCertificationService(d.ResponderRegistry, d.MetricsProvider, backend)
	}

	d.CertificationService.SetWallet(tms, wallet)

	return d.CertificationService, nil
}

// ChaincodeBackend is a Backend that loads the tokens to certify from the token chaincode.
type ChaincodeBackend struct{}

func (c *ChaincodeBackend) Load(context view.Context, cr *CertificationRequest) ([][]byte, error) {
	logger.Debugf("invoke chaincode to get commitments for [%v]", cr.IDs)
	// TODO: if the certifier fetches all token transactions, it might have the tokens in its on vault.
	tokensBoxed, err := context.RunView(tcc.NewGetTokensView(cr.Channel, cr.Namespace, cr.IDs...))
	if err != nil {
		return nil, errors.WithMessagef(err, "failed getting tokens [%s:%s][%v]", cr.Channel, cr.Namespace, cr.IDs)
	}

	tokenOutputs, ok := tokensBoxed.([][]byte)
	if !ok {
		return nil, errors.Errorf("expected [][]byte, got [%T]", tokensBoxed)
	}
	for i, out := range tokenOutputs {
		if len(out) == 0 {
			// QueryTokens reports an absent token as a nil entry rather than an error, but
			// certification requires the token to genuinely exist on the ledger.
			return nil, errors.Errorf("token [%v] does not exist on the ledger", cr.IDs[i])
		}
	}

	return tokenOutputs, nil
}
