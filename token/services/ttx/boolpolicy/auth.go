/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package boolpolicy

import (
	"context"
	"slices"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	token3 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

var logger = logging.MustGetLogger()

// EscrowAuth implements the Authorization interface for policy identity tokens.
type EscrowAuth struct {
	WalletService driver.WalletService
}

// NewEscrowAuth returns a new EscrowAuth.
func NewEscrowAuth(walletService driver.WalletService) *EscrowAuth {
	return &EscrowAuth{WalletService: walletService}
}

// AmIAnAuditor returns false; policy identities are never auditors.
func (s *EscrowAuth) AmIAnAuditor() bool {
	return false
}

func validatePolicyRefs(n boolpolicy.Node, count int) error {
	switch v := n.(type) {
	case *boolpolicy.RefNode:
		if v.Index < 0 || v.Index >= count {
			return errors.Errorf("policy references out-of-range identity index $%d (have %d identities)", v.Index, count)
		}

		return nil
	case *boolpolicy.AndNode:
		if err := validatePolicyRefs(v.Left, count); err != nil {
			return err
		}

		return validatePolicyRefs(v.Right, count)
	case *boolpolicy.OrNode:
		if err := validatePolicyRefs(v.Left, count); err != nil {
			return err
		}

		return validatePolicyRefs(v.Right, count)
	default:
		return errors.Errorf("unsupported policy AST node [%T]", n)
	}
}

func validatePolicyIdentity(ctx context.Context, pi *boolpolicy.PolicyIdentity) (boolpolicy.Node, error) {
	if pi == nil {
		return nil, errors.New("policy identity is nil")
	}
	maxComponents := idriver.MaxIdentityComponentsFrom(ctx)
	if len(pi.Identities) == 0 || len(pi.Identities) > maxComponents {
		return nil, errors.Errorf("invalid policy component count [%d] (must be between 1 and %d)", len(pi.Identities), maxComponents)
	}
	seen := make(map[string]struct{}, len(pi.Identities))
	for i, raw := range pi.Identities {
		if len(raw) == 0 {
			return nil, errors.Errorf("policy component identity at index [%d] is empty", i)
		}
		uid := driver.Identity(raw).UniqueID()
		if _, dup := seen[uid]; dup {
			return nil, errors.Errorf("duplicate policy component identity at index [%d]", i)
		}
		seen[uid] = struct{}{}
	}
	ast, err := boolpolicy.Parse(pi.Policy)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid policy expression [%s]", pi.Policy)
	}
	if err := validatePolicyRefs(ast, len(pi.Identities)); err != nil {
		return nil, err
	}

	return ast, nil
}

// IsMine returns true if any referenced component identity (including bounded nested composites)
// of the policy token belongs to one of our owner wallets, rejecting malformed policies
// (empty/duplicate components, out-of-range $N, or exceeding MaxIdentityComponents).
func (s *EscrowAuth) IsMine(ctx context.Context, tok *token3.Token) (string, []string, bool) {
	if s == nil || s.WalletService == nil || tok == nil {
		return "", nil, false
	}
	owner, err := identity.UnmarshalTypedIdentity(tok.Owner)
	if err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, failed unmarshalling [%s]", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	if owner.Type != boolpolicy.Policy {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, owner type is [%d] instead of [%d]", view.Identity(tok.Owner), tok.Type, tok.Quantity, owner.Type, boolpolicy.Policy)

		return "", nil, false
	}
	ctx, err = idriver.EnterCompositeIdentity(ctx)
	if err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, %s", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	pi := &boolpolicy.PolicyIdentity{}
	if err := pi.Deserialize(owner.Identity); err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, failed deserialising policy identity [%s]", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	ast, err := validatePolicyIdentity(ctx, pi)
	if err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, %s", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	var ids []string
	for i := range len(pi.Identities) {
		if !policyReferencesIndex(ast, i) {
			continue
		}
		s.collectOwnedWallets(ctx, pi.Identities[i], &ids)
	}

	return "", ids, len(ids) != 0
}

func (s *EscrowAuth) collectOwnedWallets(ctx context.Context, id []byte, ids *[]string) {
	if wallet, err := s.WalletService.OwnerWallet(ctx, id); err == nil && wallet != nil {
		pw := policyWallet(wallet)
		if !slices.Contains(*ids, pw) {
			*ids = append(*ids, pw)
		}

		return
	}
	// Check for bounded nested policy composite identities.
	nested, ok, err := boolpolicy.Unwrap(id)
	if err != nil || !ok {
		return
	}
	innerCtx, err := idriver.EnterCompositeIdentity(ctx)
	if err != nil {
		return
	}
	ast, err := validatePolicyIdentity(innerCtx, nested)
	if err != nil {
		return
	}
	for i, child := range nested.Identities {
		if !policyReferencesIndex(ast, i) {
			continue
		}
		s.collectOwnedWallets(innerCtx, child, ids)
	}
}

// policyReferencesIndex reports whether AST node n references component index idx ($idx).
func policyReferencesIndex(n boolpolicy.Node, idx int) bool {
	switch v := n.(type) {
	case *boolpolicy.RefNode:
		return v.Index == idx
	case *boolpolicy.AndNode:
		return policyReferencesIndex(v.Left, idx) || policyReferencesIndex(v.Right, idx)
	case *boolpolicy.OrNode:
		return policyReferencesIndex(v.Left, idx) || policyReferencesIndex(v.Right, idx)
	default:
		return false
	}
}

// Issued always returns false; policy identities are not issuers.
func (s *EscrowAuth) Issued(_ context.Context, _ driver.Identity, _ *token3.Token) bool {
	return false
}

// OwnerType returns the identity type and inner bytes of a typed identity.
func (s *EscrowAuth) OwnerType(raw []byte) (driver.IdentityType, []byte, error) {
	owner, err := identity.UnmarshalTypedIdentity(raw)
	if err != nil {
		return driver.ZeroIdentityType, nil, err
	}

	return owner.Type, owner.Identity, nil
}

type ownerWallet interface {
	ID() string
}

func policyWallet(w ownerWallet) string {
	return "policy" + w.ID()
}
