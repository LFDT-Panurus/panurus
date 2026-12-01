/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package deserializer

import (
	"sync"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// OwnerEIDExtractor extracts an enrollment ID directly from raw identity bytes
// without separate audit info, for identity types that embed the enrollment ID
// in the identity itself (such as X.509 certificates).
type OwnerEIDExtractor interface {
	GetEnrollmentID(raw []byte) (string, error)
}

// OwnerEIDExtractorFunc adapts a function to OwnerEIDExtractor.
type OwnerEIDExtractorFunc func(raw []byte) (string, error)

// GetEnrollmentID invokes f(raw).
func (f OwnerEIDExtractorFunc) GetEnrollmentID(raw []byte) (string, error) {
	return f(raw)
}

// OwnerEIDResolver resolves an enrollment ID directly from an owner identity by
// dispatching on its identity.Type through a registry of extractors. Untyped
// raw identities are optionally handled via a fallback extractor.
type OwnerEIDResolver struct {
	mutex       sync.RWMutex
	extractors  map[identity.Type]OwnerEIDExtractor
	rawFallback OwnerEIDExtractor
}

// NewOwnerEIDResolver returns an empty OwnerEIDResolver registry.
func NewOwnerEIDResolver() *OwnerEIDResolver {
	return &OwnerEIDResolver{
		extractors: map[identity.Type]OwnerEIDExtractor{},
	}
}

// AddExtractor registers an OwnerEIDExtractor for the given identity type.
func (r *OwnerEIDResolver) AddExtractor(typ identity.Type, ext OwnerEIDExtractor) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.extractors[typ] = ext
}

// SetRawFallback sets the fallback extractor used when an owner identity is not
// wrapped in a TypedIdentity envelope (e.g. a raw X.509 certificate).
func (r *OwnerEIDResolver) SetRawFallback(ext OwnerEIDExtractor) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.rawFallback = ext
}

// ResolveOwnerEnrollmentID extracts an enrollment ID directly from owner.
// Unregistered identity types or decoding failures return an error carrying
// driver.ErrUnresolvableIdentity.
func (r *OwnerEIDResolver) ResolveOwnerEnrollmentID(owner driver.Identity) (string, error) {
	if len(owner) == 0 {
		return "", nil
	}
	if si, err := identity.UnmarshalTypedIdentity(owner); err == nil {
		r.mutex.RLock()
		ext, ok := r.extractors[si.Type]
		r.mutex.RUnlock()
		if !ok {
			return "", errors.Wrapf(driver.ErrUnresolvableIdentity, "no owner EID extractor found for [%v]", si.Type)
		}
		eID, err := ext.GetEnrollmentID(si.Identity)
		if err != nil {
			return "", errors.WithMessagef(errors.Join(driver.ErrUnresolvableIdentity, err), "failed extracting enrollment ID for identity type [%v]", si.Type)
		}

		return eID, nil
	}

	r.mutex.RLock()
	fallback := r.rawFallback
	r.mutex.RUnlock()
	if fallback == nil {
		return "", errors.Wrap(driver.ErrUnresolvableIdentity, "no raw owner EID fallback configured")
	}
	eID, err := fallback.GetEnrollmentID(owner)
	if err != nil {
		return "", errors.WithMessage(errors.Join(driver.ErrUnresolvableIdentity, err), "failed extracting enrollment ID from raw owner")
	}

	return eID, nil
}
