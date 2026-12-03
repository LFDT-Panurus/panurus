/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"crypto/x509"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/IBM/idemix/bbs"
	"github.com/IBM/idemix/bccsp/schemes/aries"
	imsp "github.com/IBM/idemix/msp"
	"github.com/IBM/idemix/tools/idemixgen/idemixca"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/deserializer"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto/protos-go/config"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/mock"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/nym"
	"github.com/LFDT-Panurus/panurus/token/services/identity/membership"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/require"
)

const (
	ariesCADir   = "../idemix/testdata/bls12_381_bbs_gurvy/ca"
	ariesUserDir = "../idemix/testdata/bls12_381_bbs_gurvy/idemix"
)

// TestNymEIDCommitsToEnrollmentID checks that an idemixnym owner, and the combined owner C, are
// Pedersen commitments to the enrollment ID, H_eid^eid * H_rand^r, with no secret key term.
func TestNymEIDCommitsToEnrollmentID(t *testing.T) {
	conf := loadDirConfig(ariesUserDir)(t)
	u := newSameOwnerUser(t, conf, math.BLS12_381_BBS_GURVY)
	ipk := ariesIssuerPublicKey(t, u.curve, conf.Ipk)
	hEID := ipk.PKwG.H[imsp.AttributeIndexEnrollmentId+1]
	hRand := ipk.PKwG.H0
	eid := bbs.FrFromOKM([]byte(conf.Signer.EnrollmentId), u.curve)

	ops := []*nymOpening{u.newNym(t), u.newNym(t)}
	for _, o := range ops {
		ai, err := nym.DeserializeAuditInfo(o.auditInfo)
		require.NoError(t, err)
		require.True(t, ai.EidNymAuditData.Attr.Equals(eid))
		require.Equal(t, o.nymEID, hEID.Mul2(eid, hRand, ai.EidNymAuditData.Rand).Bytes())
	}

	owners, ais := statementOf(ops)
	C, ref, err := CombinedReferenceAuditInfo(u.curve, owners, ais, []byte("bind"))
	require.NoError(t, err)
	refAI, err := nym.DeserializeAuditInfo(ref)
	require.NoError(t, err)
	require.Equal(t, C, hEID.Mul2(eid, hRand, refAI.EidNymAuditData.Rand).Bytes())
}

// TestCombinedSignatureReusesNymEIDProof checks that the combined signature is a regular idemix
// nym signature: a fresh pseudonym of the secret key signs the message, and the credential
// proof shows that C opens to the credential's enrollment ID. The pseudonyms of the inputs are
// not combined.
func TestCombinedSignatureReusesNymEIDProof(t *testing.T) {
	for _, cfg := range sameOwnerConfigs() {
		t.Run(cfg.name, func(t *testing.T) {
			u := newSameOwnerUser(t, cfg.load(t), cfg.curveID)
			ops := []*nymOpening{u.newNym(t), u.newNym(t)}
			owners, ais := statementOf(ops)
			C, ref, err := CombinedReferenceAuditInfo(u.curve, owners, ais, []byte("bind"))
			require.NoError(t, err)
			signer, err := u.km.DeriveSigner(t.Context(), C, ref)
			require.NoError(t, err)
			sigma, err := signer.Sign([]byte("msg"))
			require.NoError(t, err)

			sig := &nym.Signature{}
			_, err = asn1.Unmarshal(sigma, sig)
			require.NoError(t, err)
			combinedNym := secretKeyNym(t, sig.Creator)
			for i, raw := range ais {
				ai, err := nym.DeserializeAuditInfo(raw)
				require.NoError(t, err)
				require.NotEqual(t, secretKeyNym(t, ai.IdemixSignature), combinedNym, "input [%d]", i)
			}

			// the credential proof binds the creator to C, and to no input owner
			d := u.km.backend.Deserializer
			_, err = d.DeserializeAgainstNymEID(sig.Creator, C)
			require.NoError(t, err)
			for i, owner := range owners {
				_, err = d.DeserializeAgainstNymEID(sig.Creator, owner)
				require.Error(t, err, "input [%d]", i)
			}
		})
	}
}

