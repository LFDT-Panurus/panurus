/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"fmt"
	"testing"
	"time"

	fabricsdk "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk/sdktest"
	"github.com/stretchr/testify/require"
	"go.uber.org/dig"

	driver3 "github.com/LFDT-Panurus/panurus/token/services/network/driver"
)

func TestFabricWiring(t *testing.T) {
	require.NoError(t, sdktest.DryRunWiring(
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &Module{}},
		sdktest.WithBool("token.enabled", true),
		sdktest.WithBool("fabric.enabled", true),
	))
}

func TestFabricWiring_TokenDisabled(t *testing.T) {
	// Test with token platform disabled
	require.NoError(t, sdktest.DryRunWiring(
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &Module{}},
		sdktest.WithBool("token.enabled", false),
		sdktest.WithBool("fabric.enabled", true),
	))
}

// TestNewFromLifecycle drives the SDK that nodes run, built by NewFrom, through Install, Start
// and Stop on a dry-run container: dig resolves every dependency but calls no constructor and
// no invoked function, so the test checks the wiring of each phase, not the start order.
func TestNewFromLifecycle(t *testing.T) {
	for _, tokenEnabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("token.enabled=%t", tokenEnabled), func(t *testing.T) {
			registry := viewsdk.NewServiceRegistry()
			require.NoError(t, registry.RegisterService(&staticConfig{bools: map[string]bool{
				"token.enabled":  tokenEnabled,
				"fabric.enabled": true,
			}}))
			base := viewsdk.Wrap(viewsdk.Wrap(viewsdk.NewBase(dig.New(dig.DryRun(true)), registry), &viewsdk.Module{}), &fabricsdk.Module{})
			s := NewFrom(base)

			require.NoError(t, s.Install(t.Context()))
			require.NoError(t, s.Start(t.Context()))
			require.NoError(t, s.Stop(t.Context()))
		})
	}
}

// TestModuleStartResolvesNetworkDrivers checks that a dry-run wiring test that composes Module
// reaches the start-phase dependencies: a network driver whose constructor needs a missing type
// must fail the wiring.
func TestModuleStartResolvesNetworkDrivers(t *testing.T) {
	err := sdktest.DryRunWiring(
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &Module{}, brokenDriverModule{}},
		sdktest.WithBool("token.enabled", true),
		sdktest.WithBool("fabric.enabled", true),
	)
	require.ErrorContains(t, err, "missingDependency")
}

type missingDependency struct{}

// brokenDriverModule provides a network driver that needs a type nobody provides.
type brokenDriverModule struct{}

func (brokenDriverModule) Install(c *dig.Container, _ driver.ConfigService) error {
	return c.Provide(func(*missingDependency) driver3.Driver { return nil }, dig.Group("network-drivers"))
}

// staticConfig is a driver.ConfigService that returns the booleans it holds and zero values
// for everything else, like the unexported configuration of sdktest.DryRunWiring.
type staticConfig struct {
	bools map[string]bool
}

func (c *staticConfig) GetBool(key string) bool                { return c.bools[key] }
func (*staticConfig) GetString(string) string                  { return "" }
func (*staticConfig) GetInt(string) int                        { return 0 }
func (*staticConfig) GetDuration(string) time.Duration         { return 0 }
func (*staticConfig) GetStringSlice(string) []string           { return nil }
func (*staticConfig) IsSet(string) bool                        { return false }
func (*staticConfig) UnmarshalKey(string, any) error           { return nil }
func (*staticConfig) GetPath(string) string                    { return "" }
func (*staticConfig) TranslatePath(string) string              { return "" }
func (*staticConfig) RawSubtree(string) (map[string]any, bool) { return nil, false }
func (*staticConfig) RawSubtrees(string) []map[string]any      { return nil }

func TestHelperFunctionsExist(t *testing.T) {
	// Verify helper functions exist and can be referenced
	require.NotNil(t, connectNetworks)
	require.NotNil(t, registerNetworkDrivers)
}
