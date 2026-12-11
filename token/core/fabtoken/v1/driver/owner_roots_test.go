/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/validator"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	htlcid "github.com/LFDT-Panurus/panurus/token/services/identity/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/identity/wallet"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto/x509test"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// x509Owner is a typed x509 owner identity, its audit info and its certificate.
type x509Owner struct {
	id   tdriver.Identity
	info []byte
	cert *x509test.TestCertificate
}

// newX509Owner returns cert as a typed x509 identity with audit info naming eid and the RH of cert.
func newX509Owner(t *testing.T, cert *x509test.TestCertificate, eid string) x509Owner {
	t.Helper()
	id, err := identity.WrapWithType(x509.IdentityType, cert.PEM)
	require.NoError(t, err)
	rh, err := crypto.RevocationHandleFromCert(cert.Cert)
	require.NoError(t, err)
	info, err := (&x509.AuditInfo{EID: eid, RH: rh}).Bytes()
	require.NoError(t, err)

	return x509Owner{id: id, info: info, cert: cert}
}

// ownerRootsFixture holds public parameters with an x509 owner root, a legit owner issued by it,
// a forged self-signed owner claiming the same enrollment ID, and a self-signed issuer listed in the PP.
type ownerRootsFixture struct {
	pp     *setup.PublicParams
	legit  x509Owner
	forged x509Owner
	issuer x509Owner
}

func newOwnerRootsFixture(t *testing.T) *ownerRootsFixture {
	t.Helper()
	root := x509test.NewTestCertificate(t, x509test.NewTestCATemplate("owner-root"), nil)
	issuer := newX509Owner(t, x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("issuer"), nil), "issuer")
	pp, err := setup.NewWith(setup.FabTokenDriverName, setup.ProtocolV1, 64)
	require.NoError(t, err)
	pp.IssuerIDs = []tdriver.Identity{issuer.id}
	pp.X509OwnerRoots = [][]byte{root.PEM}
	require.NoError(t, pp.Validate())

	return &ownerRootsFixture{
		pp:     pp,
		legit:  newX509Owner(t, x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("victim"), root), "victim"),
		forged: newX509Owner(t, x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("victim"), nil), "victim"),
		issuer: issuer,
	}
}

func (f *ownerRootsFixture) deserializers(t *testing.T, pp *setup.PublicParams) (*Deserializer, *EIDRHDeserializer) {
	t.Helper()
	checker, err := newOwnerChainChecker(pp)
	require.NoError(t, err)

	return newDeserializer(checker), newEIDRHDeserializer(checker)
}

// wrapped returns member wrapped in multisig, boolpolicy and htlc identities, with audit info.
func wrapped(t *testing.T, member x509Owner) map[string]x509Owner {
	t.Helper()
	ms, err := multisig.WrapIdentities(member.id)
	require.NoError(t, err)
	msInfo, err := multisig.WrapAuditInfo([][]byte{member.info})
	require.NoError(t, err)
	bp, err := boolpolicy.WrapPolicyIdentity("$0", member.id)
	require.NoError(t, err)
	bpInfo, err := boolpolicy.WrapAuditInfo([][]byte{member.info})
	require.NoError(t, err)
	script, err := json.Marshal(&htlc.Script{Sender: []byte(member.id), Recipient: []byte(member.id)})
	require.NoError(t, err)
	hs, err := identity.WrapWithType(htlc.ScriptType, script)
	require.NoError(t, err)
	hsInfo, err := (&htlcid.ScriptInfo{Sender: member.info, Recipient: member.info}).Marshal()
	require.NoError(t, err)

	return map[string]x509Owner{
		"multisig":   {id: ms, info: msInfo},
		"boolpolicy": {id: bp, info: bpInfo},
		"htlc":       {id: hs, info: hsInfo},
	}
}

// TestOwnerRoots_ForgedOwnerRejected is the exploit regression of #2868: with owner roots in the PP,
// a self-signed CN=victim certificate with self-consistent audit info no longer passes as victim.
func TestOwnerRoots_ForgedOwnerRejected(t *testing.T) {
	f := newOwnerRootsFixture(t)
	des, eidrh := f.deserializers(t, f.pp)
	ctx := t.Context()

	cases := wrapped(t, f.forged)
	cases["x509"] = f.forged
	for name, o := range cases {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, des.MatchIdentity(ctx, o.id, o.info), identity.ErrUntrustedIdentity)

			_, err := eidrh.GetEnrollmentID(ctx, o.id, o.info)
			require.ErrorIs(t, err, identity.ErrUntrustedIdentity)
			require.NotErrorIs(t, err, identity.ErrUnresolvableIdentity)
		})
	}

	// the forged identity cannot register as a recipient
	ip := &mock.IdentityProvider{}
	ws := wallet.NewService(logging.MustGetLogger(), ip, des, nil)
	err := ws.RegisterRecipientIdentity(ctx, &tdriver.RecipientData{Identity: f.forged.id, AuditInfo: f.forged.info})
	require.ErrorIs(t, err, identity.ErrUntrustedIdentity)
	assert.Zero(t, ip.RegisterRecipientIdentityCallCount())
	require.NoError(t, ws.RegisterRecipientIdentity(ctx, &tdriver.RecipientData{Identity: f.legit.id, AuditInfo: f.legit.info}))
	assert.Equal(t, 1, ip.RegisterRecipientIdentityCallCount())
}

