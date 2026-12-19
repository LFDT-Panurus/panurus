/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement"
	"github.com/hyperledger-labs/fabric-smart-client/platform/chaguar"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetACLProvider checks that only a Chaguar network gets the channel's ACL checker. FSC
// canonicalizes the configured driver name, so a network configured as "fabricx" reports
// chaguar.DriverName here.
func TestGetACLProvider(t *testing.T) {
	for _, tc := range []struct {
		driver  string
		checker bool
	}{
		{driver: chaguar.DriverName, checker: true},
		{driver: fabric.DriverName, checker: false},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			p := endorsement.NewChannelProvider(fabric.NewNetworkServiceProvider(&fakeFNSProvider{driver: tc.driver}, nil))

			acl, err := p.GetACLProvider("net", "ch")
			require.NoError(t, err)
			_, isChecker := acl.(*fabric.ACLChecker)
			assert.Equal(t, tc.checker, isChecker)
		})
	}
}

// fakeFNSProvider serves one network whose configuration reports driver.
type fakeFNSProvider struct {
	fdriver.FabricNetworkServiceProvider
	driver string
}

//nolint:ireturn // implements the FSC driver interface; it fixes the return type
func (p *fakeFNSProvider) FabricNetworkService(string) (fdriver.FabricNetworkService, error) {
	return &fakeFNS{driver: p.driver}, nil
}

type fakeFNS struct {
	fdriver.FabricNetworkService
	driver string
}

func (*fakeFNS) Name() string { return "net" }

//nolint:ireturn // implements the FSC driver interface; it fixes the return type
func (n *fakeFNS) ConfigService() fdriver.ConfigService { return &fakeConfig{driver: n.driver} }

//nolint:ireturn // implements the FSC driver interface; it fixes the return type
func (*fakeFNS) Channel(string) (fdriver.Channel, error) { return &fakeChannel{}, nil }

type fakeConfig struct {
	fdriver.ConfigService
	driver string
}

func (c *fakeConfig) DriverName() string { return c.driver }

type fakeChannel struct{ fdriver.Channel }

func (*fakeChannel) Name() string                 { return "ch" }
func (*fakeChannel) Committer() fdriver.Committer { return nil }

//nolint:ireturn // implements the FSC driver interface; it fixes the return type
func (*fakeChannel) ChannelMembership() fdriver.ChannelMembership { return nil }
