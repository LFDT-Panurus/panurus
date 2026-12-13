/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"github.com/LFDT-Panurus/panurus/token/core"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	v1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// ppmFactory contains the static logic of the fabtoken driver.
type ppmFactory struct{ validatorDriver }

// NewPPMFactory returns a new factory for the fabtoken public parameters manager.
func NewPPMFactory() core.NamedFactory[driver.PPMFactory] {
	return core.NamedFactory[driver.PPMFactory]{
		Name:   core.DriverIdentifier(v1.FabTokenDriverName, v1.ProtocolV1),
		Driver: &ppmFactory{},
	}
}

// NewPublicParametersManager returns a new fabtoken public parameters manager for the passed public parameters.
func (d *ppmFactory) NewPublicParametersManager(params driver.PublicParameters) (driver.PublicParamsManager, error) {
	pp, ok := params.(*v1.PublicParams)
	if !ok {
		return nil, errors.Errorf("invalid public parameters type [%T]", params)
	}

	return common.NewPublicParamsManagerFromParams[*v1.PublicParams](pp)
}
