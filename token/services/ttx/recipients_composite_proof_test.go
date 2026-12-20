/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"

	driver_mock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The composite fixture: the initiator (a_caller) holds alice itself, the responder (me_node)
// holds bob, and carol-node holds carol.
var (
	compositeTMSID     = token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}
	compositeContextID = "ctx"
	initiatorNode      = view.Identity("a_caller")
	responderNode      = view.Identity("me_node")
	carolNode          = view.Identity("carol-node")
	malloryNode        = view.Identity("mallory-node")
	alice              = token.Identity("alice")
	bob                = token.Identity("bob")
	carol              = token.Identity("carol")
)

// keySign is the signature of identity's key over message, as keyVerifier checks it.
func keySign(identity token.Identity, message []byte) []byte {
	h := sha256.New()
	h.Write(identity)
	h.Write([]byte{0})
	h.Write(message)

	return h.Sum(nil)
}

// keyVerifier accepts only signatures keySign made with its identity.
type keyVerifier struct{ identity token.Identity }

func (v *keyVerifier) Verify(message, sigma []byte) error {
	if !bytes.Equal(sigma, keySign(v.identity, message)) {
		return errors.New("invalid signature")
	}

	return nil
}

type compositeCase struct {
	multiSig bool
	policy   string
}

var (
	multisigCase = compositeCase{multiSig: true}
	policyCase   = compositeCase{policy: "$0 AND $1 AND $2"}
)

// remoteProof is the request-reply attestation identity's key signs at signer for the initiator.
func (c compositeCase) remoteProof(t *testing.T, identity token.Identity, signer view.Identity) ttx.SlotProof {
	t.Helper()
	p := ttx.SlotProof{WalletID: []byte("w-" + string(identity)), Nonce: []byte("nonce-" + string(identity)), SessionID: "s-" + string(identity)}
	msg, err := ttx.BuildAttestationMessage(ttx.RequestReplyAttestationScope(signer, initiatorNode), compositeTMSID, p.WalletID, identity, c.multiSig, c.policy, p.Nonce, p.SessionID, compositeContextID)
	require.NoError(t, err)
	p.Signature = keySign(identity, msg)

	return p
}

// localProof is the proof the initiator signs for a slot it holds itself.
func (c compositeCase) localProof(t *testing.T, identity token.Identity, node view.Identity) ttx.SlotProof {
	t.Helper()
	p := ttx.SlotProof{Local: true, WalletID: []byte("w-" + string(identity)), Nonce: []byte("nonce-" + string(identity))}
	msg, err := ttx.BuildAttestationMessage(ttx.CompositeLocalAttestationScope(node, node), compositeTMSID, p.WalletID, identity, c.multiSig, c.policy, p.Nonce, "composite-local", compositeContextID)
	require.NoError(t, err)
	p.Signature = keySign(identity, msg)

	return p
}

// honest returns the follow-up an honest initiator sends to the responder.
func (c compositeCase) honest(t *testing.T) ([]view.Identity, []ttx.SlotProof) {
	t.Helper()

	return []view.Identity{initiatorNode, responderNode, carolNode},
		[]ttx.SlotProof{c.localProof(t, alice, initiatorNode), {}, c.remoteProof(t, carol, carolNode)}
}

