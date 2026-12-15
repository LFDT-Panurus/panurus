/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package boolpolicy

import (
	"context"
	"slices"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Transaction wraps a ttx.Transaction to provide a policy-identity-aware API.
type Transaction struct {
	*ttx.Transaction
}

// Wrap wraps a ttx.Transaction.
func Wrap(tx *ttx.Transaction) *Transaction {
	return &Transaction{Transaction: tx}
}

// Lock transfers amount tokens of the given type from the sender wallet to the policy recipient.
func (t *Transaction) Lock(ctx context.Context, senderWallet *token2.OwnerWallet, tokenType token.Type, amount uint64, recipient token2.Identity, opts ...token2.TransferOption) error {
	if t == nil || t.Transaction == nil {
		return errors.New("transaction is nil")
	}
	pi, ok, err := boolpolicy.Unwrap(recipient)
	if err != nil {
		return errors.Wrap(err, "invalid policy lock recipient")
	}
	if !ok {
		return errors.New("lock recipient is not a valid policy identity")
	}
	if _, err := validatePolicyIdentity(ctx, pi); err != nil {
		return errors.Wrap(err, "invalid policy lock recipient")
	}

	return t.Transfer(ctx, senderWallet, tokenType, []uint64{amount}, ttx.ToViewIdentities([]token2.Identity{recipient}), opts...)
}

// Spend spends the given unspent token to the recipient.
func (t *Transaction) Spend(ctx context.Context, senderWallet *token2.OwnerWallet, at *token.UnspentToken, recipient token2.Identity, opts ...token2.TransferOption) error {
	if at == nil {
		return errors.New("unspent token is nil")
	}
	if t == nil || t.Transaction == nil || t.Payload == nil || t.TokenRequest == nil || t.TokenRequest.TokenService == nil {
		return errors.New("transaction is nil or uninitialized")
	}
	if len(recipient) == 0 {
		return errors.New("recipient identity is empty")
	}
	pi, ok, err := boolpolicy.Unwrap(at.Owner)
	if err != nil || !ok {
		return errors.New("unspent token owner is not a valid policy identity")
	}
	if _, err := validatePolicyIdentity(ctx, pi); err != nil {
		return errors.Wrap(err, "invalid policy token owner")
	}
	q, err := token.ToQuantity(at.Quantity, t.TokenRequest.TokenService.PublicParametersManager().PublicParameters().Precision())
	if err != nil {
		return errors.Wrapf(err, "failed to convert quantity [%s] to uint64", at.Quantity)
	}
	bi := q.ToBigInt()
	if !bi.IsUint64() {
		return errors.Errorf("token quantity [%s] exceeds uint64 range", at.Quantity)
	}

	return t.Transfer(
		ctx,
		senderWallet,
		at.Type,
		[]uint64{bi.Uint64()},
		ttx.ToViewIdentities([]token2.Identity{recipient}),
		slices.Concat(opts, []token2.TransferOption{token2.WithTokenIDs(&at.Id)})...,
	)
}
