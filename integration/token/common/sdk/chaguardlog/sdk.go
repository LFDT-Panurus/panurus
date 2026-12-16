/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package chaguardlog

import (
	"context"
	"errors"

	dlog "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/sdk"
	tokensdk "github.com/LFDT-Panurus/panurus/token/sdk/dig"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/pp"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/tms"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fsc/support/libp2p"
	chaguarsdk "github.com/hyperledger-labs/fabric-smart-client/platform/chaguar/sdk"
	fabricsdk "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"go.uber.org/dig"
)

type SDK struct {
	driver.SDK
}

func NewSDK(registry driver.Registry) *SDK {
	base := viewsdk.Compose(registry, &viewsdk.Module{}, &fabricsdk.Module{}, &chaguarsdk.Module{})

	return &SDK{SDK: viewsdk.Wrap(viewsdk.Wrap(tokensdk.NewFrom(base), libp2p.Module{}), &module{})}
}

func NewFrom(s driver.SDK) *SDK {
	return &SDK{SDK: viewsdk.Wrap(viewsdk.Wrap(s, libp2p.Module{}), &module{})}
}

func (p *SDK) FabricEnabled() bool {
	return p.ConfigService().GetBool("fabric.enabled")
}

type module struct{ enabled bool }

func (m *module) Install(c *dig.Container, cfg driver.ConfigService) error {
	m.enabled = cfg.GetBool("fabric.enabled")
	if !m.enabled {
		return nil
	}

	return provideChaguarDlog(c)
}

func (m *module) Init(_ context.Context, c *dig.Container) error {
	if !m.enabled {
		return nil
	}

	return initChaguarDlog(c)
}

func provideChaguarDlog(c *dig.Container) error {
	return errors.Join(
		// token driver
		sdk.RegisterTokenDriverDependencies(c),
		c.Provide(dlog.NewTokenDriver, dig.Group("token-drivers")),
		c.Provide(dlog.NewValidatorDriver, dig.Group("validator-drivers")),

		// Chaguar
		c.Provide(chaguar.NewDriver, dig.Group("network-drivers")),
		c.Provide(tms.NewSubmitterFromFNS, dig.As(new(tms.Submitter))),
		c.Provide(tms.NewTMSDeployerService, dig.As(new(tms.DeployerService))),
		c.Provide(pp.NewPublicParametersService),
		c.Provide(viewsdk.Identity[*pp.PublicParametersService](), dig.As(new(pp.Loader))),
	)
}

func initChaguarDlog(c *dig.Container) error {
	return errors.Join(
		viewsdk.Register[tms.DeployerService](c),
		viewsdk.Register[pp.Loader](c),
	)
}