// followUp is the composite follow-up message for nodes and proofs, with the composite over alice, bob, carol.
func (c compositeCase) followUp(t *testing.T, nodes []view.Identity, proofs []ttx.SlotProof) *view.Message {
	t.Helper()
	recipients := []token.Identity{alice, bob, carol}
	audit := [][]byte{[]byte("a"), []byte("b"), []byte("c")}
	if c.policy != "" {
		id, err := boolpolicy.WrapPolicyIdentity(c.policy, recipients...)
		require.NoError(t, err)
		ai, err := boolpolicy.WrapAuditInfo(audit)
		require.NoError(t, err)

		return withdrawalEnvelope(t, ttx.TypePolicyRecipientData, &ttx.PolicyRecipientData{
			RecipientData: &ttx.RecipientData{Identity: id, AuditInfo: ai},
			Nodes:         nodes, Recipients: recipients, Policy: c.policy, Proofs: proofs,
		})
	}
	id, err := multisig.WrapIdentities(recipients...)
	require.NoError(t, err)
	ai, err := multisig.WrapAuditInfo(audit)
	require.NoError(t, err)

	return withdrawalEnvelope(t, ttx.TypeMultisigRecipientData, &ttx.MultisigRecipientData{
		RecipientData: &ttx.RecipientData{Identity: id, AuditInfo: ai},
		Nodes:         nodes, Recipients: recipients, Proofs: proofs,
	})
}

// respond runs the responder (bob) on a composite request followed by followUp,
// and returns the bindings it proved: recipient identity -> node.
func (c compositeCase) respond(t *testing.T, followUp *view.Message) (map[string]view.Identity, *driver_mock.WalletService, error) {
	t.Helper()

	// the endpoints bob knows; mallory-node is not one of them
	return c.respondKnowing(t, followUp, initiatorNode, carolNode)
}

// respondKnowing is respond with known as the endpoints bob knows.
func (c compositeCase) respondKnowing(t *testing.T, followUp *view.Message, known ...view.Identity) (map[string]view.Identity, *driver_mock.WalletService, error) {
	t.Helper()

	return c.respondWith(t, followUp, nil, known...)
}

// respondWith is respondKnowing with an optional IdentityProvider (e.g. for additional local slots).
func (c compositeCase) respondWith(t *testing.T, followUp *view.Message, ip driver.IdentityProvider, known ...view.Identity) (map[string]view.Identity, *driver_mock.WalletService, error) {
	t.Helper()
	signer := &driver_mock.Signer{}
	signer.SignReturns([]byte("bob-sig"), nil)
	wallet := &driver_mock.OwnerWallet{}
	wallet.GetRecipientDataReturns(&driver.RecipientData{Identity: bob, AuditInfo: []byte("b")}, nil)
	wallet.GetSignerReturns(signer, nil)
	ws := &driver_mock.WalletService{}
	ws.OwnerWalletReturns(wallet, nil)
	des := &driver_mock.Deserializer{}
	des.GetOwnerVerifierStub = func(_ context.Context, id driver.Identity) (driver.Verifier, error) {
		return &keyVerifier{identity: id}, nil
	}
	store := &ttx.FakeBindingStore{}

	ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{
		WalletService: ws, Deserializer: des, IdentityProvider: ip, BindingStore: store, KnownNodes: known,
	})
	ctx.IDReturns(compositeContextID)
	ch := make(chan *view.Message, 2)
	ch <- withdrawalEnvelope(t, ttx.TypeRecipientRequest, &ttx.RecipientRequest{
		TMSID: compositeTMSID, WalletID: []byte("w-bob"), MultiSig: c.multiSig, Policy: c.policy, Nonce: []byte("nonce-bob"),
	})
	ch <- followUp
	session.ReceiveReturns(ch)

	_, err := (&ttx.RespondRequestRecipientIdentityView{}).Call(ctx)

	proven := map[string]view.Identity{}
	for i := range store.ReplaceBindingCallCount() {
		_, node, id := store.ReplaceBindingArgsForCall(i)
		proven[string(id)] = node
	}
	// no component is bound without proof
	for i := range store.PutBindingsCallCount() {
		_, _, ids := store.PutBindingsArgsForCall(i)
		for _, id := range ids {
			assert.NotContains(t, []string{string(alice), string(carol)}, string(id), "unproven bind of a component")
		}
	}

	return proven, ws, err
}

var compositeCases = map[string]compositeCase{"multisig": multisigCase, "policy": policyCase}

