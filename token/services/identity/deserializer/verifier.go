/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package deserializer

import (
	"context"
	"slices"
	"sync"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
)

var logger = logging.MustGetLogger()

type TypedVerifierDeserializer = idriver.TypedVerifierDeserializer

type TypedVerifierDeserializerMultiplex struct {
	mutex         sync.RWMutex
	deserializers map[idriver.IdentityType][]idriver.TypedVerifierDeserializer
}

func NewTypedVerifierDeserializerMultiplex() *TypedVerifierDeserializerMultiplex {
	return &TypedVerifierDeserializerMultiplex{deserializers: map[idriver.IdentityType][]TypedVerifierDeserializer{}}
}

func (v *TypedVerifierDeserializerMultiplex) AddTypedVerifierDeserializer(typ idriver.IdentityType, d TypedVerifierDeserializer) {
	v.mutex.Lock()
	defer v.mutex.Unlock()
	_, ok := v.deserializers[typ]
	if !ok {
		v.deserializers[typ] = []TypedVerifierDeserializer{d}

		return
	}
	v.deserializers[typ] = append(v.deserializers[typ], d)
}

func (v *TypedVerifierDeserializerMultiplex) DeserializeVerifier(ctx context.Context, id driver.Identity) (driver.Verifier, error) {
	si, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal to TypedIdentity")
	}
	v.mutex.RLock()
	dess := slices.Clone(v.deserializers[si.Type])
	v.mutex.RUnlock()
	if dess == nil {
		return nil, errors.Errorf("no deserializer found for [%v]", si.Type)
	}
	logger.DebugfContext(ctx, "deserializing [%s] with type [%v]", id, si.Type)
	var errs []error
	for _, deserializer := range dess {
		verifier, err := deserializer.DeserializeVerifier(ctx, si.Type, si.Identity)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		return verifier, nil
	}

	return nil, errors.Wrapf(errors.Join(errs...), "failed to deserialize verifier for [%v]", si.Type)
}

func (v *TypedVerifierDeserializerMultiplex) Recipients(id driver.Identity) ([]driver.Identity, error) {
	if id.IsNone() {
		return nil, nil
	}
	si, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal to TypedIdentity")
	}
	v.mutex.RLock()
	dess := slices.Clone(v.deserializers[si.Type])
	v.mutex.RUnlock()
	if dess == nil {
		return nil, errors.Errorf("no deserializer found for [%v]", si.Type)
	}

	var errs []error
	for _, deserializer := range dess {
		ids, err := deserializer.Recipients(id, si.Type, si.Identity)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		return ids, nil
	}

	return nil, errors.Wrapf(errors.Join(errs...), "failed to deserialize recipients for [%s]", si.Type)
}

func (v *TypedVerifierDeserializerMultiplex) GetAuditInfoMatcher(ctx context.Context, id driver.Identity, auditInfo []byte) (driver.Matcher, error) {
	if id.IsNone() {
		return nil, nil
	}
	si, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal to TypedIdentity")
	}
	matcher, err := v.getMatcher(ctx, si.Type, id, auditInfo)
	if err != nil {
		return nil, errors.Wrapf(err, "failed getting matcher for [%s]", si.Type)
	}

	return &TypedAuditInfoMatcher{matcher: matcher}, nil
}

func (v *TypedVerifierDeserializerMultiplex) getMatcher(ctx context.Context, idType idriver.IdentityType, id driver.Identity, auditInfo []byte) (driver.Matcher, error) {
	v.mutex.RLock()
	dess := slices.Clone(v.deserializers[idType])
	v.mutex.RUnlock()
	if dess == nil {
		return nil, errors.Errorf("no deserializer found for [%v]", idType)
	}

	var errs []error
	for _, deserializer := range dess {
		matcher, err := deserializer.GetAuditInfoMatcher(ctx, id, auditInfo)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		return matcher, nil
	}

	return nil, errors.Wrapf(errors.Join(errs...), "failed to find a valid owner matcher for [%s]", idType)
}

func (v *TypedVerifierDeserializerMultiplex) MatchIdentity(ctx context.Context, id driver.Identity, ai []byte) error {
	// match identity and audit info
	recipient, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return errors.Wrapf(err, "failed to unmarshal identity [%s]", id)
	}
	matcher, err := v.getMatcher(ctx, recipient.Type, id, ai)
	if err != nil {
		return errors.Wrapf(err, "failed getting audit info matcher for [%s]", id)
	}
	err = matcher.Match(ctx, recipient.Identity)
	if err != nil {
		return errors.Wrapf(err, "failed to match identity to audit infor for [%s]:[%s]", id, utils.Hashable(ai))
	}

	return nil
}

