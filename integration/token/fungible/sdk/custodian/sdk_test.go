/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package custodian

import (
	"context"
	"testing"

	tokensdk "github.com/LFDT-Panurus/panurus/token/sdk/dig"
	fabricsdk "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk/sdktest"
	"github.com/stretchr/testify/require"
	"go.uber.org/dig"
)

type noopSDK struct {
	driver.SDK
	c *dig.Container
}

func (n noopSDK) Container() *dig.Container   { return n.c }
func (noopSDK) Install(context.Context) error { return nil }

type testModule struct{}

func (testModule) Install(*dig.Container, driver.ConfigService) error { return nil }
func (testModule) Init(ctx context.Context, c *dig.Container) error {
	return NewFrom(noopSDK{c: c}).Install(ctx)
}

func TestAllWiring(t *testing.T) {
	require.NoError(t, sdktest.DryRunWiring(
		t.Context(),
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &tokensdk.Module{}, testModule{}},
		sdktest.WithBool("token.enabled", true),
	))
}