// An honest follow-up binds every co-owner's identity to the node that proved it.
func TestCompositeFollowUp_BindsProvenSlots(t *testing.T) {
	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			nodes, proofs := c.honest(t)

			proven, _, err := c.respond(t, c.followUp(t, nodes, proofs))

			require.NoError(t, err)
			assert.Equal(t, map[string]view.Identity{
				string(alice): initiatorNode,
				string(carol): carolNode,
			}, proven)
		})
	}
}

// Issue #2646: the initiator cannot bind another party's identity to a node of its choice.
func TestCompositeFollowUp_RejectsUnprovenNode(t *testing.T) {
	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			cases := map[string]func(nodes []view.Identity, proofs []ttx.SlotProof){
				// carol's real attestation names carol-node, not mallory-node
				"remote slot moved to another node": func(nodes []view.Identity, _ []ttx.SlotProof) { nodes[2] = malloryNode },
				// the initiator signs for itself only; it cannot place a local slot at another node
				"local slot moved to another node": func(nodes []view.Identity, _ []ttx.SlotProof) { nodes[0] = malloryNode },
				// even if the initiator re-signs a local proof naming another known node, the co-owner rejects it
				"local slot re-signed for another node": func(nodes []view.Identity, proofs []ttx.SlotProof) {
					nodes[0] = carolNode
					p := proofs[0]
					msg, err := ttx.BuildAttestationMessage(ttx.CompositeLocalAttestationScope(carolNode, initiatorNode), compositeTMSID, p.WalletID, alice, c.multiSig, c.policy, p.Nonce, "composite-local", compositeContextID)
					require.NoError(t, err)
					proofs[0].Signature = keySign(alice, msg)
				},
				// the initiator does not hold carol's key, so it cannot claim carol as a local slot
				"remote slot claimed as local": func(nodes []view.Identity, proofs []ttx.SlotProof) {
					nodes[2] = initiatorNode
					proofs[2].Local = true
				},
				// a valid proof from an earlier view context cannot be replayed into this context
				"replayed from another context": func(_ []view.Identity, proofs []ttx.SlotProof) {
					p := proofs[2]
					msg, err := ttx.BuildAttestationMessage(ttx.RequestReplyAttestationScope(carolNode, initiatorNode), compositeTMSID, p.WalletID, carol, c.multiSig, c.policy, p.Nonce, p.SessionID, "other-ctx")
					require.NoError(t, err)
					proofs[2].Signature = keySign(carol, msg)
				},
				// a local proof must be signed over the fixed composite-local session id
				"local proof signed with wrong session id": func(_ []view.Identity, proofs []ttx.SlotProof) {
					p := proofs[0]
					p.SessionID = "custom-session"
					msg, err := ttx.BuildAttestationMessage(ttx.CompositeLocalAttestationScope(initiatorNode, initiatorNode), compositeTMSID, p.WalletID, alice, c.multiSig, c.policy, p.Nonce, p.SessionID, compositeContextID)
					require.NoError(t, err)
					p.Signature = keySign(alice, msg)
					proofs[0] = p
				},
				"forged signature": func(_ []view.Identity, proofs []ttx.SlotProof) { proofs[2].Signature = []byte("forged") },
				"replayed nonce":   func(_ []view.Identity, proofs []ttx.SlotProof) { proofs[2].Nonce = []byte("other") },
				"proof of another slot": func(_ []view.Identity, proofs []ttx.SlotProof) {
					proofs[2] = proofs[0]
				},
			}
			for name, mutate := range cases {
				t.Run(name, func(t *testing.T) {
					nodes, proofs := c.honest(t)
					mutate(nodes, proofs)

					proven, ws, err := c.respond(t, c.followUp(t, nodes, proofs))

					require.Error(t, err)
					assert.Contains(t, err.Error(), "proof of slot")
					assert.Empty(t, proven, "must not bind")
					assert.Equal(t, 0, ws.RegisterRecipientIdentityCallCount(), "must not register before the proofs verify")
				})
			}
		})
	}
}

