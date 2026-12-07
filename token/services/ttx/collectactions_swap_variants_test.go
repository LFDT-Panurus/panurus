/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cutBack returns a request with only the first n actions of r, as Alice's own request before the reply.
func cutBack(r *token.Request, n int) *token.Request {
	res := token.NewRequest(r.TokenService, r.Anchor)
	res.Actions = &driver.TokenRequest{Version: r.Actions.Version, Actions: r.Actions.Actions[:n]}
	res.Metadata = &driver.TokenRequestMetadata{Actions: r.Metadata.Actions[:n]}

	return res
}

// checkReply returns the result of the check that collectRemote runs on the reply of Bob. The
// honest reply is merged first, then mutate changes the metadata of Bob's leg, which Request.IsValid
// would refuse: the check must not depend on it. Alice's request is cut back to her own action.
func checkReply(t *testing.T, d *swapDrv, mutate func(t *testing.T, s *swapScenario, m *driver.TransferMetadata)) error {
	t.Helper()
	s := newSwapSwap(t, d, func(*testing.T, *swapScenario, *token.Request, *swapNode) {})
	requested := &ttx.ActionTransfer{From: view.Identity(s.bob.id), Type: "EUR", Amount: 20, Recipient: view.Identity(s.alice.id)}
	require.NoError(t, ttx.CollectRemoteForSwap(s.tx, s.vctx, requested))
	incoming := s.tx.TokenRequest
	require.Len(t, incoming.Actions.Actions, 2)
	bobs := incoming.Metadata.Actions[1]
	require.NotNil(t, bobs.TransferMetadata)
	mutate(t, s, bobs.TransferMetadata)
	s.tx.TokenRequest = cutBack(incoming, 1)

	return ttx.CheckNewActionsForSwap(s.tx, s.vctx, view.Identity(s.bob.id), incoming)
}

// Bob's leg names, one way or another, a signer that Alice's node controls. Alice's node must
// refuse the reply, whatever Request.IsValid says.
func TestCollectActions_CheckRejectsLocalSigners(t *testing.T) {
	multi := func(t *testing.T, ids ...token.Identity) token.Identity {
		t.Helper()
		id, err := multisig.WrapIdentities(ids...)
		require.NoError(t, err)

		return id
	}
	pol := func(t *testing.T, ids ...token.Identity) token.Identity {
		t.Helper()
		id, err := boolpolicy.WrapPolicyIdentity("$0 OR $1", ids...)
		require.NoError(t, err)

		return id
	}
	const local = "requires the signature of the local identity"
	variants := []struct {
		name    string
		mutate  func(t *testing.T, s *swapScenario, m *driver.TransferMetadata)
		wantErr string
	}{
		{"owner signer", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.OwnerSigners = []driver.AuditableIdentity{{Identity: s.alice.id}}
		}, local},
		{"extra signer", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.ExtraSigners = []driver.AuditableIdentity{{Identity: s.alice.id}}
		}, local},
		{"issuer of the transfer", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.Issuer = driver.AuditableIdentity{Identity: s.aliceIssuer.id}
		}, local},
		{"input sender", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.Inputs[0].Senders = []*driver.AuditableIdentity{{Identity: s.alice.id}}
		}, local},
		{"multisig containing a local identity", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.OwnerSigners = []driver.AuditableIdentity{{Identity: multi(t, s.bob.id, s.alice.id)}}
		}, local},
		{"policy containing a local identity", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.OwnerSigners = []driver.AuditableIdentity{{Identity: pol(t, s.bob.id, s.alice.id)}}
		}, local},
		{"multisig nested in a policy", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.OwnerSigners = []driver.AuditableIdentity{{Identity: pol(t, s.bob.id, multi(t, s.bobFresh.id, s.alice.id))}}
		}, local},
		{"ownership cannot be determined", func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			s.aliceIP.IsMeReturns(false, errors.New("storage down"))
		}, "storage down"},
	}
	for _, mk := range []func() *swapDrv{newFabtokenDrv, newZkatdlogDrv} {
		for _, v := range variants {
			d := mk()
			t.Run(d.name+"/"+v.name, func(t *testing.T) {
				require.ErrorContains(t, checkReply(t, d, v.mutate), v.wantErr)
			})
		}
	}
}

