/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package boolpolicy

import (
	"bytes"
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// QueryEngine knows how to iterate over unspent tokens.
type QueryEngine interface {
	UnspentTokensIteratorBy(ctx context.Context, id string, tokenType token2.Type) (driver.UnspentTokensIterator, error)
}

// TokenVault supports token deletion.
type TokenVault interface {
	DeleteTokens(ctx context.Context, toDelete ...*token2.ID) error
}

// OwnerWallet is a wallet wrapper that exposes policy-identity-filtered token lists.
type OwnerWallet struct {
	wallet      *token.OwnerWallet
	queryEngine QueryEngine
}

// ListTokens returns unspent tokens whose owner is a policy identity and whose
// component identities include at least one belonging to this wallet.
func (w *OwnerWallet) ListTokens(ctx context.Context, opts ...token.ListTokensOption) (*token2.UnspentTokens, error) {
	compiledOpts, err := token.CompileListTokensOption(opts...)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to compile options")
	}
	it, err := w.filterIterator(ctx, compiledOpts.TokenType)
	if err != nil {
		return nil, errors.Wrap(err, "token selection failed")
	}
	toks, err := iterators.ReadAllPointers(it)
	if err != nil {
		return nil, err
	}

	return &token2.UnspentTokens{Tokens: toks}, nil
}

// ListTokensIterator is the iterator variant of ListTokens.
func (w *OwnerWallet) ListTokensIterator(ctx context.Context, opts ...token.ListTokensOption) (iterators.Iterator[*token2.UnspentToken], error) {
	compiledOpts, err := token.CompileListTokensOption(opts...)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to compile options")
	}

	return w.filterIterator(ctx, compiledOpts.TokenType)
}

func (w *OwnerWallet) filterIterator(ctx context.Context, tokenType token2.Type) (iterators.Iterator[*token2.UnspentToken], error) {
	walletID := policyWallet(w.wallet)
	it, err := w.queryEngine.UnspentTokensIteratorBy(ctx, walletID, tokenType)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get iterator over unspent tokens")
	}

	return iterators.Filter(it, containsPolicy), nil
}

// GetWallet returns the owner wallet for the given id.
func GetWallet(context view.Context, id string, opts ...token.ServiceOption) *token.OwnerWallet {
	return ttx.GetWallet(context, id, opts...)
}

// Wallet returns an OwnerWallet wrapping the given wallet with policy-token filtering.
func Wallet(_ view.Context, wallet *token.OwnerWallet) *OwnerWallet {
	if wallet == nil {
		return nil
	}

	return &OwnerWallet{
		wallet:      wallet,
		queryEngine: wallet.TMS().Vault().NewQueryEngine(),
	}
}

// VerifyApprover checks that tok is owned by a valid policy identity and that
// approver's signature is strictly required (mandatory) to satisfy the policy expression.
func (w *OwnerWallet) VerifyApprover(tok *token2.UnspentToken, approver token.Identity) error {
	if tok == nil {
		return errors.New("token is nil")
	}
	if len(approver) == 0 {
		return errors.New("approver identity is empty")
	}
	owner, err := identity.UnmarshalTypedIdentity(tok.Owner)
	if err != nil {
		return errors.Wrap(err, "failed to unmarshal token owner")
	}
	if owner.Type != boolpolicy.Policy {
		return errors.Errorf("token is not a policy identity (type %d)", owner.Type)
	}
	pi := &boolpolicy.PolicyIdentity{}
	if err := pi.Deserialize(owner.Identity); err != nil {
		return errors.Wrap(err, "failed to deserialize policy identity")
	}
	ast, err := validatePolicyIdentity(context.Background(), pi)
	if err != nil {
		return err
	}
	approverIdx := -1
	for i, componentID := range pi.Identities {
		if bytes.Equal(componentID, approver) {
			approverIdx = i

			break
		}
	}
	if approverIdx < 0 || !policyReferencesIndex(ast, approverIdx) {
		return errors.Errorf("approver is not referenced in policy [%s]", pi.Policy)
	}
	// Policy expressions are monotone (AND/OR only, no NOT): approver is mandatory iff
	// setting all other components to true and approver to false fails to satisfy the policy.
	allTrue := make([]bool, len(pi.Identities))
	for i := range allTrue {
		allTrue[i] = true
	}
	if !ast.Eval(allTrue) {
		return errors.Errorf("policy [%s] is unsatisfiable", pi.Policy)
	}
	withoutApprover := make([]bool, len(pi.Identities))
	copy(withoutApprover, allTrue)
	withoutApprover[approverIdx] = false
	if ast.Eval(withoutApprover) {
		return errors.Errorf("approver is not required to satisfy policy [%s]", pi.Policy)
	}

	return nil
}

// containsPolicy returns true when the token's owner is a valid policy identity with a parseable policy.
func containsPolicy(tok *token2.UnspentToken) bool {
	if tok == nil {
		return false
	}
	owner, err := identity.UnmarshalTypedIdentity(tok.Owner)
	if err != nil {
		return false
	}
	if owner.Type != boolpolicy.Policy {
		return false
	}
	pi := &boolpolicy.PolicyIdentity{}
	if err := pi.Deserialize(owner.Identity); err != nil {
		return false
	}
	if len(pi.Identities) == 0 {
		return false
	}
	_, err = boolpolicy.Parse(pi.Policy)

	return err == nil
}
