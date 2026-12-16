/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"slices"

	"github.com/LFDT-Panurus/panurus/integration/nwo/token/generators/crypto/fabtokenv1"
	"github.com/LFDT-Panurus/panurus/integration/nwo/token/generators/crypto/zkatdlognoghv1"
	"github.com/LFDT-Panurus/panurus/integration/nwo/token/topology"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fsc"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fsc/node"
	nodepkg "github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	"github.com/onsi/gomega"
)

const (
	TopologyName = "token"
)

var (
	Drivers = []string{zkatdlognoghv1.DriverIdentifier, fabtokenv1.DriverIdentifier}
)

type BackedTopology interface {
	Name() string
}

type Topology struct {
	TopologyName string `yaml:"name,omitempty"`
	TopologyType string `yaml:"type,omitempty"`

	TokenSelector string
	TMSs          []*topology.TMS

	// ValidationLimits, when set, is written to every node as token.validation.limits. Fields left
	// at zero keep the default. The limits are consensus-relevant: every validating node gets the same.
	ValidationLimits *utils.ResourceLimits `yaml:"-"`

	// TokenPlatformNodes lists FSC nodes that should have the token platform
	// enabled independently of any TMS. Populated via EnableTokenPlatform.
	TokenPlatformNodes []*node.Node `yaml:"-"`
}

func NewTopology() *Topology {
	return &Topology{
		TopologyName:  TopologyName,
		TopologyType:  TopologyName,
		TokenSelector: "",
		TMSs:          []*topology.TMS{},
	}
}

func (t *Topology) Name() string {
	return t.TopologyName
}

func (t *Topology) Type() string {
	return t.TopologyType
}

func (t *Topology) DefaultChannel() string {
	return ""
}

func (t *Topology) AddTMS(fscNodes []*node.Node, backend BackedTopology, channel string, driver string) *topology.TMS {
	found := slices.Contains(Drivers, driver)
	if !found {
		gomega.Expect(found).To(gomega.BeTrue(), "Driver [%s] not recognized", driver)
	}

	var nodes []*node.Node
	nodes = append(nodes, fscNodes...)
	tms := &topology.TMS{
		BackendTopology: backend,
		Network:         backend.Name(),
		Channel:         channel,
		Namespace:       ttx.TokenNamespace,
		Driver:          driver,
		Certifiers:      []string{},
		BackendParams:   map[string]any{},
		TokenTopology:   t,
		FSCNodes:        nodes,
	}
	t.TMSs = append(t.TMSs, tms)

	return tms
}

func (t *Topology) SetSDK(fscTopology *fsc.Topology, sdk nodepkg.SDK) {
	for _, node := range fscTopology.Nodes {
		node.AddSDK(sdk)
	}
}

// EnableTokenPlatform marks every FSC node in the given topology as
// token-platform-enabled (token.enabled: true in core.yaml) without
// requiring any TMS to be defined. This is useful to bring up nodes that
// will have a TMS registered dynamically at runtime. It only affects
// configuration generation; attaching the token SDK to the nodes is the
// caller's responsibility (see SetSDK).
func (t *Topology) EnableTokenPlatform(fscTopology *fsc.Topology) {
	t.TokenPlatformNodes = append(t.TokenPlatformNodes, fscTopology.ListNodes()...)
}

func (t *Topology) GetTMSs() []*topology.TMS {
	return t.TMSs
}
