/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fungible

import (
	"context"
	"time"

	token3 "github.com/LFDT-Panurus/panurus/integration/token"
	"github.com/LFDT-Panurus/panurus/integration/token/fungible/views/ppsetup"
	"github.com/hyperledger-labs/fabric-smart-client/integration"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/common"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fabric"
	"github.com/onsi/gomega"
)

// TestUnsignedSetupFailsClosed verifies that FSC endorsers refuse an unsigned public-parameters
// setup proposal even after a restart (empty local store) while the Fabric peer hosting the
// token chaincode is unreachable.
func TestUnsignedSetupFailsClosed(network *integration.Infrastructure, selector *token3.ReplicaSelector) {
	issuer := selector.Get("issuer")
	auditor := selector.Get("auditor")
	alice := selector.Get("alice")
	endorserNames := []string{"endorser-1", "endorser-2", "endorser-3"}
	endorsers := []*token3.NodeReference{
		selector.Get("endorser-1"),
		selector.Get("endorser-2"),
		selector.Get("endorser-3"),
	}

	tms := GetTMSByNetworkName(network, "default")
	genuine := GetPublicParams(network, issuer)
	gomega.Expect(genuine).NotTo(gomega.BeEmpty(), "genuine public parameters must be loaded")

	attackerPP := PrepareUpdatedPublicParams(network, "newAuditor", "newIssuer", "default", false)
	gomega.Expect(attackerPP).NotTo(gomega.Equal(genuine), "attacker public parameters must differ from genuine ones")

	callUnsignedSetup := func(timeout time.Duration) error {
		_, err := network.Client(alice.ReplicaName()).CallView(
			context.Background(),
			"UnsignedSetupPublicParams",
			common.JSONMarshall(&ppsetup.UnsignedSetupPublicParams{
				Network:         tms.Network,
				Channel:         tms.Channel,
				Namespace:       tms.Namespace,
				PublicParamsRaw: attackerPP,
				Endorsers:       endorserNames,
				Timeout:         timeout,
			}),
		)

		return err
	}

	// 1. Control: with everything reachable, an unsigned setup from alice is refused because
	// the namespace already has a TMS and no current-issuer signature is attached.
	err := callUnsignedSetup(30 * time.Second)
	gomega.Expect(err).To(gomega.HaveOccurred(), "unsigned re-setup must be rejected when parameters are readable")
	gomega.Expect(err.Error()).To(gomega.ContainSubstring("missing public params signature for re-setup"))

	// 2. Restart endorsers with clean local state so they must fetch public parameters from the
	// ledger, then stop the peer hosting the token chaincode so the fetch fails.
	Restart(network, true, nil, endorsers...)
	network.StopPeer("Org1_peer_0")
	peerRestarted := false
	defer func() {
		if !peerRestarted {
			network.StartPeer("Org1_peer_0")
		}
	}()

	// Send the same unsigned setup while the peer is down. Endorsers must fail closed and refuse
	// endorsement, and we also verify the actual ledger/node state after the peer returns.
	err = callUnsignedSetup(30 * time.Second)
	gomega.Expect(err).To(gomega.HaveOccurred(), "unsigned setup must be refused by endorsers while peer is unreachable")

	// 3. Bring the peer back and verify the ledger and every node still hold the genuine public
	// parameters (never overwritten with attackerPP).
	network.StartPeer("Org1_peer_0")
	peerRestarted = true

	// StartPeer returns once the peer runs, not once gossip sees it again. Until then discovery
	// reports no endorser of its organization, and FSC caches that answer for discovery.ttl.
	fabricNet := fabric.Network(network.NWOCtx, tms.Network).Network
	fabricNet.VerifyMembership(fabricNet.PeersWithChannel(tms.Channel), tms.Channel)

	gomega.Consistently(func(g gomega.Gomega) {
		g.Expect(GetPublicParams(network, issuer)).To(gomega.Equal(genuine), "issuer must still hold genuine public parameters")
		g.Expect(GetPublicParams(network, alice)).To(gomega.Equal(genuine), "alice must still hold genuine public parameters")
	}, 15*time.Second, 3*time.Second).Should(gomega.Succeed())

	// 4. Confirm the genuine issuer still mints normally and the unsigned re-setup is still
	// refused once parameters are readable again.
	RegisterAuditor(network, auditor)
	IssueCash(network, "", "USD", 50, alice, auditor, false, issuer)
	CheckBalanceAndHolding(network, alice, "", "USD", 50, auditor)

	err = callUnsignedSetup(30 * time.Second)
	gomega.Expect(err).To(gomega.HaveOccurred(), "unsigned re-setup must still be rejected after peer recovery")
	gomega.Expect(err.Error()).To(gomega.ContainSubstring("missing public params signature for re-setup"))
}
