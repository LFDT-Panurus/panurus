/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

// Cross-implementation regression for GHSA-prr5-fq6p-qq7x. The real Initiator and three real Responders
// (2-of-3) endorse a public-parameters rotation. A non-issuer gets no endorsement. A current issuer's
// authorized rotation is endorsed, and its delta and signatures are pinned to a committed fixture that
// contracts/test/SetupRotation.t.sol applies to a TokenState clone. Regenerate with UPDATE_FIXTURES=1.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
)

const setupRotationFixturePath = "../contracts/test/setup_rotation_fixture.json"

type setupRotationFixture struct {
	Description       string   `json:"description"`
	VerifyingContract string   `json:"verifyingContract"`
	Endorsers         []string `json:"endorsers"`
	Threshold         int      `json:"threshold"`
	PP0               string   `json:"pp0"`
	Delta             struct {
		Anchor              string `json:"anchor"`
		TokenRequestHash    string `json:"tokenRequestHash"`
		PublicParamsHash    string `json:"publicParamsHash"`
		PublicParamsVersion uint64 `json:"publicParamsVersion"`
		SetupParameters     string `json:"setupParameters"`
	} `json:"delta"`
	Digest     string   `json:"digest"`
	Signatures []string `json:"signatures"`
}

// setupGate is three endorsers over a chain at PP0, whose only issuer is issuer. The new parameters
// name attacker as the issuer.
type setupGate struct {
	*setupFixture
	reg        *Registry
	responders map[string]*Responder
	addrs      []string
}

func newSetupGate(t *testing.T) *setupGate {
	t.Helper()
	f := newSetupFixture(t)
	f.chain.version = 0 // a fresh TokenState, as the forge suite deploys it
	auth, err := NewAuthorizer([]view.Identity{view.Identity(gateInitiator)})
	require.NoError(t, err)

	g := &setupGate{setupFixture: f, responders: map[string]*Responder{}}
	entries := []Endorser{}
	for k := 1; k <= 3; k++ {
		signer := newSigner(t, byte(k))
		id := view.Identity(nodeName(k))
		entries = append(entries, Endorser{Identity: id, Address: signer.Address()})
		g.addrs = append(g.addrs, signer.Address().Hex())
		factory := NewSetupDeltaFactory(f.validator, f.chain, gateDomain(t), func() (IssuerVerifierProvider, error) {
			return derivedVerifiers{}, nil
		})
		g.responders[id.UniqueID()] = NewResponder(
			fixedAuthorizer(auth),
			fixedAuthorizer(auth),
			func(token2.TMSID) (*DeltaFactory, error) { return nil, nil },
			func(token2.TMSID) (*SetupDeltaFactory, error) { return factory, nil },
			signer,
			func(token2.TMSID) (eip712.Domain, error) { return gateDomain(t), nil },
		)
	}
	g.reg, err = NewRegistry(entries)
	require.NoError(t, err)

	return g
}

func (g *setupGate) endorse(t *testing.T, auth *SetupAuthorization) (*Result, error) {
	t.Helper()
	initiator := NewInitiator(g.reg, gateThreshold, gateDomain(t), g.request(auth))
	boxed, err := initiator.Call(&gateContext{
		ctx: context.Background(), me: view.Identity(gateInitiator), responders: g.responders,
	})
	if err != nil {
		return nil, err
	}

	return boxed.(*Result), nil
}

func (g *setupGate) authorization(t *testing.T, key *ecdsaKey) *SetupAuthorization {
	t.Helper()

	return sign(t, key, gateDomain(t), 0, g.currentRaw, g.newRaw)
}

// TestSetupGateRefusesANonIssuerThroughTheInitiator is the advisory's attack through the real
// Initiator: no quorum forms, so there is no delta to submit.
func TestSetupGateRefusesANonIssuerThroughTheInitiator(t *testing.T) {
	g := newSetupGate(t)
	for name, auth := range map[string]*SetupAuthorization{
		"no authorization":        nil,
		"the attacker's own":      g.authorization(t, g.attacker),
		"a forged issuer's":       {Signer: g.issuer.id, Signature: []byte("forged")},
		"another parameters' one": sign(t, g.issuer, gateDomain(t), 0, g.currentRaw, []byte("other")),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := g.endorse(t, auth)
			require.Error(t, err)
			assert.Nil(t, res, "no signatures may be released")
		})
	}
}

// TestSetupGateFixtureMatchesAssembly pins the live quorum for an issuer-authorized rotation to the
// fixture the forge suite applies on-chain.
func TestSetupGateFixtureMatchesAssembly(t *testing.T) {
	g := newSetupGate(t)
	// The Initiator keeps the first threshold signatures to arrive. Silence the third endorser so
	// the quorum is always keys 1 and 2, and sort the signatures: arrival order is not deterministic.
	delete(g.responders, view.Identity(nodeName(gateThreshold+1)).UniqueID())
	res, err := g.endorse(t, g.authorization(t, g.issuer))
	require.NoError(t, err, "a current issuer's rotation must be endorsed")
	require.True(t, res.Delta.IsSetup)
	require.Len(t, res.Endorsements, gateThreshold)

	digest := eip712.Digest(gateDomain(t), res.Delta)
	h := func(b []byte) string { return "0x" + hex.EncodeToString(b) }
	var got setupRotationFixture
	got.Description = "GHSA-prr5-fq6p-qq7x: a rotation authorized by a current issuer, endorsed 2-of-3 by the Go " +
		"Initiator and Responders. Signatures are RFC 6979 deterministic (keys 1,2). Regenerate: UPDATE_FIXTURES=1."
	got.VerifyingContract = gateVerifyingContract
	got.Endorsers = g.addrs
	got.Threshold = gateThreshold
	got.PP0 = h(g.currentRaw)
	got.Delta.Anchor = h(res.Delta.Anchor[:])
	got.Delta.TokenRequestHash = h(res.Delta.TokenRequestHash[:])
	got.Delta.PublicParamsHash = h(res.Delta.PublicParamsHash[:])
	got.Delta.PublicParamsVersion = res.Delta.PublicParamsVersion
	got.Delta.SetupParameters = h(res.Delta.SetupParameters)
	got.Digest = h(digest[:])
	for _, sig := range res.Endorsements {
		got.Signatures = append(got.Signatures, h(sig))
	}
	sort.Strings(got.Signatures)

	if os.Getenv("UPDATE_FIXTURES") != "" {
		raw, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(setupRotationFixturePath, append(raw, '\n'), 0o600))
	}
	raw, err := os.ReadFile(setupRotationFixturePath)
	require.NoError(t, err)
	var want setupRotationFixture
	require.NoError(t, json.Unmarshal(raw, &want))
	assert.Equal(t, want, got, "the fixture is stale: run with UPDATE_FIXTURES=1")
}
