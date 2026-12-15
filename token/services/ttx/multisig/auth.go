/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package multisig

import (
	"context"
	"slices"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	token3 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

var logger = logging.MustGetLogger()

// EscrowAuth implements driver.Authorization for multisig escrow identities.
type EscrowAuth struct {
	WalletService driver.WalletService
}

// NewEscrowAuth creates an EscrowAuth backed by walletService.
func NewEscrowAuth(walletService driver.WalletService) *EscrowAuth {
	return &EscrowAuth{WalletService: walletService}
}

// AmIAnAuditor always returns false for multisig escrow authorization.
func (s *EscrowAuth) AmIAnAuditor() bool {
	return false
}

// IsMine returns true if any component identity (including bounded nested composites) of the
// multisig token belongs to one of the node's owner wallets, and rejects malformed composites
// (empty/duplicate components or exceeding MaxIdentityComponents) that cannot be spent.
func (s *EscrowAuth) IsMine(ctx context.Context, tok *token3.Token) (string, []string, bool) {
	if s == nil || s.WalletService == nil || tok == nil {
		return "", nil, false
	}
	owner, err := identity.UnmarshalTypedIdentity(tok.Owner)
	if err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, failed unmarshalling [%s]", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	if owner.Type != multisig.Multisig {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, owner type is [%d] instead of [%d]", view.Identity(tok.Owner), tok.Type, tok.Quantity, owner.Type, multisig.Multisig)

		return "", nil, false
	}
	ctx, err = idriver.EnterCompositeIdentity(ctx)
	if err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, %s", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	escrow := &multisig.MultiIdentity{}
	if err := escrow.Deserialize(owner.Identity); err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, failed unmarshalling [%s]", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	if err := validateMultisigComponents(ctx, escrow.Identities); err != nil {
		logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? No, %s", view.Identity(tok.Owner), tok.Type, tok.Quantity, err)

		return "", nil, false
	}
	var ids []string
	for _, comp := range escrow.Identities {
		s.collectOwnedWallets(ctx, comp, &ids)
	}
	logger.DebugfContext(ctx, "Is Mine [%s,%s,%s]? %t", view.Identity(tok.Owner), tok.Type, tok.Quantity, len(ids) != 0)

	return "", ids, len(ids) != 0
}

func (s *EscrowAuth) collectOwnedWallets(ctx context.Context, id driver.Identity, ids *[]string) {
	if wallet, err := s.WalletService.OwnerWallet(ctx, id); err == nil && wallet != nil {
		ew := escrowWallet(wallet)
		if !slices.Contains(*ids, ew) {
			*ids = append(*ids, ew)
		}

		return
	}
	// Check for bounded nested multisig composite identities.
	nested, ok, err := multisig.Unwrap(id)
	if err != nil || !ok {
		return
	}
	innerCtx, err := idriver.EnterCompositeIdentity(ctx)
	if err != nil {
		return
	}
	if err := validateMultisigComponents(innerCtx, nested); err != nil {
		return
	}
	for _, child := range nested {
		s.collectOwnedWallets(innerCtx, child, ids)
	}
}

// Issued always returns false; multisig escrow identities are not issuers.
func (s *EscrowAuth) Issued(ctx context.Context, issuer driver.Identity, tok *token3.Token) bool {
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

func escrowWallet(w ownerWallet) string {
	return "escrow" + w.ID()
}
