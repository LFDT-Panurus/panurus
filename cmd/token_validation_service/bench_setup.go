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

// NamedFactory registers a view factory under a name, for SetupNodeP2P. It is an alias, so that
// callers outside this module, which cannot import internal/fscbench, can name it.
type NamedFactory = fscbench.NamedFactory

// SetupNodeP2P starts a node with the websocket transport and registers factories.
func SetupNodeP2P(confPath string, factories ...NamedFactory) (*fscnode.Node, error) {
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