// MatchSpendIdentity binds id and its spend-time audit info ai to the spend signature sig.
// It tries every deserializer registered for id's IdentityType until one succeeds, delegating
// to driver.SpendAuditMatcher when implemented and falling back to GetAuditInfoMatcher + Match
// for identity types that do not implement SpendAuditMatcher.
func (v *TypedVerifierDeserializerMultiplex) MatchSpendIdentity(ctx context.Context, id driver.Identity, ai, sig []byte) error {
	recipient, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return errors.Wrapf(err, "failed to unmarshal identity [%s]", id)
	}
	v.mutex.RLock()
	dess := slices.Clone(v.deserializers[recipient.Type])
	v.mutex.RUnlock()
	if dess == nil {
		return errors.Errorf("no deserializer found for [%v]", recipient.Type)
	}

	var errs []error
	for _, deserializer := range dess {
		if sm, ok := deserializer.(driver.SpendAuditMatcher); ok {
			if err := sm.MatchSpendIdentity(ctx, id, ai, sig); err != nil {
				errs = append(errs, err)

				continue
			}

			return nil
		}
		matcher, err := deserializer.GetAuditInfoMatcher(ctx, id, ai)
		if err != nil {
			errs = append(errs, err)

			continue
		}
		if err := matcher.Match(ctx, recipient.Identity); err != nil {
			errs = append(errs, err)

			continue
		}

		return nil
	}

	return errors.Wrapf(errors.Join(errs...), "failed to match spend identity to audit info for [%s]:[%s]", id, utils.Hashable(ai))
}

// HasSpendAuditMatcher reports whether any deserializer registered for id's IdentityType
// natively implements driver.SpendAuditMatcher (rather than falling back to MatchIdentity).
func (v *TypedVerifierDeserializerMultiplex) HasSpendAuditMatcher(id driver.Identity) bool {
	recipient, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return false
	}
	v.mutex.RLock()
	dess := slices.Clone(v.deserializers[recipient.Type])
	v.mutex.RUnlock()
	for _, d := range dess {
		if checker, ok := d.(interface{ HasSpendAuditMatcher(driver.Identity) bool }); ok {
			if checker.HasSpendAuditMatcher(id) {
				return true
			}

			continue
		}
		if _, ok := d.(driver.SpendAuditMatcher); ok {
			return true
		}
	}

	return false
}

func (v *TypedVerifierDeserializerMultiplex) GetAuditInfo(ctx context.Context, id driver.Identity, p driver.AuditInfoProvider) ([]byte, error) {
	si, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal to TypedIdentity")
	}
	v.mutex.RLock()
	dess := slices.Clone(v.deserializers[si.Type])
	v.mutex.RUnlock()
	if dess == nil {
		return nil, errors.Errorf("no deserializer found for [%v]", si.Type)
	}
	var errs []error
	for _, deserializer := range dess {
		info, err := deserializer.GetAuditInfo(ctx, id, si.Type, si.Identity, p)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		return info, nil
	}

	return nil, errors.Wrapf(errors.Join(errs...), "failed to find a valid deserializer for audit info for [%s]", si.Type)
}

type TypedIdentityVerifierDeserializer struct {
	driver.VerifierDeserializer
	driver.MatcherDeserializer
}

func NewTypedIdentityVerifierDeserializer(verifierDeserializer driver.VerifierDeserializer, matcherDeserializer driver.MatcherDeserializer) *TypedIdentityVerifierDeserializer {
	return &TypedIdentityVerifierDeserializer{VerifierDeserializer: verifierDeserializer, MatcherDeserializer: matcherDeserializer}
}

func (t *TypedIdentityVerifierDeserializer) DeserializeVerifier(ctx context.Context, typ identity.Type, raw []byte) (driver.Verifier, error) {
	return t.VerifierDeserializer.DeserializeVerifier(ctx, raw)
}

func (t *TypedIdentityVerifierDeserializer) Recipients(id driver.Identity, typ identity.Type, raw []byte) ([]driver.Identity, error) {
	return []driver.Identity{id}, nil
}

func (t *TypedIdentityVerifierDeserializer) GetAuditInfo(ctx context.Context, id driver.Identity, typ identity.Type, raw []byte, p driver.AuditInfoProvider) ([]byte, error) {
	auditInfo, err := p.GetAuditInfo(ctx, id)
	if err != nil {
		return nil, errors.Wrapf(err, "failed getting audit info for recipient identity [%s]", id)
	}

	return auditInfo, nil
}

func (t *TypedIdentityVerifierDeserializer) GetAuditInfoMatcher(ctx context.Context, owner driver.Identity, auditInfo []byte) (driver.Matcher, error) {
	return t.MatcherDeserializer.GetAuditInfoMatcher(ctx, owner, auditInfo)
}

// MatchSpendIdentity unwraps the TypedIdentity envelope and delegates to
// MatcherDeserializer.MatchSpendIdentity when supported, passing the raw inner
// identity bytes (matching Matcher.Match and DeserializeVerifier). Otherwise it
// falls back to GetAuditInfoMatcher + Match.
func (t *TypedIdentityVerifierDeserializer) MatchSpendIdentity(ctx context.Context, id driver.Identity, auditInfo, sig []byte) error {
	recipient, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return errors.Wrapf(err, "failed to unmarshal identity [%s]", id)
	}
	if sm, ok := t.MatcherDeserializer.(driver.SpendAuditMatcher); ok {
		return sm.MatchSpendIdentity(ctx, recipient.Identity, auditInfo, sig)
	}
	matcher, err := t.MatcherDeserializer.GetAuditInfoMatcher(ctx, id, auditInfo)
	if err != nil {
		return err
	}

	return matcher.Match(ctx, recipient.Identity)
}

// HasSpendAuditMatcher reports whether the wrapped MatcherDeserializer natively
// implements driver.SpendAuditMatcher.
func (t *TypedIdentityVerifierDeserializer) HasSpendAuditMatcher(_ driver.Identity) bool {
	_, ok := t.MatcherDeserializer.(driver.SpendAuditMatcher)

	return ok
}