// Remote signers, composite or not, are not a reason to refuse.
func TestCollectActions_CheckAcceptsRemoteSigners(t *testing.T) {
	variants := map[string]func(t *testing.T, s *swapScenario, m *driver.TransferMetadata){
		"as is": func(*testing.T, *swapScenario, *driver.TransferMetadata) {},
		"remote extra signer": func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			m.ExtraSigners = []driver.AuditableIdentity{{Identity: s.bobFresh.id}}
		},
		"remote multisig": func(t *testing.T, s *swapScenario, m *driver.TransferMetadata) {
			t.Helper()
			id, err := multisig.WrapIdentities(s.bob.id, s.bobFresh.id)
			require.NoError(t, err)
			m.OwnerSigners = []driver.AuditableIdentity{{Identity: id}}
		},
	}
	for _, mk := range []func() *swapDrv{newFabtokenDrv, newZkatdlogDrv} {
		for name, mutate := range variants {
			d := mk()
			t.Run(d.name+"/"+name, func(t *testing.T) {
				require.NoError(t, checkReply(t, d, mutate))
			})
		}
	}
}

// Bob adds an issue action, by its type or by its metadata. The check refuses both.
func TestCollectActions_CheckRejectsIssue(t *testing.T) {
	for _, mk := range []func() *swapDrv{newFabtokenDrv, newZkatdlogDrv} {
		d := mk()
		t.Run(d.name+"/action", func(t *testing.T) {
			s := newSwapSwap(t, d, func(t *testing.T, s *swapScenario, req *token.Request, bob *swapNode) {
				t.Helper()
				bob.issue(t, req, s.aliceIssuer.id, "USD", 1, s.bobFresh.id)
			})
			requested := &ttx.ActionTransfer{From: view.Identity(s.bob.id), Type: "EUR", Amount: 20, Recipient: view.Identity(s.alice.id)}
			require.ErrorContains(t, ttx.CollectRemoteForSwap(s.tx, s.vctx, requested), "added an issue action")
		})
		d = mk()
		t.Run(d.name+"/metadata only", func(t *testing.T) {
			s := newSwapSwap(t, d, func(*testing.T, *swapScenario, *token.Request, *swapNode) {})
			requested := &ttx.ActionTransfer{From: view.Identity(s.bob.id), Type: "EUR", Amount: 20, Recipient: view.Identity(s.alice.id)}
			require.NoError(t, ttx.CollectRemoteForSwap(s.tx, s.vctx, requested))
			incoming := s.tx.TokenRequest
			incoming.Metadata.Actions[1] = &driver.ActionMetadataEntry{ActionID: 1, IssueMetadata: &driver.IssueMetadata{}}
			s.tx.TokenRequest = cutBack(incoming, 1)
			require.ErrorContains(t, ttx.CheckNewActionsForSwap(s.tx, s.vctx, view.Identity(s.bob.id), incoming), "added an issue action")
		})
	}
}

// A reply that is shorter than the request is refused, and does not panic.
func TestCollectActions_CheckRejectsShorterReply(t *testing.T) {
	for _, mk := range []func() *swapDrv{newFabtokenDrv, newZkatdlogDrv} {
		d := mk()
		t.Run(d.name, func(t *testing.T) {
			s := newSwapSwap(t, d, func(*testing.T, *swapScenario, *token.Request, *swapNode) {})
			requested := &ttx.ActionTransfer{From: view.Identity(s.bob.id), Type: "EUR", Amount: 20, Recipient: view.Identity(s.alice.id)}
			require.NoError(t, ttx.CollectRemoteForSwap(s.tx, s.vctx, requested))
			short := cutBack(s.tx.TokenRequest, 1)
			require.ErrorContains(t, ttx.CheckNewActionsForSwap(s.tx, s.vctx, view.Identity(s.bob.id), short), "fewer actions")
			require.ErrorContains(t, ttx.CheckNewActionsForSwap(s.tx, s.vctx, view.Identity(s.bob.id), &token.Request{}), "fewer actions")
		})
	}
}

// Bob can claim the position of an existing action for the metadata of a new one, so that a
// check that reads only the metadata of the new positions would skip it. The merge refuses it.
func TestCollectActions_RejectsForgedActionID(t *testing.T) {
	for _, d := range []*swapDrv{newFabtokenDrv(), newZkatdlogDrv()} {
		t.Run(d.name, func(t *testing.T) {
			s := newSwapSwap(t, d, func(t *testing.T, s *swapScenario, req *token.Request, bob *swapNode) {
				t.Helper()
				bob.transfer(t, req, []*token2.ID{s.idT}, []*token2.Token{{Owner: s.bobFresh.id, Type: "USD", Quantity: "0x64"}})
				entry := req.Metadata.Actions[len(req.Metadata.Actions)-1]
				entry.TransferMetadata.OwnerSigners = []driver.AuditableIdentity{{Identity: s.alice.id}}
				entry.ActionID = 0
			})
			o := s.run(t)
			require.Equal(t, "collectRemote", o.stoppedAt)
			require.Error(t, o.err)
			assert.Zero(t, s.signedCount(s.aliceOwnerSigner)+s.signedCount(s.aliceIssSigner), "no local key may sign")
		})
	}
}
