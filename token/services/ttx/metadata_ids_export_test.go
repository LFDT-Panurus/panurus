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
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// Test-only hooks for the PoC tests in package ttx_test (poc_*_test.go). Those tests cannot live
// in package ttx: the driver packages they use import ttx (through token/core/common).

// FxCollectRemote runs the remote branch of collectActionsView.Call for action.
func FxCollectRemote(tx *Transaction, ctx view.Context, action *ActionTransfer) error {
	return NewCollectActionsView(tx, action).collectRemote(ctx, action)
}

// FxNewTransaction returns a transaction for tmsID whose token request is req.
func FxNewTransaction(tmsID token.TMSID, id string, req *token.Request, tms dep.TokenManagementServiceWithExtensions, np GetNetworkFunc) *Transaction {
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

// FxUnmarshal decodes a transaction as the receiving node does.
func FxUnmarshal(np GetNetworkFunc, raw []byte) (*Payload, error) {
	p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, "")}
	if err := unmarshal(np, p, raw); err != nil {
		return nil, err
	}

	return p, nil
}

// FxMarshal encodes p as a transaction.
func FxMarshal(ctx context.Context, p *Payload) ([]byte, error) {
	return marshal(ctx, &Transaction{Payload: p})
}
