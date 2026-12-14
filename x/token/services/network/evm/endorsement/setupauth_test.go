/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"math/big"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	token2 "github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
)

// --- doubles -------------------------------------------------------------------------------------

// ecdsaKey is a real signing key. Its identity is its marshalled public key, and a verifier is derived
// from the identity alone, like the deserializer of a real token driver does.
type ecdsaKey struct {
	priv *ecdsa.PrivateKey
	id   token2.Identity
}

func newECDSAKey(tb testing.TB) *ecdsaKey {
	tb.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(tb, err)
	id, err := priv.PublicKey.Bytes()
	require.NoError(tb, err)

	return &ecdsaKey{priv: priv, id: id}
}

func (k *ecdsaKey) Sign(msg []byte) ([]byte, error) {
	h := sha256.Sum256(msg)

	return ecdsa.SignASN1(rand.Reader, k.priv, h[:])
}

type ecdsaVerifier struct{ pub *ecdsa.PublicKey }

func (v ecdsaVerifier) Verify(msg, sig []byte) error {
	h := sha256.Sum256(msg)
	if !ecdsa.VerifyASN1(v.pub, h[:], sig) {
		return errors.New("invalid signature")
	}

	return nil
}

// derivedVerifiers builds the verifier from the identity bytes, for any identity.
type derivedVerifiers struct{}

func (derivedVerifiers) IssuerVerifier(_ context.Context, id token2.Identity) (token2.Verifier, error) {
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), id)
	if err != nil {
		return nil, errors.Wrap(err, "not an identity")
	}

	return ecdsaVerifier{pub: pub}, nil
}

// issuerPP is public parameters that are valid and declare the given issuers.
type issuerPP struct {
	tdriver.PublicParameters
	issuers []tdriver.Identity
}

func (p *issuerPP) Validate() error                          { return nil }
func (p *issuerPP) Issuers() []tdriver.Identity              { return p.issuers }
func (p *issuerPP) GraphHiding() bool                        { return false }
func (p *issuerPP) TokenDriverName() tdriver.TokenDriverName { return "" }

// mapPPValidator unmarshals raw bytes to the public parameters registered for them.
type mapPPValidator map[string]tdriver.PublicParameters

func (m mapPPValidator) PublicParametersFromBytes(raw []byte) (tdriver.PublicParameters, error) {
	pp, ok := m[string(raw)]
	if !ok {
		return nil, errors.New("unknown public parameters")
	}

	return pp, nil
}

// --- fixture -------------------------------------------------------------------------------------

// setupFixture is a chain that holds currentRaw, whose issuer is issuer, and an attacker that wants to
// replace it with newRaw, which names the attacker as the issuer.
type setupFixture struct {
	issuer, attacker *ecdsaKey
	currentRaw       []byte
	newRaw           []byte
	validator        mapPPValidator
	chain            *fakePP
}

func newSetupFixture(t *testing.T) *setupFixture {
	t.Helper()
	f := &setupFixture{
		issuer:     newECDSAKey(t),
		attacker:   newECDSAKey(t),
		currentRaw: []byte(testPPRaw),
		newRaw:     []byte("attacker-public-parameters"),
	}
	f.validator = mapPPValidator{
		string(f.currentRaw): &issuerPP{issuers: []tdriver.Identity{f.issuer.id}},
		string(f.newRaw):     &issuerPP{issuers: []tdriver.Identity{f.attacker.id}},
	}
	f.chain = &fakePP{raw: f.currentRaw, version: testPPVer}

	return f
}

func (f *setupFixture) factory() *SetupDeltaFactory {
	return NewSetupDeltaFactory(f.validator, f.chain, testDomain(), func() (IssuerVerifierProvider, error) {
		return derivedVerifiers{}, nil
	})
}

func (f *setupFixture) request(auth *SetupAuthorization) *EndorseRequest {
	return &EndorseRequest{
		Kind: KindSetup, PublicParamsRaw: f.newRaw, TMSID: testTMSID(), Anchor: anchorHex(0xC1), SetupAuthorization: auth,
	}
}

// sign returns key's authorization of the replacement of current by next on domain.
func sign(t *testing.T, key *ecdsaKey, domain eip712.Domain, version uint64, current, next []byte) *SetupAuthorization {
	t.Helper()
	sig, err := key.Sign(SetupAuthorizationMessage(domain, version, current, next))
	require.NoError(t, err)

	return &SetupAuthorization{Signer: key.id, Signature: sig}
}

