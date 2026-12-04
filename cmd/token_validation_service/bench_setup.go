/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package bench

import (
	"context"

	"github.com/LFDT-Panurus/panurus/cmd/token_validation_service/internal/fscbench"
	fscnode "github.com/hyperledger-labs/fabric-smart-client/node"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk/dig"
	viewregistry "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view"
)

// GenerateConfigWS generates the node and client config with websocket transport.
func GenerateConfigWS(testdataDir string) error {
	return fscbench.GenerateConfig(testdataDir)
}

// SetupNodeP2P mirrors node.SetupNode and uses the default websocket transport.
func SetupNodeP2P(confPath string, factories ...fscbench.NamedFactory) (*fscnode.Node, error) {
	n := fscnode.NewFromConfPath(confPath)

	if err := n.InstallSDK(viewsdk.NewSDK(n)); err != nil {
		return nil, err
	}

	if err := n.Start(context.Background()); err != nil {
		return nil, err
	}

	reg := viewregistry.GetRegistry(n)
	for _, f := range factories {
		if err := reg.RegisterFactory(f.Name, f.Factory); err != nil {
			return nil, err
		}
	}

	return n, nil
}
