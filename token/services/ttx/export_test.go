/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// SetEndorseViewReceiveBudget overrides the signature-collection budget of v.
func SetEndorseViewReceiveBudget(v *EndorseView, d time.Duration) {
	v.receiveBudget = d
}

// SetEndorseViewClock overrides the clock v uses for its collection deadline.
func SetEndorseViewClock(v *EndorseView, now func() time.Time) {
	v.now = now
}

// RequestSignatures runs c.requestTopLevelSignatures.
func RequestSignatures(c *CollectEndorsementsView, ctx view.Context, signers []view.Identity, verifier func(context.Context, token.Identity) (token.Verifier, error)) (map[string][]byte, error) {
	return c.requestTopLevelSignatures(ctx, signers, verifier, map[string]ExternalWalletSigner{})
}

// DistributionLongTerms returns the long-term identity of each distribution entry built for parties.
func DistributionLongTerms(c *CollectEndorsementsView, ctx view.Context, parties []view.Identity) ([]view.Identity, error) {
	var entries []distributionListEntry
	var err error
	for _, p := range parties {
		entries, err = c.addPartyToDistributionList(ctx, p, collections.NewSet[string](), nil, entries)
		if err != nil {
			return nil, err
		}
	}
	res := make([]view.Identity, len(entries))
	for i, e := range entries {
		res[i] = e.LongTerm
	}

	return res, nil
}

// AttestationScope exposes attestationScope for external tests.
type AttestationScope = attestationScope

// Attestation tags exposed for external tests.
const (
	TagRequestReply    = tagRequestReply
	TagExchangeRequest = tagExchangeRequest
	TagExchangeReply   = tagExchangeReply
	TagWithdrawal      = tagWithdrawal
	TagUpgrade         = tagUpgrade
)

// BuildAttestationMessage exposes buildAttestationMessage.
var BuildAttestationMessage = buildAttestationMessage

// PeerNode exposes peerNode for external tests.
var PeerNode = peerNode

// RequestReplyAttestationScope returns the scope of a reply to a recipient request signed by signer for verifier.
func RequestReplyAttestationScope(signer, verifier view.Identity) attestationScope {
	return attestationScope{Tag: tagRequestReply, SignerNode: signer, VerifierNode: verifier}
}

// CompositeLocalAttestationScope returns the scope of the proof node signs for a composite slot it holds itself.
func CompositeLocalAttestationScope(node view.Identity) attestationScope {
	return attestationScope{Tag: tagCompositeLocal, SignerNode: node, VerifierNode: node}
}

// VerifySlotProofs exposes verifySlotProofs.
var VerifySlotProofs = verifySlotProofs

// AddRouteHint records node as the routing hint of ids in tx.
func AddRouteHint(tx *Transaction, node view.Identity, ids ...view.Identity) {
	tids := make([]token.Identity, len(ids))
	for i, id := range ids {
		tids[i] = token.Identity(id)
	}
	_ = tx.hints.Bind(context.Background(), token.Identity(node), tids...)
}

// AckMessage exposes ackMessage.
var AckMessage = ackMessage

// DistributeTxToParty runs distributeTxToParty for a party whose long-term identity is
// longTerm and whose session is s, and returns the verified ack.
func DistributeTxToParty(ctx view.Context, s view.Session, longTerm view.Identity, tmsID token.TMSID, txID string, txRaw []byte) ([]byte, error) {
	c := &CollectEndorsementsView{
		sessions: map[string]view.Session{longTerm.UniqueID(): s},
		tx:       &Transaction{Payload: &Payload{ID: txID, tmsID: tmsID}},
	}

	return c.distributeTxToParty(ctx, &distributionListEntry{LongTerm: longTerm, ID: longTerm}, txRaw)
}

// LiftNonceCap disables the nonce cap until the test ends.
// The ack must be safe even when a peer-chosen nonce is accepted.
func LiftNonceCap(tb testing.TB) {
	tb.Helper()
	old := maxNonceSizeOverride.Swap(1 << 20)
	tb.Cleanup(func() { maxNonceSizeOverride.Store(old) })
}
