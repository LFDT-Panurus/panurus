/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"context"
	"fmt"
	"testing"
	"time"

	fabricsdk "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk/sdktest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/dig"

	driver3 "github.com/LFDT-Panurus/panurus/token/services/network/driver"
)

func TestFabricWiring(t *testing.T) {
	require.NoError(t, sdktest.DryRunWiring(
		t.Context(),
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &Module{}},
		sdktest.WithBool("token.enabled", true),
		sdktest.WithBool("fabric.enabled", true),
	))
}

func TestFabricWiring_TokenDisabled(t *testing.T) {
	// Test with token platform disabled
	require.NoError(t, sdktest.DryRunWiring(
		t.Context(),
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
		t.Context(),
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

// TestNewFromStartsTokenServicesAfterParent checks that the SDK NewFrom builds starts the token
// services only after the modules below have started: the parent must start before the token
// start fails on a network driver with a missing dependency.
func TestNewFromStartsTokenServicesAfterParent(t *testing.T) {
	registry := viewsdk.NewServiceRegistry()
	require.NoError(t, registry.RegisterService(&staticConfig{bools: map[string]bool{"token.enabled": true, "fabric.enabled": true}}))
	base := viewsdk.NewBase(dig.New(dig.DryRun(true)), registry)
	parent := &startRecorder{SDK: viewsdk.Wrap(viewsdk.Wrap(viewsdk.Wrap(base, &viewsdk.Module{}), &fabricsdk.Module{}), brokenDriverModule{})}
	s := NewFrom(parent)

	require.NoError(t, s.Install(t.Context()))
	require.ErrorContains(t, s.Start(t.Context()), "missingDependency")
	assert.True(t, parent.started, "the token services started before the modules below")
}

// startRecorder records that the SDK it wraps has started.
type startRecorder struct {
	driver.SDK
	started bool
}

func (r *startRecorder) Start(ctx context.Context) error {
	r.started = true

	return r.SDK.Start(ctx)
}
