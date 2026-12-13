/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package dummy

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/certifier/driver"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
)

type certificationClient struct{}

func (c *certificationClient) IsCertified(ctx context.Context, id *token2.ID) bool {
	return true
}

func (c *certificationClient) RequestCertification(ctx context.Context, ids ...*token2.ID) error {
	return nil
}

func (c *certificationClient) Start() error {
	return nil
}

type certificationService struct{}

func (c *certificationService) Start() error {
	return nil
}

type Driver struct{}

func NewDriver() *Driver {
	return &Driver{}
}

func (d *Driver) NewCertificationClient(ctx context.Context, tms *token.ManagementService) (driver.CertificationClient, error) {
	return &certificationClient{}, nil
}

func (d *Driver) NewCertificationService(tms *token.ManagementService, wallet string) (driver.CertificationService, error) {
	return &certificationService{}, nil
}
