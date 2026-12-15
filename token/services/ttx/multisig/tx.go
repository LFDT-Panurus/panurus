/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package multisig

import (
	"context"
	"slices"

	token2 "github.com/LFDT-Panurus/panurus/token"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Transaction wraps a ttx.Transaction to provide a more user-friendly API for multisig transactions.
type Transaction struct {
	*ttx.Transaction
}

// Wrap wraps a ttx.Transaction to provide a more user-friendly API for multisig transactions.
func Wrap(tx *ttx.Transaction) *Transaction {
	return &Transaction{Transaction: tx}
}

func validateMultisigComponents(ctx context.Context, identities []token2.Identity) error {
	maxComponents := idriver.MaxIdentityComponentsFrom(ctx)
	if len(identities) == 0 || len(identities) > maxComponents {
		return errors.Errorf("invalid multisig component count [%d] (must be between 1 and %d)", len(identities), maxComponents)
	}
	seen := make(map[string]struct{}, len(identities))
	for i, id := range identities {
		if len(id) == 0 {
			return errors.Errorf("multisig component identity at index [%d] is empty", i)
		}
		uid := id.UniqueID()
		if _, dup := seen[uid]; dup {
			return errors.Errorf("duplicate multisig component identity at index [%d]", i)
		}
		seen[uid] = struct{}{}
	}

	return nil
}

// Lock locks the given amount of tokens of the given type in the sender's wallet and transfers them to the multisig recipient.
func (t *Transaction) Lock(ctx context.Context, senderWallet *token2.OwnerWallet, tokenType token.Type, amount uint64, recipient token2.Identity, opts ...token2.TransferOption) error {
	if t == nil || t.Transaction == nil {
		return errors.New("transaction is nil")
	}
	identities, ok, err := multisig.Unwrap(recipient)
	if err != nil {
		return errors.Wrap(err, "invalid multisig lock recipient")
	}
	if !ok {
		return errors.New("lock recipient is not a valid multisig identity")
	}
	if err := validateMultisigComponents(ctx, identities); err != nil {
		return errors.Wrap(err, "invalid multisig lock recipient")
	}

	return t.Transfer(
		ctx,
		senderWallet,
		tokenType,
		[]uint64{amount},
		ttx.ToViewIdentities([]token2.Identity{recipient}),
		opts...,
	)
}

// Spend spends the given token.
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
	identities, ok, err := multisig.Unwrap(at.Owner)
	if err != nil || !ok {
		return errors.New("unspent token owner is not a valid multisig identity")
	}
	if err := validateMultisigComponents(ctx, identities); err != nil {
		return errors.Wrap(err, "invalid multisig token owner")
	}
	// convert quantity to uint64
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
