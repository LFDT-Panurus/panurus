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

// enabledModule returns a Module installed on a container that has none of FSC's types, so that
// invoking its start or stop dependencies fails.
func enabledModule(t *testing.T) *Module {
	t.Helper()
	m := &Module{}
	require.NoError(t, m.Install(dig.New(), &staticConfig{bools: map[string]bool{"token.enabled": true}}))

	return m
}

// TestModuleStopWithoutStartDoesNothing checks that Stop does nothing for a module that never
// started, as FSC's Stopper contract asks.
func TestModuleStopWithoutStartDoesNothing(t *testing.T) {
	require.NoError(t, enabledModule(t).Stop(t.Context()))
}

// TestModuleStopAfterFailedStartStops checks that Stop still stops what a failed Start may have
// started: startTokenServices runs every step even when one fails.
func TestModuleStopAfterFailedStartStops(t *testing.T) {
	m := enabledModule(t)
	require.Error(t, m.Start(t.Context(), m.c))
	stops := 0
	m.stop = func(*dig.Container) error {
		stops++

		return nil
	}

	require.NoError(t, m.Stop(t.Context()))
	assert.Equal(t, 1, stops)
	require.NoError(t, m.Stop(t.Context()))
	assert.Equal(t, 1, stops, "a second Stop must not stop again")
}

// TestModuleStopReturnsWhenContextIsDone checks that Stop returns once ctx is done, even if the
// token services do not stop, so that the modules below can still stop.
func TestModuleStopReturnsWhenContextIsDone(t *testing.T) {
	m := enabledModule(t)
	require.Error(t, m.Start(t.Context(), m.c))
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	m.stop = func(*dig.Container) error {
		<-release

		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	done := make(chan error, 1)
	go func() { done <- m.Stop(ctx) }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("Stop did not return after ctx was done")
	}
}

// TestSDKStartWithoutNewFrom checks that an SDK built by hand, without NewFrom, reports an
// error before it starts the SDK it wraps.
func TestSDKStartWithoutNewFrom(t *testing.T) {
	registry := viewsdk.NewServiceRegistry()
	require.NoError(t, registry.RegisterService(&staticConfig{}))
	base := &startRecorder{SDK: viewsdk.NewBase(dig.New(dig.DryRun(true)), registry)}
	s := &SDK{SDK: base}

	require.ErrorContains(t, s.Start(t.Context()), "not built with NewFrom")
	require.False(t, base.started, "the wrapped SDK must not start")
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