// TestOwnerRoots_ForgedOwnerMalformedAuditInfo checks that malformed audit info cannot turn an untrusted
// owner into an unresolvable one, which the auditor service would skip instead of failing.
func TestOwnerRoots_ForgedOwnerMalformedAuditInfo(t *testing.T) {
	f := newOwnerRootsFixture(t)
	_, eidrh := f.deserializers(t, f.pp)
	ctx := t.Context()

	for name, info := range map[string][]byte{"wrong type": []byte(`{"EID":5}`), "not json": []byte("garbage")} {
		t.Run(name, func(t *testing.T) {
			_, err := eidrh.GetEnrollmentID(ctx, f.forged.id, info)
			require.ErrorIs(t, err, identity.ErrUntrustedIdentity)
			require.NotErrorIs(t, err, identity.ErrUnresolvableIdentity)

			// a trusted owner with malformed audit info stays unresolvable, as without roots
			_, err = eidrh.GetEnrollmentID(ctx, f.legit.id, info)
			require.ErrorIs(t, err, identity.ErrUnresolvableIdentity)
			require.NotErrorIs(t, err, identity.ErrUntrustedIdentity)
		})
	}
}

// TestOwnerRoots_CompositeUnresolvableMemberFirst checks that a composite owner whose first member is
// unresolvable and whose second member is forged is unresolvable: it never resolves to the forged enrollment ID.
func TestOwnerRoots_CompositeUnresolvableMemberFirst(t *testing.T) {
	f := newOwnerRootsFixture(t)
	des, eidrh := f.deserializers(t, f.pp)
	ctx := t.Context()

	id, err := multisig.WrapIdentities(f.legit.id, f.forged.id)
	require.NoError(t, err)
	info, err := multisig.WrapAuditInfo([][]byte{[]byte("garbage"), f.forged.info})
	require.NoError(t, err)

	eid, err := eidrh.GetEnrollmentID(ctx, id, info)
	require.ErrorIs(t, err, identity.ErrUnresolvableIdentity)
	assert.Empty(t, eid)
	require.Error(t, des.MatchIdentity(ctx, id, info))
}

func TestOwnerRoots_Accepted(t *testing.T) {
	f := newOwnerRootsFixture(t)
	des, eidrh := f.deserializers(t, f.pp)
	ctx := t.Context()

	cases := wrapped(t, f.legit)
	cases["x509"] = f.legit
	// the issuer listed in the PP does not chain to the owner roots but is exempt
	cases["listed issuer"] = f.issuer
	for name, o := range cases {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, des.MatchIdentity(ctx, o.id, o.info))
			_, err := eidrh.GetEnrollmentID(ctx, o.id, o.info)
			require.NoError(t, err)
		})
	}
	eid, err := eidrh.GetEnrollmentID(ctx, f.legit.id, f.legit.info)
	require.NoError(t, err)
	assert.Equal(t, "victim", eid)
	eid, err = eidrh.GetEnrollmentID(ctx, f.issuer.id, f.issuer.info)
	require.NoError(t, err)
	assert.Equal(t, "issuer", eid)
}

// TestOwnerRoots_Legacy pins that a PP without owner roots keeps accepting the forged owner.
func TestOwnerRoots_Legacy(t *testing.T) {
	f := newOwnerRootsFixture(t)
	pp := *f.pp
	pp.X509OwnerRoots = nil
	des, eidrh := f.deserializers(t, &pp)
	ctx := t.Context()

	require.NoError(t, des.MatchIdentity(ctx, f.forged.id, f.forged.info))
	eid, err := eidrh.GetEnrollmentID(ctx, f.forged.id, f.forged.info)
	require.NoError(t, err)
	assert.Equal(t, "victim", eid)
}

