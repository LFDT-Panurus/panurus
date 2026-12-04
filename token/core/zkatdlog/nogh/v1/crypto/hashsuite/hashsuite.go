/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package hashsuite maps the HashID of the zkatdlog public parameters to a Fiat-Shamir hash suite
// (see token/core/common/crypto/hashsuite). The suite drives the transcripts and derives the blinding
// factor of new tokens, and the token metadata records it. Token-type embedding and generator derivation
// do not use it: they stay on SHA2-256 so that tokens created before a hash switch remain spendable.
package hashsuite

import (
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/hashsuite"
	pp "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// Canonical maps HASH_ID_SHA2_256 to the unspecified value. Both select SHA2-256,
// so this makes equal data serialize equally.
func Canonical(id pp.HashID) pp.HashID {
	if id == pp.HashID_HASH_ID_SHA2_256 {
		return pp.HashID_HASH_ID_UNSPECIFIED
	}

	return id
}

// FromID returns the suite for id. The unset value selects SHA2-256.
// It rejects any other id, so an unknown hash is never used.
func FromID(id pp.HashID) (hashsuite.Suite, error) { //nolint:ireturn // factory for the hash suite abstraction
	switch id {
	case pp.HashID_HASH_ID_UNSPECIFIED, pp.HashID_HASH_ID_SHA2_256:
		return hashsuite.SHA2_256(), nil
	case pp.HashID_HASH_ID_SHA3_256:
		return hashsuite.SHA3_256(), nil
	default:
		return nil, errors.Errorf("unsupported hash id [%d]", int32(id))
	}
}
