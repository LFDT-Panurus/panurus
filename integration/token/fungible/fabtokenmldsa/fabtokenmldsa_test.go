/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabtokenmldsa

import (
	integration2 "github.com/LFDT-Panurus/panurus/integration"
	gfabtokenv1 "github.com/LFDT-Panurus/panurus/integration/nwo/token/generators/crypto/fabtokenv1"
	token2 "github.com/LFDT-Panurus/panurus/integration/token"
	"github.com/LFDT-Panurus/panurus/integration/token/common"
	"github.com/LFDT-Panurus/panurus/integration/token/common/sdk/ffabtoken"
	"github.com/LFDT-Panurus/panurus/integration/token/fungible"
	"github.com/LFDT-Panurus/panurus/integration/token/fungible/topology"
	nodepkg "github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	. "github.com/onsi/ginkgo/v2"
)

// The issuers, the auditor and the owners of this suite use x509 certificates with ML-DSA keys:
// an ML-DSA-65 CA signs leaves that use ML-DSA-44, ML-DSA-65 and ML-DSA-87 in turn.
var _ = Describe("EndToEnd", func() {
	t := integration2.WebSocketNoReplication
	Describe("Fungible (ML-DSA)", Ordered, t.Label, func() {
		ts, selector := newTestSuite("alice", "bob", "charlie")
		token2.ShareNetwork(ts)
		It("succeeded", Label("T1"), func() { fungible.TestAll(ts.II, "auditor", nil, true, selector) })
	})
})

func newTestSuite(names ...string) (*token2.TestSuite, *token2.ReplicaSelector) {
	opts, selector := token2.NewReplicationOptions(integration2.WebSocketNoReplication.ReplicationFactor, names...)
	ts := token2.NewTestSuite(StartPort, topology.Topology(
		common.Opts{
			Backend:         "fabric",
			CommType:        integration2.WebSocketNoReplication.CommType,
			DefaultTMSOpts:  common.TMSOpts{TokenSDKDriver: gfabtokenv1.DriverIdentifier, Aries: true, MLDSA: true},
			SDKs:            []nodepkg.SDK{&ffabtoken.SDK{}},
			ReplicationOpts: opts,
			WebEnabled:      true,
			FSCLogSpec:      "info",
		},
	))

	return ts, selector
}