// A proven slot is bound only to a node the co-owner knows as an endpoint.
func TestCompositeFollowUp_RejectsProvenSlotAtUnknownNode(t *testing.T) {
	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			nodes, proofs := c.honest(t)

			proven, ws, err := c.respondKnowing(t, c.followUp(t, nodes, proofs), initiatorNode)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "is not a known endpoint")
			assert.NotContains(t, proven, string(carol), "must not bind carol to an unknown node")
			assert.Equal(t, 0, ws.RegisterRecipientIdentityCallCount(), "must not register before nodes resolve")
		})
	}
}

// A slot without a signature (its key is in a remote wallet) is not bound, and the rest still is.
func TestCompositeFollowUp_SkipsSlotWithoutSignature(t *testing.T) {
	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			nodes, proofs := c.honest(t)
			nodes[2] = malloryNode
			proofs[2].Signature = nil

			proven, _, err := c.respond(t, c.followUp(t, nodes, proofs))

			require.NoError(t, err)
			assert.Equal(t, map[string]view.Identity{string(alice): initiatorNode}, proven)
		})
	}
}

// Two slots held by different wallets on the same responder node succeed: the other local
// slot is skipped instead of rejected or re-bound.
func TestCompositeFollowUp_TwoSlotsOnSameResponderNode(t *testing.T) {
	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			nodes := []view.Identity{initiatorNode, responderNode, responderNode}
			proofs := []ttx.SlotProof{
				c.localProof(t, alice, initiatorNode),
				{},
				c.remoteProof(t, carol, responderNode),
			}
			ip := &driver_mock.IdentityProvider{}
			ip.IsMeStub = func(_ context.Context, id driver.Identity) (bool, error) {
				return id.Equal(carol), nil
			}

			proven, _, err := c.respondWith(t, c.followUp(t, nodes, proofs), ip, initiatorNode, responderNode)

			require.NoError(t, err)
			assert.Equal(t, map[string]view.Identity{string(alice): initiatorNode}, proven)
		})
	}
}

// A foreign key (not local to the responder) whose proof names the responder's own node is rejected.
func TestCompositeFollowUp_RejectsForeignKeyClaimingLocalNode(t *testing.T) {
	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			nodes := []view.Identity{initiatorNode, responderNode, responderNode}
			proofs := []ttx.SlotProof{
				c.localProof(t, alice, initiatorNode),
				{},
				c.remoteProof(t, carol, responderNode),
			}

			proven, ws, err := c.respondKnowing(t, c.followUp(t, nodes, proofs), initiatorNode, responderNode)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "resolves to local node")
			assert.Empty(t, proven)
			assert.Equal(t, 0, ws.RegisterRecipientIdentityCallCount())
		})
	}
}

// An initiator that sends no proofs (an older version) is rejected.
func TestCompositeFollowUp_RejectsMissingProofs(t *testing.T) {
	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			nodes, _ := c.honest(t)

			proven, ws, err := c.respond(t, c.followUp(t, nodes, nil))

			require.Error(t, err)
			assert.Contains(t, err.Error(), "recipient/proof count mismatch")
			assert.Empty(t, proven)
			assert.Equal(t, 0, ws.RegisterRecipientIdentityCallCount())
		})
	}
}