// TestOwnerRoots_VerifierUnchanged pins that owner roots do not change signature verification:
// the forged owner still gets a verifier, and the fabtoken validator accepts its signature on an input.
func TestOwnerRoots_VerifierUnchanged(t *testing.T) {
	f := newOwnerRootsFixture(t)
	des, _ := f.deserializers(t, f.pp)
	ctx := t.Context()

	v, err := des.GetOwnerVerifier(ctx, f.forged.id)
	require.NoError(t, err)
	msg := []byte("message")
	sig, err := crypto.NewEcdsaSigner(f.forged.cert.Key).Sign(msg)
	require.NoError(t, err)
	require.NoError(t, v.Verify(msg, sig))

	sp := &mock.SignatureProvider{}
	sp.HasBeenSignedByStub = func(_ context.Context, _ tdriver.Identity, v tdriver.Verifier) ([]byte, error) {
		return sig, v.Verify(msg, sig)
	}
	c := &validator.Context{
		PP:                f.pp,
		Deserializer:      des,
		SignatureProvider: sp,
		Logger:            logging.MustGetLogger(),
		TransferAction: &actions.TransferAction{
			Inputs: []*actions.TransferActionInput{{Input: &actions.Output{Owner: f.forged.id, Type: "USD", Quantity: "0x1"}}},
		},
	}
	require.NoError(t, validator.TransferSignatureValidate(ctx, c))
	assert.Equal(t, 1, sp.HasBeenSignedByCallCount())
}

func TestOwnerRoots_Constructors(t *testing.T) {
	_, err := newOwnerChainChecker(nil)
	require.Error(t, err)

	// the constructors without public parameters never check owner roots
	f := newOwnerRootsFixture(t)
	require.NoError(t, NewDeserializer().MatchIdentity(t.Context(), f.forged.id, f.forged.info))
	eid, err := NewEIDRHDeserializer().GetEnrollmentID(t.Context(), f.forged.id, f.forged.info)
	require.NoError(t, err)
	assert.Equal(t, "victim", eid)
}

// TestOwnerRoots_HTLCForgedSender pins the HTLC coverage: MatchIdentity checks the sender and the recipient,
// while GetEnrollmentID checks and attributes the recipient only.
func TestOwnerRoots_HTLCForgedSender(t *testing.T) {
	f := newOwnerRootsFixture(t)
	des, eidrh := f.deserializers(t, f.pp)
	ctx := t.Context()

	script, err := json.Marshal(&htlc.Script{Sender: []byte(f.forged.id), Recipient: []byte(f.legit.id)})
	require.NoError(t, err)
	id, err := identity.WrapWithType(htlc.ScriptType, script)
	require.NoError(t, err)
	info, err := (&htlcid.ScriptInfo{Sender: f.forged.info, Recipient: f.legit.info}).Marshal()
	require.NoError(t, err)

	require.ErrorIs(t, des.MatchIdentity(ctx, id, info), identity.ErrUntrustedIdentity)
	eid, err := eidrh.GetEnrollmentID(ctx, id, info)
	require.NoError(t, err)
	assert.Equal(t, "victim", eid)
}

func TestOwnerCRLs_RevokedOwnerRejected(t *testing.T) {
	now := time.Now()
	root := x509test.NewTestCertificate(t, x509test.NewTestCATemplate("owner-root"), nil)
	legit := newX509Owner(t, x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("alice"), root), "alice")
	revoked := newX509Owner(t, x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("bob"), root), "bob")
	// Use an expired CRL to verify expiration dates are ignored.
	crl := x509test.NewTestCRL(t, root, 1, now.Add(-48*time.Hour), now.Add(-24*time.Hour), revoked.cert.Cert)

	pp, err := setup.NewWith(setup.FabTokenDriverName, setup.ProtocolV1, 64)
	require.NoError(t, err)
	pp.X509OwnerRoots = [][]byte{root.PEM}
	pp.X509OwnerCRLs = [][]byte{crl}
	require.NoError(t, pp.Validate())

	checker, err := newOwnerChainChecker(pp)
	require.NoError(t, err)
	des, eidrh := newDeserializer(checker), newEIDRHDeserializer(checker)
	ctx := t.Context()

	// Unrevoked owner passes.
	require.NoError(t, des.MatchIdentity(ctx, legit.id, legit.info))
	eid, err := eidrh.GetEnrollmentID(ctx, legit.id, legit.info)
	require.NoError(t, err)
	assert.Equal(t, "alice", eid)

	// Revoked owner (direct and wrapped) fails closed with ErrUntrustedIdentity.
	cases := wrapped(t, revoked)
	cases["x509"] = revoked
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := des.MatchIdentity(ctx, tc.id, tc.info)
			require.ErrorIs(t, err, identity.ErrUntrustedIdentity)
			require.ErrorContains(t, err, "is revoked")

			_, err = eidrh.GetEnrollmentID(ctx, tc.id, tc.info)
			require.ErrorIs(t, err, identity.ErrUntrustedIdentity)
			require.ErrorContains(t, err, "is revoked")
		})
	}
}
