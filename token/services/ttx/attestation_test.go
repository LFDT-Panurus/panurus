/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testScope = attestationScope{Tag: tagRequestReply, SignerNode: view.Identity("signer"), VerifierNode: view.Identity("verifier")}

func TestBuildAttestationMessage_RoundTrip(t *testing.T) {
	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}
	msg, err := buildAttestationMessage(testScope, tmsID, []byte("wallet"), token.Identity("alice"), true, "(or A B)", []byte("nonce"), "session-1", "context-1")
	require.NoError(t, err)
	require.NotEmpty(t, msg)

	var decoded recipientAttestation
	rest, err := asn1.Unmarshal(msg, &decoded)
	require.NoError(t, err)
	assert.Empty(t, rest, "DER message must not have trailing bytes")

	assert.Equal(t, string(tagRequestReply), decoded.Tag)
	assert.Equal(t, []byte("signer"), decoded.SignerNode)
	assert.Equal(t, []byte("verifier"), decoded.VerifierNode)
	assert.Equal(t, "net", decoded.Network)
	assert.Equal(t, "ch", decoded.Channel)
	assert.Equal(t, "ns", decoded.Namespace)
	assert.Equal(t, []byte("wallet"), decoded.WalletID)
	assert.Equal(t, []byte("alice"), decoded.Identity)
	assert.True(t, decoded.MultiSig)
	assert.Equal(t, "(or A B)", decoded.Policy)
	assert.Equal(t, []byte("nonce"), decoded.Nonce)
	assert.Equal(t, "session-1", decoded.SessionID)
	assert.Equal(t, "context-1", decoded.ContextID)
}

func TestBuildAttestationMessage_Deterministic(t *testing.T) {
	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}
	a, err := buildAttestationMessage(testScope, tmsID, []byte("w"), token.Identity("id"), false, "", []byte("n"), "s", "c")
	require.NoError(t, err)
	b, err := buildAttestationMessage(testScope, tmsID, []byte("w"), token.Identity("id"), false, "", []byte("n"), "s", "c")
	require.NoError(t, err)
	// Signer and verifier run on different nodes; identical inputs must yield
	// identical signing bytes or verification would never succeed.
	assert.Equal(t, a, b, "same inputs must produce identical signing bytes")
}

// TestBuildAttestationMessage_FieldBoundary is the regression for the
// extension/field-boundary attack. A flat concatenation collides when bytes are
// shifted across an adjacent field boundary ("AB"||"CD" == "ABC"||"D"); the
// ASN.1/DER encoding keeps each field length-delimited, so the messages differ.
func TestBuildAttestationMessage_FieldBoundary(t *testing.T) {
	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}

	// walletID / identity boundary
	a, err := buildAttestationMessage(testScope, tmsID, []byte("AB"), token.Identity("CD"), false, "", []byte("n"), "s", "c")
	require.NoError(t, err)
	b, err := buildAttestationMessage(testScope, tmsID, []byte("ABC"), token.Identity("D"), false, "", []byte("n"), "s", "c")
	require.NoError(t, err)
	assert.NotEqual(t, a, b, "shifting bytes across the walletID/identity boundary must change the message")

	// identity / nonce boundary
	c, err := buildAttestationMessage(testScope, tmsID, []byte("w"), token.Identity("XY"), false, "", []byte("Z"), "s", "ctx")
	require.NoError(t, err)
	d, err := buildAttestationMessage(testScope, tmsID, []byte("w"), token.Identity("X"), false, "", []byte("YZ"), "s", "ctx")
	require.NoError(t, err)
	assert.NotEqual(t, c, d, "shifting bytes across the identity/nonce boundary must change the message")
}

type attestationArgs struct {
	scope     attestationScope
	tmsID     token.TMSID
	walletID  []byte
	identity  view.Identity
	multiSig  bool
	policy    string
	nonce     []byte
	sessionID string
	contextID string
}

func (a attestationArgs) build(t *testing.T) []byte {
	t.Helper()
	msg, err := buildAttestationMessage(a.scope, a.tmsID, a.walletID, token.Identity(a.identity), a.multiSig, a.policy, a.nonce, a.sessionID, a.contextID)
	require.NoError(t, err)

	return msg
}

// TestBuildAttestationMessage_BindsEveryField verifies the signed bytes change
// when any single bound field changes, so a captured signature cannot be
// replayed against a different request, session, or context.
func TestBuildAttestationMessage_BindsEveryField(t *testing.T) {
	base := attestationArgs{
		scope:     testScope,
		tmsID:     token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"},
		walletID:  []byte("wallet"),
		identity:  view.Identity("alice"),
		multiSig:  false,
		policy:    "pol",
		nonce:     []byte("nonce"),
		sessionID: "sess",
		contextID: "ctx",
	}
	baseline := base.build(t)

	tweaks := []struct {
		name  string
		apply func(a *attestationArgs)
	}{
		{"tag", func(a *attestationArgs) { a.scope.Tag = tagExchangeReply }},
		{"signerNode", func(a *attestationArgs) { a.scope.SignerNode = view.Identity("other") }},
		{"verifierNode", func(a *attestationArgs) { a.scope.VerifierNode = view.Identity("other") }},
		{"network", func(a *attestationArgs) { a.tmsID.Network = "other" }},
		{"channel", func(a *attestationArgs) { a.tmsID.Channel = "other" }},
		{"namespace", func(a *attestationArgs) { a.tmsID.Namespace = "other" }},
		{"walletID", func(a *attestationArgs) { a.walletID = []byte("other") }},
		{"identity", func(a *attestationArgs) { a.identity = view.Identity("other") }},
		{"multiSig", func(a *attestationArgs) { a.multiSig = true }},
		{"policy", func(a *attestationArgs) { a.policy = "other" }},
		{"nonce", func(a *attestationArgs) { a.nonce = []byte("other") }},
		{"sessionID", func(a *attestationArgs) { a.sessionID = "other" }},
		{"contextID", func(a *attestationArgs) { a.contextID = "other" }},
	}
	for _, tw := range tweaks {
		t.Run(tw.name, func(t *testing.T) {
			a := base
			tw.apply(&a)
			assert.NotEqualf(t, baseline, a.build(t), "changing %s must change the signing bytes", tw.name)
		})
	}
}