// The proofs an initiator sends verify at a co-owner: the initiator (me_node) holds alice itself,
// and asks the node behind "issuer" (issuer_node) twice, which answers with bob, then carol.
func TestCompositeInitiator_ProofsVerifyAtCoOwner(t *testing.T) {
	initiator := view.Identity("me_node")
	coOwner := view.Identity("issuer_node")

	for name, c := range compositeCases {
		t.Run(name, func(t *testing.T) {
			aliceWallet := &driver_mock.OwnerWallet{}
			aliceWallet.GetRecipientIdentityReturns(alice, nil)
			aliceSigner := &driver_mock.Signer{}
			aliceSigner.SignStub = func(message []byte) ([]byte, error) { return keySign(alice, message), nil }
			aliceWallet.GetSignerReturns(aliceSigner, nil)
			ws := &driver_mock.WalletService{}
			ws.OwnerWalletStub = func(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
				if v, ok := id.(view.Identity); ok && string(v) == "alice-wallet" {
					return aliceWallet, nil
				}

				return nil, errors.New("not found")
			}
			des := &driver_mock.Deserializer{}
			des.GetOwnerVerifierStub = func(_ context.Context, id driver.Identity) (driver.Verifier, error) {
				return &keyVerifier{identity: id}, nil
			}
			ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws, Deserializer: des})
			ctx.IDReturns(compositeContextID)

			// the co-owner node answers each recipient request with the next identity, signed for the initiator
			replies := make(chan *view.Message, 4)
			session.ReceiveReturns(replies)
			answers := []token.Identity{bob, carol}
			var requests []*ttx.RecipientRequest
			var followUpNodes [][]view.Identity
			var followUpRecipients [][]token.Identity
			var followUpProofs [][]ttx.SlotProof
			session.SendStub = func(_ context.Context, raw []byte) error {
				if env, err := jsession.UnwrapEnvelope(raw, ttx.TypeRecipientRequest); err == nil {
					req := &ttx.RecipientRequest{}
					require.NoError(t, json.Unmarshal(env.Body, req))
					requests = append(requests, req)
					id := answers[len(requests)-1]
					msg, err := ttx.BuildAttestationMessage(ttx.RequestReplyAttestationScope(coOwner, initiator), req.TMSID, req.WalletID, id, req.MultiSig, req.Policy, req.Nonce, "a_session", ctx.ID())
					require.NoError(t, err)
					replies <- withdrawalEnvelope(t, ttx.TypeRecipientResponse, &ttx.RecipientResponse{
						RecipientData: &ttx.RecipientData{Identity: id},
						Signature:     keySign(id, msg),
					})

					return nil
				}
				if c.policy != "" {
					env, err := jsession.UnwrapEnvelope(raw, ttx.TypePolicyRecipientData)
					require.NoError(t, err)
					prd := &ttx.PolicyRecipientData{}
					require.NoError(t, json.Unmarshal(env.Body, prd))
					followUpNodes = append(followUpNodes, prd.Nodes)
					followUpRecipients = append(followUpRecipients, prd.Recipients)
					followUpProofs = append(followUpProofs, prd.Proofs)

					return nil
				}
				env, err := jsession.UnwrapEnvelope(raw, ttx.TypeMultisigRecipientData)
				require.NoError(t, err)
				mrd := &ttx.MultisigRecipientData{}
				require.NoError(t, json.Unmarshal(env.Body, mrd))
				followUpNodes = append(followUpNodes, mrd.Nodes)
				followUpRecipients = append(followUpRecipients, mrd.Recipients)
				followUpProofs = append(followUpProofs, mrd.Proofs)

				return nil
			}

			_, err := (&ttx.RequestRecipientIdentityView{
				TMSID:  compositeTMSID,
				Policy: c.policy,
				Recipients: []ttx.Recipient{
					{Identity: view.Identity("alice-wallet")},
					{Identity: view.Identity("issuer")},
					{Identity: view.Identity("issuer")},
				},
			}).Call(ctx)
			require.NoError(t, err)

			require.Len(t, followUpNodes, 2, "one follow-up per remote slot")
			assert.Equal(t, []token.Identity{alice, bob, carol}, followUpRecipients[0])
			assert.Equal(t, []view.Identity{initiator, coOwner, coOwner}, followUpNodes[0], "nodes are the attested nodes, not the party identities")

			// the co-owner holding bob verifies the other slots against its own request
			tms, err := token.GetManagementService(ctx, token.WithTMSID(compositeTMSID))
			require.NoError(t, err)
			proven, err := ttx.VerifySlotProofs(t.Context(), tms, initiator, ctx.ID(), requests[0], followUpNodes[0], followUpRecipients[0], followUpProofs[0], bob)
			require.NoError(t, err)
			assert.Equal(t, []int{0, 2}, proven)
		})
	}
}

