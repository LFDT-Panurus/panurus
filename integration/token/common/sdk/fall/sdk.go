/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fall

import (
	"errors"

	fabtoken "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/driver"
	dlog "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/sdk"
	tokensdk "github.com/LFDT-Panurus/panurus/token/sdk/dig"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fsc/support/libp2p"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"go.uber.org/dig"
)

type SDK struct {
	driver.SDK
}

func NewSDK(registry driver.Registry) *SDK {
	return &SDK{SDK: viewsdk.Wrap(viewsdk.Wrap(tokensdk.NewSDK(registry), libp2p.Module{}), module{})}
}

func NewFrom(s driver.SDK) *SDK {
	return &SDK{SDK: viewsdk.Wrap(viewsdk.Wrap(s, libp2p.Module{}), module{})}
}

type module struct{}

func (module) Install(c *dig.Container, _ driver.ConfigService) error {
	return provideFall(c)
}

func provideFall(c *dig.Container) error {
	return errors.Join(
		sdk.RegisterTokenDriverDependencies(c),
		c.Provide(fabric.NewGenericDriver, dig.Group("network-drivers")),
		c.Provide(fabtoken.NewTokenDriver, dig.Group("token-drivers")),
		c.Provide(fabtoken.NewValidatorDriver, dig.Group("validator-drivers")),
		c.Provide(dlog.NewTokenDriver, dig.Group("token-drivers")),
		c.Provide(dlog.NewValidatorDriver, dig.Group("validator-drivers")),
	)
}