func (f *setupFixture) authorizedBy(t *testing.T, key *ecdsaKey) *SetupAuthorization {
	t.Helper()

	return sign(t, key, testDomain(), testPPVer, f.currentRaw, f.newRaw)
}

func requireRefused(t *testing.T, factory *SetupDeltaFactory, req *EndorseRequest, target error) {
	t.Helper()
	delta, err := factory.Build(t.Context(), req)
	require.Error(t, err)
	if target != nil {
		require.ErrorIs(t, err, target)
	}
	assert.Nil(t, delta, "a refused update must produce no delta to sign")
}

// --- the advisory: a non-issuer must not be able to rotate the parameters ----------------------------

// TestSetupAttackWithoutAuthorizationIsRefused is the advisory's attack at the factory: the requester
// names itself issuer and auditor in the new parameters and sends no issuer authorization.
func TestSetupAttackWithoutAuthorizationIsRefused(t *testing.T) {
	f := newSetupFixture(t)
	requireRefused(t, f.factory(), f.request(nil), ErrSetupUnauthorized)
}

// TestSetupAttackSignedByTheAttackerIsRefused: the attacker authorizes its own update with its own,
// valid, key. The signature is correct, but the key is not an issuer of the chain's parameters.
func TestSetupAttackSignedByTheAttackerIsRefused(t *testing.T) {
	f := newSetupFixture(t)
	requireRefused(t, f.factory(), f.request(f.authorizedBy(t, f.attacker)), ErrSetupUnauthorized)
}

// TestSetupAttackNamingItselfInTheNewParametersIsRefused: the new parameters name the attacker as the
// issuer. The new parameters must not authorize themselves, only the current ones may.
func TestSetupAttackNamingItselfInTheNewParametersIsRefused(t *testing.T) {
	f := newSetupFixture(t)
	require.Contains(t, f.validator[string(f.newRaw)].Issuers(), f.attacker.id)
	requireRefused(t, f.factory(), f.request(f.authorizedBy(t, f.attacker)), ErrSetupUnauthorized)
}

// TestSetupAttackClaimingAnIssuerIdentityIsRefused: the attacker names the real issuer as the signer
// but signs with its own key.
func TestSetupAttackClaimingAnIssuerIdentityIsRefused(t *testing.T) {
	f := newSetupFixture(t)
	auth := f.authorizedBy(t, f.attacker)
	auth.Signer = f.issuer.id
	requireRefused(t, f.factory(), f.request(auth), ErrSetupUnauthorized)
}

// --- the fix: an update authorized by a current issuer is endorsed --------------------------------------

// TestSetupAuthorizedByACurrentIssuerIsEndorsed is the control: the honest rotation still works, and
// the delta keeps its optimistic-concurrency baseline on the current parameters.
func TestSetupAuthorizedByACurrentIssuerIsEndorsed(t *testing.T) {
	f := newSetupFixture(t)
	delta, err := f.factory().Build(t.Context(), f.request(f.authorizedBy(t, f.issuer)))
	require.NoError(t, err)
	require.NotNil(t, delta)
	assert.True(t, delta.IsSetup)
	assert.Equal(t, f.newRaw, delta.SetupParameters)
	assert.Equal(t, testPPVer, delta.PublicParamsVersion)
}

// TestSetupAuthorizedByAnyOfSeveralIssuers: every issuer listed by the current parameters may
// authorize, not only the first.
func TestSetupAuthorizedByAnyOfSeveralIssuers(t *testing.T) {
	f := newSetupFixture(t)
	second := newECDSAKey(t)
	f.validator[string(f.currentRaw)] = &issuerPP{issuers: []tdriver.Identity{f.issuer.id, second.id}}

	_, err := f.factory().Build(t.Context(), f.request(f.authorizedBy(t, second)))
	require.NoError(t, err)
}

// --- the authorization is bound to what it authorizes ---------------------------------------------------

func TestSetupAuthorizationOfOtherParametersIsRefused(t *testing.T) {
	f := newSetupFixture(t)
	auth := sign(t, f.issuer, testDomain(), testPPVer, f.currentRaw, []byte("what-the-issuer-really-approved"))
	requireRefused(t, f.factory(), f.request(auth), ErrSetupUnauthorized)
}

// TestSetupAuthorizationIsNotReplayableAfterTheParametersChange: an issuer authorized replacing A by B.
// After the chain moved on to C, the same authorization must not roll the chain to B.
func TestSetupAuthorizationIsNotReplayableAfterTheParametersChange(t *testing.T) {
	f := newSetupFixture(t)
	auth := f.authorizedBy(t, f.issuer)

	f.chain.raw = []byte("parameters-after-another-update")
	f.validator[string(f.chain.raw)] = &issuerPP{issuers: []tdriver.Identity{f.issuer.id}}
	requireRefused(t, f.factory(), f.request(auth), ErrSetupUnauthorized)
}

