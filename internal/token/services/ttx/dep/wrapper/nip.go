/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/id"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/sig"
)

// NetworkIdentityProvider adapts the FSC identity provider and signature
// service to dep.NetworkIdentityProvider.
type NetworkIdentityProvider struct {
	ip         *id.Service
	sigService *sig.Service
}

// NewNetworkIdentityProvider returns a new NetworkIdentityProvider.
func NewNetworkIdentityProvider(ip *id.Service, sigService *sig.Service) *NetworkIdentityProvider {
	return &NetworkIdentityProvider{ip: ip, sigService: sigService}
}

// DefaultIdentity returns the node's default view identity.
func (n *NetworkIdentityProvider) DefaultIdentity() view.Identity {
	if n == nil || n.ip == nil {
		return nil
	}

	return n.ip.DefaultIdentity()
}

// GetSigner returns the signer bound to the given identity.
func (n *NetworkIdentityProvider) GetSigner(identity view.Identity) (view.Signer, error) {
	if n == nil || n.sigService == nil {
		return nil, errors.New("signature service cannot be nil")
	}

	return n.sigService.GetSigner(identity)
}