// TestBuildAttestationMessage_DirectionAndProtocol shows a recipient request
// attestation and a withdrawal attestation over the same fields differ, and
// that swapping signer and verifier changes the bytes.
func TestBuildAttestationMessage_DirectionAndProtocol(t *testing.T) {
	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}
	a, b := view.Identity("a"), view.Identity("b")
	build := func(scope attestationScope) []byte {
		msg, err := buildAttestationMessage(scope, tmsID, nil, token.Identity("id"), false, "", []byte("n"), "s", "c")
		require.NoError(t, err)

		return msg
	}

	reply := build(attestationScope{Tag: tagRequestReply, SignerNode: a, VerifierNode: b})
	assert.NotEqual(t, reply, build(attestationScope{Tag: tagWithdrawal, SignerNode: a, VerifierNode: b}), "cross-protocol withdrawal")
	assert.NotEqual(t, reply, build(attestationScope{Tag: tagUpgrade, SignerNode: a, VerifierNode: b}), "cross-protocol upgrade")
	assert.NotEqual(t,
		build(attestationScope{Tag: tagWithdrawal, SignerNode: a, VerifierNode: b}),
		build(attestationScope{Tag: tagUpgrade, SignerNode: a, VerifierNode: b}), "withdrawal vs upgrade")
	assert.NotEqual(t, reply, build(attestationScope{Tag: tagRequestReply, SignerNode: b, VerifierNode: a}), "swapped nodes")
	assert.NotEqual(t,
		build(attestationScope{Tag: tagExchangeRequest, SignerNode: a, VerifierNode: b}),
		build(attestationScope{Tag: tagExchangeReply, SignerNode: a, VerifierNode: b}), "exchange direction")
}

func TestBuildAttestationMessage_RejectsIncompleteScope(t *testing.T) {
	tmsID := token.TMSID{Network: "net"}
	full := testScope
	for name, scope := range map[string]attestationScope{
		"no tag":      {SignerNode: full.SignerNode, VerifierNode: full.VerifierNode},
		"no signer":   {Tag: full.Tag, VerifierNode: full.VerifierNode},
		"no verifier": {Tag: full.Tag, SignerNode: full.SignerNode},
	} {
		_, err := buildAttestationMessage(scope, tmsID, nil, token.Identity("id"), false, "", []byte("n"), "s", "c")
		require.Error(t, err, name)
	}
	_, err := buildAttestationMessage(full, tmsID, nil, token.Identity("id"), false, "", []byte("n"), "", "c")
	require.Error(t, err, "no session")
	_, err = buildAttestationMessage(full, tmsID, nil, nil, false, "", []byte("n"), "s", "c")
	require.Error(t, err, "no identity")
	_, err = buildAttestationMessage(full, tmsID, nil, token.Identity("id"), false, "", nil, "s", "c")
	require.Error(t, err, "no nonce")
}

func TestBuildAttestationMessage_CanonicalizesPEMNodeIdentities(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1)}, &x509.Certificate{SerialNumber: big.NewInt(1)}, &key.PublicKey, key)
	require.NoError(t, err)

	bare := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	withHeaders := pem.EncodeToMemory(&pem.Block{
		Type:    "CERTIFICATE",
		Headers: map[string]string{"Comment": "extra"},
		Bytes:   der,
	})
	wrapped := append([]byte("\n# leading comment\n"), withHeaders...)
	wrapped = append(wrapped, []byte("\ntrailing text\n")...)
	require.NotEqual(t, bare, wrapped)

	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}
	a, err := buildAttestationMessage(
		attestationScope{Tag: tagRequestReply, SignerNode: view.Identity(bare), VerifierNode: view.Identity(bare)},
		tmsID, nil, token.Identity("id"), false, "", []byte("n"), "s", "c",
	)
	require.NoError(t, err)
	b, err := buildAttestationMessage(
		attestationScope{Tag: tagRequestReply, SignerNode: view.Identity(wrapped), VerifierNode: view.Identity(wrapped)},
		tmsID, nil, token.Identity("id"), false, "", []byte("n"), "s", "c",
	)
	require.NoError(t, err)
	assert.Equal(t, a, b, "differently formatted PEM encodings of the same node certificate must produce identical signing bytes")
}
