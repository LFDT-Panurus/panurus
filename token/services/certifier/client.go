/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package certifier

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/certifier/driver"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

type CertificationClient struct {
	c driver.CertificationClient
}

func NewCertificationClient(ctx context.Context, tms *token.ManagementService) (*CertificationClient, error) {
	driver := tms.PublicParametersManager().PublicParameters().CertificationDriver()
	d, ok := holder.Get(driver)
	if !ok {
		return nil, errors.Errorf("certifier driver [%s] not found", driver)
	}
	c, err := d.NewCertificationClient(ctx, tms)
	if err != nil {
		return nil, errors.Wrapf(err, "failed instantiating certification manager with driver [%s]", driver)
	}

	return &CertificationClient{c: c}, nil
}

// Stop ends the background work of the driver client, if it has any: the client the interactive
// driver creates runs a batching goroutine and a worker pool. It is idempotent.
func (c *CertificationClient) Stop() error {
	if s, ok := c.c.(interface{ Stop() }); ok {
		s.Stop()
	}

	return nil
}

func (c *CertificationClient) IsCertified(ctx context.Context, id *token2.ID) bool {
	return c.c.IsCertified(ctx, id)
}

func (c *CertificationClient) RequestCertification(ctx context.Context, ids ...*token2.ID) error {
	return c.c.RequestCertification(ctx, ids...)
}