func TestSetupAuthorizationIsNotReplayableOnAnotherTokenState(t *testing.T) {
	f := newSetupFixture(t)
	other := testDomain()
	other.VerifyingContract = addr(0x98)
	requireRefused(t, f.factory(), f.request(sign(t, f.issuer, other, testPPVer, f.currentRaw, f.newRaw)), ErrSetupUnauthorized)

	other = testDomain()
	other.ChainID = big.NewInt(1)
	requireRefused(t, f.factory(), f.request(sign(t, f.issuer, other, testPPVer, f.currentRaw, f.newRaw)), ErrSetupUnauthorized)
}

func TestSetupAuthorizationWithGarbageSignatureIsRefused(t *testing.T) {
	f := newSetupFixture(t)
	for name, sig := range map[string][]byte{
		"zeros":     make([]byte, 70),
		"one byte":  {0x01},
		"truncated": f.authorizedBy(t, f.issuer).Signature[:10],
	} {
		t.Run(name, func(t *testing.T) {
			requireRefused(t, f.factory(), f.request(&SetupAuthorization{Signer: f.issuer.id, Signature: sig}), ErrSetupUnauthorized)
		})
	}

	t.Run("flipped bit", func(t *testing.T) {
		auth := f.authorizedBy(t, f.issuer)
		auth.Signature[len(auth.Signature)-1] ^= 0x01
		requireRefused(t, f.factory(), f.request(auth), ErrSetupUnauthorized)
	})
}

// --- the rest of the advisory's fix list -----------------------------------------------------------------

// TestSetupIdenticalParametersAreRefused: resubmitting the current parameters would bump the version
// and revert every in-flight delta as stale. It is refused even with a valid authorization.
func TestSetupIdenticalParametersAreRefused(t *testing.T) {
	f := newSetupFixture(t)
	f.newRaw = f.currentRaw
	requireRefused(t, f.factory(), f.request(f.authorizedBy(t, f.issuer)), ErrValidation)
}

// TestSetupFailsClosed: whatever stops the endorser from checking the authorization, it refuses.
func TestSetupFailsClosed(t *testing.T) {
	f := newSetupFixture(t)
	auth := f.authorizedBy(t, f.issuer)
	req := f.request(auth)

	t.Run("current parameters declare no issuers", func(t *testing.T) {
		f.validator[string(f.currentRaw)] = &issuerPP{}
		defer func() { f.validator[string(f.currentRaw)] = &issuerPP{issuers: []tdriver.Identity{f.issuer.id}} }()
		requireRefused(t, f.factory(), req, ErrSetupUnauthorized)
	})
	t.Run("current parameters do not unmarshal", func(t *testing.T) {
		delete(f.validator, string(f.currentRaw))
		defer func() { f.validator[string(f.currentRaw)] = &issuerPP{issuers: []tdriver.Identity{f.issuer.id}} }()
		requireRefused(t, f.factory(), req, nil)
	})
	t.Run("current parameters unmarshal to nil", func(t *testing.T) {
		f.validator[string(f.currentRaw)] = nil
		defer func() { f.validator[string(f.currentRaw)] = &issuerPP{issuers: []tdriver.Identity{f.issuer.id}} }()
		requireRefused(t, f.factory(), req, nil)
	})
	t.Run("no verifier source", func(t *testing.T) {
		factory := NewSetupDeltaFactory(f.validator, f.chain, testDomain(), nil)
		requireRefused(t, factory, req, nil)
	})
	t.Run("verifier source fails", func(t *testing.T) {
		factory := NewSetupDeltaFactory(f.validator, f.chain, testDomain(), func() (IssuerVerifierProvider, error) {
			return nil, assert.AnError
		})
		requireRefused(t, factory, req, assert.AnError)
	})
	t.Run("verifier source is nil", func(t *testing.T) {
		factory := NewSetupDeltaFactory(f.validator, f.chain, testDomain(), func() (IssuerVerifierProvider, error) {
			return nil, nil
		})
		requireRefused(t, factory, req, nil)
	})
	t.Run("no verifier for the signer", func(t *testing.T) {
		bad := &SetupAuthorization{Signer: f.issuer.id, Signature: auth.Signature}
		factory := NewSetupDeltaFactory(f.validator, f.chain, testDomain(), func() (IssuerVerifierProvider, error) {
			return failingVerifiers{}, nil
		})
		requireRefused(t, factory, f.request(bad), assert.AnError)
	})
	t.Run("verifier for the signer is nil", func(t *testing.T) {
		bad := &SetupAuthorization{Signer: f.issuer.id, Signature: auth.Signature}
		factory := NewSetupDeltaFactory(f.validator, f.chain, testDomain(), func() (IssuerVerifierProvider, error) {
			return nilVerifiers{}, nil
		})
		requireRefused(t, factory, f.request(bad), nil)
	})
}

