/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package views

import (
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/assert"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// UnrequestedMintType is the token type that SwapIssuingResponderView mints without being asked.
const UnrequestedMintType token.Type = "UNREQUESTED"

// UnrequestedMintAmount is the amount that SwapIssuingResponderView mints without being asked.
const UnrequestedMintAmount uint64 = 1000

// SwapIssuingResponderView answers a swap like SwapResponderView, and also adds an issue action
// that the initiator did not request. It runs on an issuer node, to test that the initiator
// refuses the reply. It is a test double: do not use it in an application.
type SwapIssuingResponderView struct{}

func (t *SwapIssuingResponderView) Call(context view.Context) (any, error) {
	me, _, err := ttx.RespondExchangeRecipientIdentities(context)
	assert.NoError(err, "failed getting identity")

	tx, action, err := ttx.ReceiveAction(context)
	assert.NoError(err, "failed receiving action")

	// The requested leg
	wallet := ttx.MyWalletFromTx(context, tx)
	assert.NotNil(wallet, "default wallet not found")
	assert.NoError(tx.Transfer(context.Context(), wallet, action.Type, []uint64{action.Amount}, []view.Identity{action.Recipient}), "failed appending transfer")

	// The leg that was not requested: the node mints to itself with its own issuer key
	issuerWallet := ttx.GetIssuerWallet(context, "")
	assert.NotNil(issuerWallet, "issuer wallet not found")
	assert.NoError(tx.Issue(context.Context(), issuerWallet, me, UnrequestedMintType, UnrequestedMintAmount), "failed appending issue")

	_, err = context.RunView(ttx.NewCollectActionsResponderView(tx, action))
	assert.NoError(err, "failed responding to action collect")

	_, err = context.RunView(ttx.NewEndorseView(tx))
	assert.NoError(err, "failed endorsing transaction")

	_, err = context.RunView(ttx.NewFinalityView(tx))
	assert.NoError(err, "new tokens were not committed")

	return tx.ID(), nil
}
