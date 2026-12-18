/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evmfabtoken

import (
	"testing"

	tokensdk "github.com/LFDT-Panurus/panurus/token/sdk/dig"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fsc/support/libp2p"
	fabricsdk "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk/sdktest"
	"github.com/stretchr/testify/require"
)

func TestEVMWiring(t *testing.T) {
	require.NoError(t, sdktest.DryRunWiring(
		t.Context(),
		[]driver.Module{&viewsdk.Module{}, &fabricsdk.Module{}, &tokensdk.Module{}, libp2p.Module{}, module{}},
		sdktest.WithBool("token.enabled", true),
	))
}
