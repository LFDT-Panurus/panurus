/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package chaguardlog

import (
	"testing"

	tokensdk "github.com/LFDT-Panurus/panurus/token/sdk/dig"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fsc/support/libp2p"
	chaguarsdk "github.com/hyperledger-labs/fabric-smart-client/platform/chaguar/sdk"
	fabricsdk "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk/sdktest"
	"github.com/stretchr/testify/require"
)

func TestChaguarWiring(t *testing.T) {
	require.NoError(t, sdktest.DryRunWiring(
		t.Context(),
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &chaguarsdk.Module{}, &tokensdk.Module{}, libp2p.Module{}, &module{}},
		sdktest.WithBool("token.enabled", true),
		sdktest.WithBool("fabric.enabled", true),
	))
}

// TestChaguarWiringTokenDisabled checks that a node with Fabric on and the token platform off
// installs: the Chaguar token services need the token module, which is off.
func TestChaguarWiringTokenDisabled(t *testing.T) {
	require.NoError(t, sdktest.DryRunWiring(
		t.Context(),
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &chaguarsdk.Module{}, &tokensdk.Module{}, libp2p.Module{}, &module{}},
		sdktest.WithBool("fabric.enabled", true),
	))
}
