/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import "context"

// SameOwnerSignatureAttribute is the transfer options attribute that asks the driver to let the
// owner of all the inputs of a transfer sign once for them. A driver that does not support it, or
// whose public parameters do not enable it, ignores it: then each input owner signs.
const SameOwnerSignatureAttribute = "panurus.same-owner-signature"

// SignerDeriver derives a signer for an identity that has no registered signer, from the audit info
// that describes how to obtain it (for example, the combination of several owner identities).
type SignerDeriver interface {
	// DeriveSigner returns a signer for identity, derived from auditInfo, or an error if no local
	// key can sign for identity.
	DeriveSigner(ctx context.Context, identity Identity, auditInfo []byte) (Signer, error)
}

// OwnerSignersResolver is implemented by transfer services whose transfer actions can be signed by
// identities other than the owners of their inputs (see SameOwnerSignatureAttribute).
type OwnerSignersResolver interface {
	// OwnerSigners returns the identities that sign for the inputs of action in place of the input
	// owners, computed from action alone. It returns nil if the input owners sign.
	OwnerSigners(ctx context.Context, action TransferAction) ([]Identity, error)
}

// SameOwnerSignedAction is implemented by transfer actions that can carry one signature by the
// owner of all their inputs (see SameOwnerSignatureAttribute).
type SameOwnerSignedAction interface {
	// IsSameOwnerSigned returns true if the owner of all the inputs signs once for them.
	IsSameOwnerSigned() bool
}
