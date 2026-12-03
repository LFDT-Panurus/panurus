/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"bytes"
	"context"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// ErrSameOwnerNotSupported is returned when the owners do not support the same-owner signature.
var ErrSameOwnerNotSupported = errors.New("same-owner signature not supported for these owners")

// nymIssuer is an idemix issuer key for idemixnym owners.
type nymIssuer struct {
	curveID      math.CurveID
	deserializer *idemixnym.Deserializer
}

// CombineOwners returns the combination of the passed owners, all idemixnym identities with the same
// enrollment ID, with the reference audit info that the owner's wallet needs to sign for it.
// auditInfos[i] is the audit info of owners[i]; bind is bound into the combination.
func (d *Deserializer) CombineOwners(ctx context.Context, owners []driver.Identity, auditInfos [][]byte, bind []byte) (*driver.AuditableIdentity, error) {
	nymEIDs, err := unwrapNymEIDs(owners)
	if err != nil {
		return nil, err
	}
	errs := []error{ErrSameOwnerNotSupported}
	for _, issuer := range d.nymIssuers {
		combined, ref, err := idemixnym.CombinedReferenceAuditInfo(math.Curves[issuer.curveID], nymEIDs, auditInfos, bind)
		if err != nil {
			errs = append(errs, err)

			continue
		}
		id, err := identity.WrapWithType(idemixnym.IdentityType, combined)
		if err != nil {
			return nil, errors.Wrap(err, "failed wrapping combined owner")
		}

		return &driver.AuditableIdentity{Identity: id, AuditInfo: ref}, nil
	}

	return nil, errors.Wrap(errors.Join(errs...), "failed combining owners")
}

// GetCombinedOwnerVerifier returns the combination of the passed owners, all idemixnym identities,
// and the verifier of its signature. The verifier accepts a signature valid under any idemix issuer
// key of the public parameters that gives the same combination as the first usable key; keys on
// another curve give another combination, under which the signature is not registered, and are skipped.
func (d *Deserializer) GetCombinedOwnerVerifier(ctx context.Context, owners []driver.Identity, bind []byte) (driver.Identity, driver.Verifier, error) {
	nymEIDs, err := unwrapNymEIDs(owners)
	if err != nil {
		return nil, nil, err
	}
	errs := []error{ErrSameOwnerNotSupported}
	var combinedID driver.Identity
	var combinedRaw []byte
	verifiers := make(anyVerifier, 0, len(d.nymIssuers))
	for _, issuer := range d.nymIssuers {
		combined, _, err := idemixnym.CombineNymEIDs(math.Curves[issuer.curveID], nymEIDs, bind)
		if err != nil {
			errs = append(errs, err)

			continue
		}
		v, err := issuer.deserializer.DeserializeVerifier(ctx, combined.Bytes())
		if err != nil {
			errs = append(errs, err)

			continue
		}
		if combinedID == nil {
			if combinedID, err = identity.WrapWithType(idemixnym.IdentityType, combined.Bytes()); err != nil {
				return nil, nil, errors.Wrap(err, "failed wrapping combined owner")
			}
		} else if raw := combined.Bytes(); !bytes.Equal(combinedRaw, raw) {
			// another curve gives another identity, under which the signature is not registered
			errs = append(errs, errors.New("combined owner differs between issuer keys"))

			continue
		}
		combinedRaw = combined.Bytes()
		verifiers = append(verifiers, v)
	}
	if len(verifiers) == 0 {
		return nil, nil, errors.Wrap(errors.Join(errs...), "failed combining owners")
	}

	return combinedID, verifiers, nil
}

// anyVerifier accepts a signature that one of its verifiers accepts.
type anyVerifier []driver.Verifier

// Verify returns nil if one of the verifiers accepts the signature.
func (a anyVerifier) Verify(message, sigma []byte) error {
	errs := make([]error, 0, len(a))
	for _, v := range a {
		err := v.Verify(message, sigma)
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}

	return errors.Wrap(errors.Join(errs...), "no issuer key accepts the signature")
}

// unwrapNymEIDs returns the NymEIDs of the passed owners, which must all be idemixnym identities.
func unwrapNymEIDs(owners []driver.Identity) ([][]byte, error) {
	nymEIDs := make([][]byte, len(owners))
	for i, owner := range owners {
		ti, err := identity.UnmarshalTypedIdentity(owner)
		if err != nil {
			return nil, errors.Wrapf(err, "failed unmarshalling owner [%d]", i)
		}
		if ti.Type != idemixnym.IdentityType {
			return nil, errors.Wrapf(ErrSameOwnerNotSupported, "owner [%d] has type [%v]", i, ti.Type)
		}
		nymEIDs[i] = ti.Identity
	}

	return nymEIDs, nil
}
