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

	if len(dess) == 1 {
		matcher, err := dess[0].GetAuditInfoMatcher(ctx, id, auditInfo)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to find a valid owner matcher for [%s]", idType)
		}

		return matcher, nil
	}

	matchers := make([]driver.Matcher, 0, len(dess))
	var errs []error
	for _, deserializer := range dess {
		matcher, err := deserializer.GetAuditInfoMatcher(ctx, id, auditInfo)
		if err != nil {
			errs = append(errs, err)

			continue
		}
		matchers = append(matchers, matcher)
	}
	switch len(matchers) {
	case 0:
		return nil, errors.Wrapf(errors.Join(errs...), "failed to find a valid owner matcher for [%s]", idType)
	case 1:
		return matchers[0], nil
	default:
		return anyMatcher(matchers), nil
	}
}

func (v *TypedVerifierDeserializerMultiplex) MatchIdentity(ctx context.Context, id driver.Identity, ai []byte) error {
	// match identity and audit info
	recipient, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return errors.Wrapf(err, "failed to unmarshal identity [%s]", id)
	}
	v.mutex.RLock()
	dess := slices.Clone(v.deserializers[recipient.Type])
	v.mutex.RUnlock()
	if dess == nil {
		return errors.Wrapf(errors.Errorf("no deserializer found for [%v]", recipient.Type), "failed getting audit info matcher for [%s]", id)
	}
	if len(dess) == 1 {
		matcher, err := dess[0].GetAuditInfoMatcher(ctx, id, ai)
		if err != nil {
			return errors.Wrapf(err, "failed getting audit info matcher for [%s]", id)
		}
		if err := matcher.Match(ctx, recipient.Identity); err != nil {
			return errors.Wrapf(err, "failed to match identity to audit infor for [%s]:[%s]", id, utils.Hashable(ai))
		}

		return nil
	}

	var (
		getErrs        []error
		matchErrs      []error
		matchedAnyImpl bool
	)
	for _, deserializer := range dess {
		matcher, err := deserializer.GetAuditInfoMatcher(ctx, id, ai)
		if err != nil {
			getErrs = append(getErrs, err)

			continue
		}
		matchedAnyImpl = true
		if matcher == nil {
			matchErrs = append(matchErrs, errors.New("nil matcher"))

			continue
		}
		err = matcher.Match(ctx, recipient.Identity)
		if err == nil {
			return nil
		}
		matchErrs = append(matchErrs, err)
	}
	if !matchedAnyImpl {
		return errors.Wrapf(errors.Join(getErrs...), "failed getting audit info matcher for [%s]", id)
	}

	return errors.Wrapf(errors.Join(matchErrs...), "failed to match identity to audit infor for [%s]:[%s]", id, utils.Hashable(ai))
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

// anyMatcher matches an identity accepted by any of its matchers.
type anyMatcher []driver.Matcher

// Match returns nil as soon as one matcher accepts the identity.
func (a anyMatcher) Match(ctx context.Context, id []byte) error {
	errs := make([]error, 0, len(a))
	for _, m := range a {
		if m == nil {
			errs = append(errs, errors.New("nil matcher"))

			continue
		}
		err := m.Match(ctx, id)
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}

	return errors.Wrap(errors.Join(errs...), "no matcher accepted the identity")
}
