/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package multisig

import (
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// NewFinalityView returns a finality view for the wrapped multisig transaction.
func NewFinalityView(tx *Transaction, opts ...ttx.TxOption) view.View {
	if tx == nil {
		return ttx.NewFinalityView(nil, opts...)
	}

	return ttx.NewFinalityView(tx.Transaction, opts...)
}
