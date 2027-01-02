/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"bytes"
	"context"

	"github.com/LFDT-Panurus/panurus/token/core/common"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/identity/deserializer"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym"
	"github.com/LFDT-Panurus/panurus/token/services/identity/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	htlc2 "github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
)

// Deserializer deserializes verifiers associated with issuers, owners, and auditors.
type Deserializer struct {
	*common.Deserializer

	// nymIssuers holds, for each idemix issuer key, its curve and its idemixnym deserializer
	nymIssuers []nymIssuer
}

// NewDeserializer returns a new zkatdlog deserializer.
func NewDeserializer(pp *v1.PublicParams) (*Deserializer, error) {
	if pp == nil {
		return nil, errors.New("failed to get deserializer: nil public parameters")
	}

	des := deserializer.NewTypedVerifierDeserializerMultiplex()
	nymIssuers := make([]nymIssuer, 0, len(pp.IdemixIssuerPublicKeys))
	for _, idemixIssuerPublicKey := range pp.IdemixIssuerPublicKeys {
		idemixDes, err := idemix.NewDeserializer(idemixIssuerPublicKey.PublicKey, idemixIssuerPublicKey.Curve)
		if err != nil {
			return nil, errors.Wrapf(err, "failed getting idemix deserializer for passed public params [%d]", idemixIssuerPublicKey.Curve)
		}
		des.AddTypedVerifierDeserializer(idemix.IdentityType, deserializer.NewTypedIdentityVerifierDeserializer(idemixDes, idemixDes))

		idemixNymDes := idemixnym.NewDeserializer(idemixDes)
		nymIssuers = append(nymIssuers, nymIssuer{curveID: idemixIssuerPublicKey.Curve, deserializer: idemixNymDes})
	}
	switch len(nymIssuers) {
	case 0:
	case 1:
		des.AddTypedVerifierDeserializer(idemixnym.IdentityType, deserializer.NewTypedIdentityVerifierDeserializer(nymIssuers[0].deserializer, nymIssuers[0].deserializer))
	default:
		nymMulti := multiNymDeserializer(nymIssuers)
		des.AddTypedVerifierDeserializer(idemixnym.IdentityType, deserializer.NewTypedIdentityVerifierDeserializer(nymMulti, nymMulti))
	}
	des.AddTypedVerifierDeserializer(x509.IdentityType, deserializer.NewTypedIdentityVerifierDeserializer(&x509.IdentityDeserializer{}, &x509.AuditMatcherDeserializer{}))
	des.AddTypedVerifierDeserializer(htlc2.ScriptType, htlc.NewTypedIdentityDeserializer(des))
	des.AddTypedVerifierDeserializer(multisig.Multisig, multisig.NewTypedIdentityDeserializer(des, des))
	des.AddTypedVerifierDeserializer(boolpolicy.Policy, boolpolicy.NewTypedIdentityDeserializer(des, des))

	return &Deserializer{Deserializer: common.NewDeserializer(des, des, des, des, des), nymIssuers: nymIssuers}, nil
}

// PublicParamsDeserializer deserializes zkatdlog public parameters.
type PublicParamsDeserializer struct{}

// DeserializePublicParams deserializes the passed bytes into zkatdlog public parameters.
func (p *PublicParamsDeserializer) DeserializePublicParams(raw []byte, name driver.TokenDriverName, version driver.TokenDriverVersion) (*v1.PublicParams, error) {
	return v1.NewPublicParamsFromBytes(raw, name, version)
}

// EIDRHDeserializer returns enrollment ID and revocation handle behind the owners of token.
type EIDRHDeserializer = deserializer.EIDRHDeserializer

// NewEIDRHDeserializer returns a new zkatdlog EIDRHDeserializer.
func NewEIDRHDeserializer() *EIDRHDeserializer {
	d := deserializer.NewEIDRHDeserializer()
	d.AddDeserializer(idemix.IdentityType, &idemix.AuditInfoDeserializer{})
	d.AddDeserializer(idemixnym.IdentityType, &idemixnym.AuditInfoDeserializer{})
	d.AddDeserializer(x509.IdentityType, &x509.AuditInfoDeserializer{})
	d.AddDeserializer(htlc2.ScriptType, htlc.NewAuditDeserializer(d))
	d.AddDeserializer(multisig.Multisig, multisig.NewAuditInfoDeserializer(d))
	d.AddDeserializer(boolpolicy.Policy, boolpolicy.NewAuditInfoDeserializer(d))

	return d
}

// PublicParametersDeserializer contains the logic to deserialize public parameters
type PublicParametersDeserializer struct{}

// PublicParametersFromBytes unmarshals the passed bytes into zkatdlog public parameters.
func (d PublicParametersDeserializer) PublicParametersFromBytes(params []byte) (driver.PublicParameters, error) {
	pp, err := v1.NewPublicParamsFromBytes(params, v1.DLogNoGHDriverName, v1.ProtocolV1)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to unmarshal public parameters")
	}

	return pp, nil
}

// multiNymDeserializer fans out idemixnym verifier and audit-info matching across
// all idemix issuer keys configured in the public parameters. Because an idemixnym
// owner is an opaque NymEID commitment until a signature or audit info is checked,
// individual issuer deserializers cannot be disambiguated at DeserializeVerifier time.
type multiNymDeserializer []nymIssuer

func (m multiNymDeserializer) DeserializeVerifier(ctx context.Context, id driver.Identity) (driver.Verifier, error) {
	verifiers := make(anyVerifier, 0, len(m))
	var errs []error
	for _, issuer := range m {
		v, err := issuer.deserializer.DeserializeVerifier(ctx, id)
		if err != nil {
			errs = append(errs, err)

			continue
		}
		verifiers = append(verifiers, v)
	}
	if len(verifiers) == 0 {
		return nil, errors.Wrap(errors.Join(errs...), "failed to deserialize idemixnym verifier")
	}

	return verifiers, nil
}

func (m multiNymDeserializer) GetAuditInfoMatcher(ctx context.Context, owner driver.Identity, auditInfo []byte) (driver.Matcher, error) {
	// Parse once up front against the first issuer so malformed audit info fails fast
	// without eagerly decoding JSON for every issuer when the first one matches.
	first, err := m[0].deserializer.GetAuditInfoMatcher(ctx, owner, auditInfo)
	if err != nil {
		return nil, err
	}

	return &multiNymAuditMatcher{
		first:     first,
		rest:      m[1:],
		owner:     bytes.Clone(owner),
		auditInfo: bytes.Clone(auditInfo),
	}, nil
}

// multiNymAuditMatcher checks the first issuer's pre-built matcher and only
// constructs matchers for remaining issuers if earlier issuers reject.
type multiNymAuditMatcher struct {
	first     driver.Matcher
	rest      []nymIssuer
	owner     driver.Identity
	auditInfo []byte
}

func (m *multiNymAuditMatcher) Match(ctx context.Context, id []byte) error {
	err := m.first.Match(ctx, id)
	if err == nil {
		return nil
	}
	errs := make([]error, 1, 1+len(m.rest))
	errs[0] = err
	for _, issuer := range m.rest {
		matcher, err := issuer.deserializer.GetAuditInfoMatcher(ctx, m.owner, m.auditInfo)
		if err != nil {
			errs = append(errs, err)

			continue
		}
		if err := matcher.Match(ctx, id); err == nil {
			return nil
		} else {
			errs = append(errs, err)
		}
	}

	return errors.Wrap(errors.Join(errs...), "no issuer key matched the idemixnym identity")
}
