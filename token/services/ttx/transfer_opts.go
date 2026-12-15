/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"reflect"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// Attribute keys used to carry issuer identity information in token.TransferOptions.Attributes.
const (
	// IssuerFSCIdentityKey is the attribute key for the issuer's FSC node identity.
	IssuerFSCIdentityKey = "IssuerFSCIdentityKey"
	// IssuerPublicParamsPublicKey is the attribute key for the issuer's public-parameters signing key.
	IssuerPublicParamsPublicKey = "IssuerPublicParamsPublicKey"
)

// WithFSCIssuerIdentity takes an issuer's node Identity
// and sets the appropriate attribute in a TransferOptions struct
func WithFSCIssuerIdentity(issuerFSCIdentity view.Identity) token.TransferOption {
	return func(options *token.TransferOptions) error {
		if options.Attributes == nil {
			options.Attributes = make(map[string]any)
		}
		options.Attributes[IssuerFSCIdentityKey] = issuerFSCIdentity

		return nil
	}
}

// GetFSCIssuerIdentityFromOpts extracts an issuer's node identity
// from the appropriate attribute in a given attribute map.
func GetFSCIssuerIdentityFromOpts(attributes map[string]any) (view.Identity, error) {
	if attributes == nil {
		return nil, nil
	}
	idBoxed, ok := attributes[IssuerFSCIdentityKey]
	if !ok {
		return nil, nil
	}
	// AsIdentity, not a type assertion: the attribute map is an any, so a caller can
	// store a view.Identity, a driver.Identity or a plain []byte, and a type assertion
	// matches only one of them.
	id, ok := driver.AsIdentity(idBoxed)
	if !ok {
		return nil, errors.Errorf("expected identity, found [%s]", reflect.TypeOf(idBoxed))
	}

	return view.Identity(id), nil
}

// WithIssuerPublicParamsPublicKey sets the issuer's public-parameters signing key in TransferOptions.Attributes.
func WithIssuerPublicParamsPublicKey(issuerSigningKey view.Identity) token.TransferOption {
	return func(options *token.TransferOptions) error {
		if options.Attributes == nil {
			options.Attributes = make(map[string]any)
		}
		options.Attributes[IssuerPublicParamsPublicKey] = issuerSigningKey

		return nil
	}
}

// GetIssuerPublicParamsPublicKeyFromOpts extracts the issuer's public-parameters signing key from attributes.
func GetIssuerPublicParamsPublicKeyFromOpts(attributes map[string]any) (view.Identity, error) {
	if attributes == nil {
		return nil, nil
	}
	idBoxed, ok := attributes[IssuerPublicParamsPublicKey]
	if !ok {
		return nil, nil
	}
	// AsIdentity, not a type assertion: the attribute map is an any, so a caller can
	// store a view.Identity, a driver.Identity or a plain []byte, and a type assertion
	// matches only one of them.
	id, ok := driver.AsIdentity(idBoxed)
	if !ok {
		return nil, errors.Errorf("expected signing key, found [%s]", reflect.TypeOf(idBoxed))
	}

	return view.Identity(id), nil
}