// Supplied recipient data or a remote local wallet produces an unsigned local proof (no nonce/wallet metadata);
// co-owners skip binding it.
func TestCompositeInitiator_UnsignedLocalSlotEmitsBareLocalProof(t *testing.T) {
	initiator := view.Identity("me_node")
	coOwner := view.Identity("issuer_node")

	cases := map[string]struct {
		remote        bool
		recipientData *ttx.RecipientData
	}{
		"supplied recipient data": {recipientData: &ttx.RecipientData{Identity: alice}},
		"remote local wallet":     {remote: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			aliceWallet := &driver_mock.OwnerWallet{}
			aliceWallet.RemoteReturns(tc.remote)
			aliceWallet.GetRecipientIdentityReturns(alice, nil)
			ws := &driver_mock.WalletService{}
			ws.OwnerWalletStub = func(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
				if v, ok := id.(view.Identity); ok && string(v) == "alice-wallet" {
					return aliceWallet, nil
				}

				return nil, errors.New("not found")
			}
			des := &driver_mock.Deserializer{}
			des.GetOwnerVerifierStub = func(_ context.Context, id driver.Identity) (driver.Verifier, error) {
				return &keyVerifier{identity: id}, nil
			}
			ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws, Deserializer: des})
			ctx.IDReturns(compositeContextID)

			replies := make(chan *view.Message, 2)
			session.ReceiveReturns(replies)
			var req *ttx.RecipientRequest
			var mrd *ttx.MultisigRecipientData
			session.SendStub = func(_ context.Context, raw []byte) error {
				if env, err := jsession.UnwrapEnvelope(raw, ttx.TypeRecipientRequest); err == nil {
					req = &ttx.RecipientRequest{}
					require.NoError(t, json.Unmarshal(env.Body, req))
					msg, err := ttx.BuildAttestationMessage(ttx.RequestReplyAttestationScope(coOwner, initiator), req.TMSID, req.WalletID, bob, req.MultiSig, req.Policy, req.Nonce, "a_session", ctx.ID())
					require.NoError(t, err)
					replies <- withdrawalEnvelope(t, ttx.TypeRecipientResponse, &ttx.RecipientResponse{
						RecipientData: &ttx.RecipientData{Identity: bob},
						Signature:     keySign(bob, msg),
					})

					return nil
				}
				env, err := jsession.UnwrapEnvelope(raw, ttx.TypeMultisigRecipientData)
				require.NoError(t, err)
				mrd = &ttx.MultisigRecipientData{}
				require.NoError(t, json.Unmarshal(env.Body, mrd))

				return nil
			}

			_, err := (&ttx.RequestRecipientIdentityView{
				TMSID: compositeTMSID,
				Recipients: []ttx.Recipient{
					{Identity: view.Identity("alice-wallet"), RecipientData: tc.recipientData},
					{Identity: view.Identity("issuer")},
				},
			}).Call(ctx)
			require.NoError(t, err)

			require.NotNil(t, mrd)
			require.Len(t, mrd.Proofs, 2)
			assert.Equal(t, ttx.SlotProof{Local: true}, mrd.Proofs[0])

			tms, err := token.GetManagementService(ctx, token.WithTMSID(compositeTMSID))
			require.NoError(t, err)
			proven, err := ttx.VerifySlotProofs(t.Context(), tms, initiator, ctx.ID(), req, mrd.Nodes, mrd.Recipients, mrd.Proofs, bob)
			require.NoError(t, err)
			assert.Empty(t, proven)
		})
	}
}
