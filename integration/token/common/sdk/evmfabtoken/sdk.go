/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package evmfabtoken composes the Token SDK with the EVM network driver and the fabtoken token
// driver, mirroring ffabtoken (fabric). It is the plain-token counterpart of evmdlog.
package evmfabtoken

import (
	"errors"

	ftscore "github.com/LFDT-Panurus/panurus/token/core"
	fabtoken "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/sdk"
	tokensdk "github.com/LFDT-Panurus/panurus/token/sdk/dig"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm"
	evmendorsement "github.com/LFDT-Panurus/panurus/x/token/services/network/evm/endorsement"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fsc/support/libp2p"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"go.uber.org/dig"
)

// SDK is the node SDK for a fabtoken TMS backed by an EVM network.
type SDK struct {
	driver.SDK
}

// NewSDK returns the composed SDK over a fresh registry.
func NewSDK(registry driver.Registry) *SDK {
	return &SDK{SDK: viewsdk.Wrap(viewsdk.Wrap(tokensdk.NewSDK(registry), libp2p.Module{}), module{})}
}

// NewFrom returns the composed SDK layered on an existing one.
func NewFrom(s driver.SDK) *SDK {
	return &SDK{SDK: viewsdk.Wrap(viewsdk.Wrap(s, libp2p.Module{}), module{})}
}

type module struct{}

func (module) Install(c *dig.Container, _ driver.ConfigService) error {
	return provideEVMFabtoken(c)
}

func provideEVMFabtoken(c *dig.Container) error {
	return errors.Join(
		sdk.RegisterTokenDriverDependencies(c),
		c.Provide(evm.NewDriver, dig.Group("network-drivers")),
		c.Provide(fabtoken.NewTokenDriver, dig.Group("token-drivers")),
		c.Provide(fabtoken.NewValidatorDriver, dig.Group("validator-drivers")),
		c.Provide(
			viewsdk.Identity[*ftscore.TokenDriverService](),
			dig.As(new(evmendorsement.PublicParamsValidator)),
		),
	)
}
