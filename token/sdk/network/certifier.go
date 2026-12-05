/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package network

import (
	"context"
	"sync"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/certifier"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// CertificationClientProvider creates certification clients for token management services.
type CertificationClientProvider struct {
	newClient func(ctx context.Context, tms *token.ManagementService) (driver.CertificationClient, error)

	// mu guards clients and stopped.
	mu      sync.Mutex
	clients []interface{ Stop() error }
	stopped bool
}

// NewCertificationClientProvider creates a new certification client provider.
func NewCertificationClientProvider() *CertificationClientProvider {
	return &CertificationClientProvider{
		newClient: func(ctx context.Context, tms *token.ManagementService) (driver.CertificationClient, error) {
			return certifier.NewCertificationClient(ctx, tms)
		},
	}
}

// New creates a certification client for the given token management service.
func (c *CertificationClientProvider) New(ctx context.Context, tms *token.ManagementService) (driver.CertificationClient, error) {
	client, err := c.newClient(ctx, tms)
	if err != nil {
		return nil, err
	}
	if s, ok := client.(interface{ Stop() error }); ok {
		c.mu.Lock()
		c.clients = append(c.clients, s)
		c.mu.Unlock()
	}

	return client, nil
}

// Stop stops the clients created so far, which end their batching and worker goroutines. It is
// idempotent and returns the joined errors.
func (c *CertificationClientProvider) Stop() error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()

		return nil
	}
	c.stopped = true
	clients := c.clients
	c.mu.Unlock()

	var errs []error
	for _, s := range clients {
		errs = append(errs, s.Stop())
	}

	return errors.Join(errs...)
}