type failingVerifiers struct{}

func (failingVerifiers) IssuerVerifier(context.Context, token2.Identity) (token2.Verifier, error) {
	return nil, assert.AnError
}

type nilVerifiers struct{}

func (nilVerifiers) IssuerVerifier(context.Context, token2.Identity) (token2.Verifier, error) {
	return nil, nil
}

// TestSetupFirstTimeNeedsNoAuthorization: a TokenState that holds no parameters yet is waiting for its
// first setup. There is no issuer to ask, and the verifiers are never resolved.
func TestSetupFirstTimeNeedsNoAuthorization(t *testing.T) {
	f := newSetupFixture(t)
	f.chain.raw = nil
	f.chain.version = 0
	factory := NewSetupDeltaFactory(f.validator, f.chain, testDomain(), func() (IssuerVerifierProvider, error) {
		t.Fatal("a first-time setup must not resolve the issuer verifiers")

		return nil, nil
	})

	delta, err := factory.Build(t.Context(), f.request(nil))
	require.NoError(t, err)
	assert.True(t, delta.IsSetup)
	assert.Equal(t, f.newRaw, delta.SetupParameters)
}

// TestSetupChainReadFailureIsRefused: a failure to read the chain is surfaced, never treated as an
// empty chain, which would skip the authorization.
func TestSetupChainReadFailureIsRefused(t *testing.T) {
	f := newSetupFixture(t)
	f.chain.err = assert.AnError
	requireRefused(t, f.factory(), f.request(f.authorizedBy(t, f.issuer)), assert.AnError)
}

// --- the signed message ----------------------------------------------------------------------------------

func TestSetupAuthorizationMessage(t *testing.T) {
	cur, next := []byte("current"), []byte("next")
	const ver = uint64(3)
	base := SetupAuthorizationMessage(testDomain(), ver, cur, next)

	assert.Equal(t, base, SetupAuthorizationMessage(testDomain(), ver, cur, next), "deterministic")
	assert.Contains(t, string(base), setupAuthorizationLabel, "domain separated")
	assert.Len(t, base, len(setupAuthorizationLabel)+32+8+2*32)

	d := testDomain()
	d.ChainID = big.NewInt(2)
	assert.NotEqual(t, base, SetupAuthorizationMessage(d, ver, cur, next), "binds the chain")
	d = testDomain()
	d.VerifyingContract = addr(0x01)
	assert.NotEqual(t, base, SetupAuthorizationMessage(d, ver, cur, next), "binds the contract")
	assert.NotEqual(t, base, SetupAuthorizationMessage(testDomain(), ver+1, cur, next), "binds the version")
	assert.NotEqual(t, base, SetupAuthorizationMessage(testDomain(), ver, []byte("other"), next), "binds the current parameters")
	assert.NotEqual(t, base, SetupAuthorizationMessage(testDomain(), ver, cur, []byte("other")), "binds the new parameters")
	assert.NotEqual(t, base, SetupAuthorizationMessage(testDomain(), ver, next, cur), "current and new are not interchangeable")
}

// TestSetupAuthorizationIsNotReplayableAfterARoundTrip: the chain goes A to B and back to A. The bytes
// are the same as when the issuer authorized A to B, but the version is not, so the old authorization
// cannot push B again.
func TestSetupAuthorizationIsNotReplayableAfterARoundTrip(t *testing.T) {
	f := newSetupFixture(t)
	old := f.authorizedBy(t, f.issuer) // A (version testPPVer) to B

	f.chain.version = testPPVer + 2 // the chain is back on A's bytes, two updates later
	requireRefused(t, f.factory(), f.request(old), ErrSetupUnauthorized)

	fresh := sign(t, f.issuer, testDomain(), testPPVer+2, f.currentRaw, f.newRaw)
	_, err := f.factory().Build(t.Context(), f.request(fresh))
	require.NoError(t, err, "an authorization for the current version still works")
}
