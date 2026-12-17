/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
)

// Test-only hooks for the swap tests in package ttx_test (collectactions_swap_*_test.go). Those tests cannot live
// in package ttx: the driver packages they use import ttx (through token/core/common).

// CollectRemoteForSwap runs the remote branch of collectActionsView.Call for action.
func CollectRemoteForSwap(tx *Transaction, ctx view.Context, action *ActionTransfer) error {
	return NewCollectActionsView(tx, action).collectRemote(ctx, action)
}

// SwapNewTransaction returns a transaction for tmsID whose token request is req.
func SwapNewTransaction(tmsID token.TMSID, id string, req *token.Request, tms dep.TokenManagementServiceWithExtensions, np GetNetworkFunc) *Transaction {
	return &Transaction{
		Payload: &Payload{
			TxID:         network.TxID{Nonce: []byte("nonce"), Creator: []byte("alice-node")},
			ID:           id,
			tmsID:        tmsID,
			Signer:       view.Identity("alice-node"),
			Transient:    network.TransientMap{},
			TokenRequest: req,
		},
		TMS:             tms,
		NetworkProvider: np,
		Opts:            &TxOptions{TMSID: tmsID},
	}
}

// SwapUnmarshal decodes a transaction as the receiving node does.
func SwapUnmarshal(np GetNetworkFunc, raw []byte) (*Payload, error) {
	p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, "")}
	if err := unmarshal(np, p, raw); err != nil {
		return nil, err
	}

	return p, nil
}

// SwapMarshal encodes p as a transaction.
func SwapMarshal(ctx context.Context, p *Payload) ([]byte, error) {
	return marshal(ctx, &Transaction{Payload: p})
}

// CheckNewActionsForSwap runs collectActionsView.checkNewActions, which collectRemote runs after Request.IsValid.
func CheckNewActionsForSwap(tx *Transaction, ctx view.Context, party view.Identity, incoming *token.Request) error {
	return NewCollectActionsView(tx).checkNewActions(ctx, party, incoming)
}
