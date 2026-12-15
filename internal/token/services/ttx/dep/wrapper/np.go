/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// NetworkProvider adapts *network.Provider to dep.NetworkProvider.
type NetworkProvider struct {
	np *network.Provider
}

// NewNetworkProvider returns a new NetworkProvider.
func NewNetworkProvider(np *network.Provider) *NetworkProvider {
	return &NetworkProvider{np: np}
}

// GetNetwork returns the dep.Network instance for the given network and channel.
func (n *NetworkProvider) GetNetwork(network string, channel string) (dep.Network, error) {
	if n == nil || n.np == nil {
		return nil, errors.New("network provider cannot be nil")
	}
	nw, err := n.np.GetNetwork(network, channel)
	if err != nil {
		return nil, err
	}
	if nw == nil {
		return nil, errors.Errorf("nil network for [%s,%s]", network, channel)
	}

	return nw, nil
}
