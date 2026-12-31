/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package identity

import (
	"fmt"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/marshal"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
)

type (
	Type     = driver.IdentityType
	Identity = driver.Identity
)

// ErrUnresolvableIdentity marks an identity this identity layer cannot decode —
// an unknown identity type, a missing deserializer, undecodable audit info.
// Errors carrying it keep the underlying cause in their chain.
var ErrUnresolvableIdentity = tdriver.ErrUnresolvableIdentity

// ErrUntrustedIdentity marks an identity that decodes but fails a trust check,
// such as an x509 owner certificate that does not chain to the owner roots of the
// public parameters, or audit info not bound to the certificate.
// It never carries ErrUnresolvableIdentity: callers must fail, not skip.
var ErrUntrustedIdentity = errors.New("identity is not trusted")

// TypedIdentity encodes an identity with a type.
type TypedIdentity struct {
	// Type encodes the type of the identity
	Type Type `json:"type,omitempty" protobuf:"bytes,1,opt,name=type,json=type,proto3"`
	// Identity encodes the identity itself
	Identity Identity `json:"identity,omitempty" protobuf:"bytes,2,opt,name=identity,proto3"`
}

func (i TypedIdentity) Bytes() ([]byte, error) {
	return marshal.EncodeIdentity(i.Type, i.Identity), nil
}

func UnmarshalTypedIdentity(id Identity) (*TypedIdentity, error) {
	res, err := marshal.DecodeIdentity(id)
	if err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal to TypedIdentity")
	}

	if res.IsInt {
		si := &TypedIdentity{
			Type:     res.Int32,
			Identity: res.Data,
		}

		return si, nil
	}

	return nil, errors.New("invalid identity, type not recognized")
}

func WrapWithType(idType Type, id Identity) (Identity, error) {
	raw, err := (&TypedIdentity{Type: idType, Identity: id}).Bytes()
	if err != nil {
		return nil, err
	}

	return raw, nil
}

// TypeToString return a string identifier for the given identity type.
// If the type is unknown, it returns the string "Type (<t>)".
func TypeToString(t driver.IdentityType) string {
	switch t {
	case tdriver.IdemixIdentityType:
		return tdriver.IdemixIdentityTypeString
	case tdriver.IdemixNymIdentityType:
		return tdriver.IdemixNymIdentityTypeString
	case tdriver.X509IdentityType:
		return tdriver.X509IdentityTypeString
	case tdriver.MultiSigIdentityType:
		return tdriver.MultiSigIdentityTypeString
	case tdriver.HTLCScriptIdentityType:
		return tdriver.HTLCScriptIdentityTypeString
	case tdriver.PolicyIdentityType:
		return tdriver.PolicyIdentityTypeString
	case tdriver.PQIdemixIdentityType:
		return tdriver.PQIdemixIdentityTypeString
	default:
		return fmt.Sprintf("Type (%d)", t)
	}
}
