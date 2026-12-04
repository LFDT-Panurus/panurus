/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package sameowner defines the contracts that let the owner of all the inputs of a transfer
// sign once for them. See docs/drivers/same-owner-signature.md.
package sameowner

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token/driver"
)

// SignatureAttribute is the transfer options attribute that asks the driver to let the
// owner of all the inputs of a transfer sign once for them. A driver that does not support it
// ignores it: then each input owner signs.
const SignatureAttribute = "panurus.same-owner-signature"

// SignerDeriver derives a signer for an identity that has no registered signer, from the audit info
// that describes how to obtain it (for example, the combination of several owner identities).
type SignerDeriver interface {
	// DeriveSigner returns a signer for identity, derived from auditInfo, or an error if no local
	// key can sign for identity.
	DeriveSigner(ctx context.Context, identity driver.Identity, auditInfo []byte) (driver.Signer, error)
}

// OwnerSignersResolver is implemented by transfer services whose transfer actions can be signed by
// identities other than the owners of their inputs (see SignatureAttribute).
type OwnerSignersResolver interface {
	// OwnerSigners returns the identities that sign for the inputs of action in place of the input
	// owners, computed from action alone. It returns nil if the input owners sign.
	OwnerSigners(ctx context.Context, action driver.TransferAction) ([]driver.Identity, error)
}

// SignedAction is implemented by transfer actions that can carry one signature by the
// owner of all their inputs (see SignatureAttribute).
type SignedAction interface {
	// IsSameOwnerSigned returns true if the owner of all the inputs signs once for them.
	IsSameOwnerSigned() bool
}