// TestCombinedSameEnrollmentIDOtherSecretKey checks that the same-owner signature requires the
// same enrollment ID, not the same secret key: two credentials of one enrollment ID, with
// different secret keys, can be combined. A single input already accepts both credentials.
func TestCombinedSameEnrollmentIDOtherSecretKey(t *testing.T) {
	curveID := math.BLS12_381_BBS_GURVY
	conf1 := loadDirConfig(ariesUserDir)(t)
	conf2 := newAriesUserConfig(t, conf1.Signer.EnrollmentId, "151")
	require.Equal(t, conf1.Signer.EnrollmentId, conf2.Signer.EnrollmentId)
	require.NotEqual(t, conf1.Signer.Sk, conf2.Signer.Sk)
	u1 := newSameOwnerUser(t, conf1, curveID)
	u2 := newSameOwnerUser(t, conf2, curveID)
	n1, n2 := u1.newNym(t), u2.newNym(t)
	msg := []byte("msg")

	// a single input of the second credential: the first credential signs for it. The
	// revocation handle nym must be of the signing credential.
	ai1, err := nym.DeserializeAuditInfo(n1.auditInfo)
	require.NoError(t, err)
	ai2, err := nym.DeserializeAuditInfo(n2.auditInfo)
	require.NoError(t, err)
	ai2.RhNymAuditData = ai1.RhNymAuditData
	ai2.Attributes = ai1.Attributes
	ref2, err := json.Marshal(ai2)
	require.NoError(t, err)
	desc, err := u1.km.Identity(t.Context(), ref2)
	require.NoError(t, err)
	require.Equal(t, n2.nymEID, []byte(desc.Identity))
	sigma, err := desc.Signer.Sign(msg)
	require.NoError(t, err)
	v, err := u1.km.DeserializeVerifier(t.Context(), n2.nymEID)
	require.NoError(t, err)
	require.NoError(t, v.Verify(msg, sigma))

	// both inputs: the credential of the first input signs for C
	for i, c := range []struct {
		signer *sameOwnerUser
		ops    []*nymOpening
	}{
		{u1, []*nymOpening{n1, n2}},
		{u2, []*nymOpening{n2, n1}},
	} {
		owners, ais := statementOf(c.ops)
		C, ref, err := CombinedReferenceAuditInfo(u1.curve, owners, ais, []byte("bind"))
		require.NoError(t, err)
		signer, err := c.signer.km.DeriveSigner(t.Context(), C, ref)
		require.NoError(t, err, "credential [%d]", i)
		sigma, err := signer.Sign(msg)
		require.NoError(t, err, "credential [%d]", i)
		v, err := u1.km.DeserializeVerifier(t.Context(), C)
		require.NoError(t, err)
		require.NoError(t, v.Verify(msg, sigma), "credential [%d]", i)
	}
}

// secretKeyNym returns the pseudonym of the secret key carried by a serialized idemix identity.
func secretKeyNym(t *testing.T, identity []byte) []byte {
	t.Helper()
	id := &config.SerializedIdemixIdentity{}
	require.NoError(t, proto.Unmarshal(identity, id))
	require.NotEmpty(t, id.NymPublicKey)

	return id.NymPublicKey
}

func ariesIssuerPublicKey(t *testing.T, curve *math.Curve, raw []byte) *aries.IssuerPublicKey {
	t.Helper()
	issuer := &aries.Issuer{Curve: curve}
	ipk, err := issuer.NewPublicKeyFromBytes(raw, ariesAttributeNames())
	require.NoError(t, err)
	k, ok := ipk.(*aries.IssuerPublicKey)
	require.True(t, ok)

	return k
}

func ariesAttributeNames() []string {
	return []string{imsp.AttributeNameOU, imsp.AttributeNameRole, imsp.AttributeNameEnrollmentId, imsp.AttributeNameRevocationHandle}
}

// newAriesUserConfig issues, with the test CA, a new credential with a fresh secret key.
func newAriesUserConfig(t *testing.T, enrollmentID, revocationHandle string) *crypto.Config {
	t.Helper()
	curve := math.Curves[math.BLS12_381_BBS_GURVY]
	isk, err := os.ReadFile(filepath.Join(ariesCADir, "ca", "IssuerSecretKey"))
	require.NoError(t, err)
	ipk, err := os.ReadFile(filepath.Join(ariesCADir, "ca", "IssuerPublicKey"))
	require.NoError(t, err)
	revRaw, err := os.ReadFile(filepath.Join(ariesCADir, "ca", "RevocationKey"))
	require.NoError(t, err)
	block, _ := pem.Decode(revRaw)
	require.NotNil(t, block)
	revKey, err := x509.ParseECPrivateKey(block.Bytes)
	require.NoError(t, err)

	signer, err := idemixca.GenerateSignerConfigAries(
		imsp.GetRoleMaskFromIdemixRole(imsp.ADMIN), "example.com", enrollmentID, revocationHandle,
		isk, ipk, revKey, curve,
	)
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "msp"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "user"), 0o750))
	for _, f := range []string{"IssuerPublicKey", "RevocationPublicKey"} {
		raw, err := os.ReadFile(filepath.Join(ariesUserDir, "msp", f))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "msp", f), raw, 0o600)) //nolint:gosec // test temp dir
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "user", "SignerConfig"), signer, 0o600)) //nolint:gosec // test temp dir
	conf, err := crypto.NewConfig(dir)
	require.NoError(t, err)

	return conf
}

// TestCombinedSignerOfFirstInputCredential checks the revocation handle rule with two local
// credentials of one enrollment ID. Only the credential of the first input derives the signer
// for C, and the node finds it whatever the registration order. One signature per input needs
// the credential of every input instead.
func TestCombinedSignerOfFirstInputCredential(t *testing.T) {
	curveID := math.BLS12_381_BBS_GURVY
	conf1 := loadDirConfig(ariesUserDir)(t)
	u1 := newSameOwnerUser(t, conf1, curveID)
	u2 := newSameOwnerUser(t, newAriesUserConfig(t, conf1.Signer.EnrollmentId, "151"), curveID)
	n1, n2 := u1.newNym(t), u2.newNym(t)
	owners, ais := statementOf([]*nymOpening{n1, n2})
	C, ref, err := CombinedReferenceAuditInfo(u1.curve, owners, ais, []byte("bind"))
	require.NoError(t, err)

	_, err = u2.km.DeriveSigner(t.Context(), C, ref)
	require.ErrorContains(t, err, "attribute supplied in metadata differs from signed")

	// the second credential is registered first: the node skips it
	m := deserializer.NewTypedSignerDeserializerMultiplex()
	for _, u := range []*sameOwnerUser{u2, u1} {
		m.AddTypedSignerDeserializer(IdentityType, &membership.TypedSignerDeserializer{KeyManager: u.km})
	}
	typedC, err := identity.WrapWithType(IdentityType, C)
	require.NoError(t, err)
	signer, err := m.DeriveSigner(t.Context(), typedC, ref)
	require.NoError(t, err)
	sigma, err := signer.Sign([]byte("msg"))
	require.NoError(t, err)
	v, err := u1.km.DeserializeVerifier(t.Context(), C)
	require.NoError(t, err)
	require.NoError(t, v.Verify([]byte("msg"), sigma))

	// one signature per input: the stored signer of an input needs the credential that made it
	for _, c := range []struct {
		u       *sameOwnerUser
		input   *nymOpening
		success bool
	}{
		{u1, n1, true},
		{u2, n2, true},
		{u2, n1, false},
		{u1, n2, false},
	} {
		store, ok := c.u.km.identityStoreService.(*mock.IdentityStoreService)
		require.True(t, ok)
		store.GetSignerInfoReturns(c.input.auditInfo, nil)
		_, err := c.u.km.DeserializeSigner(t.Context(), c.input.nymEID)
		if c.success {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
}
