/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/json"
	"math/big"
	"testing"

	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/keys"
)

// FuzzEndorseResponseDecode fuzzes the JSON decode of an EndorseResponse plus the initiator-side
// checks Collect runs on it (initiator.go:154-166): Error(), then, on success, bind and the EIP-712
// digest, both of which touch resp.Delta directly.
//
// A response crosses the wire from an endorser the initiator does not otherwise trust to have
// behaved: it can be buggy, compromised, or byzantine, and Collect must survive whatever bytes come
// back. The property under test is Error()'s own documented guarantee - "a reply carrying a signature
// but no delta is a failure too" - which is what makes it safe for bind and Digest to dereference
// resp.Delta unconditionally once Error() is nil. Fuzzing is what would have caught it if that guard
// were ever weakened: JSON round-trips easily produce a signature with a null delta, exactly the
// shape the guard exists for.
func FuzzEndorseResponseDecode(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"err":"declined"}`))
	f.Add([]byte(`{"signature":"AQIDBA=="}`))                      // signature, no delta: must be a failure
	f.Add([]byte(`{"delta":null,"signature":"AQIDBA=="}`))         // explicit null delta with a signature
	f.Add([]byte(`{"delta":{},"signature":"AQIDBA=="}`))           // zero-value delta with a signature
	f.Add([]byte(`{"delta":{"IsSetup":true},"signature":"AQ=="}`)) // malformed delta (IsSetup without params)
	f.Add([]byte(``))
	f.Add([]byte(`not json at all`))

	var anchor [keys.AnchorLength]byte
	domain := eip712.Domain{ChainID: big.NewInt(31337), VerifyingContract: client.Address{}}

	f.Fuzz(func(t *testing.T, raw []byte) {
		var resp EndorseResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			return
		}

		if err := resp.Error(); err != nil {
			// Error() itself must not have needed a non-nil Delta to reach this verdict; nothing else
			// to check on the failure path.
			return
		}

		// Error() is nil, so its own contract guarantees resp.Delta is non-nil: verify that, then
		// exercise exactly what Collect does next.
		if resp.Delta == nil {
			t.Fatalf("EndorseResponse.Error() returned nil for a response with no delta")
		}

		i := &Initiator{request: &EndorseRequest{}}
		if err := i.bind(anchor, resp.Delta); err != nil {
			return
		}
		_ = eip712.Digest(domain, resp.Delta)
	})
}

// FuzzSetupDeltaBuild fuzzes SetupDeltaFactory.Build, which takes the new public parameters and the
// anchor straight from an EndorseRequest sent by a remote peer. Whatever those bytes are, Build must
// return an error or a well-formed setup delta carrying exactly the parameters it was given.
func FuzzSetupDeltaBuild(f *testing.F) {
	f.Add([]byte("new-pp"), anchorHex(0xC1), []byte("current-pp"))
	f.Add([]byte("new-pp"), anchorHex(0xC1), []byte(nil)) // empty on-chain baseline
	f.Add([]byte(nil), anchorHex(0xC1), []byte("current-pp"))
	f.Add([]byte("new-pp"), "", []byte("current-pp"))
	f.Add([]byte("new-pp"), "not-hex", []byte("current-pp"))
	f.Add([]byte("new-pp"), anchorHex(0xC1)[:10], []byte("current-pp"))

	f.Fuzz(func(t *testing.T, newPP []byte, anchor string, currentPP []byte) {
		factory := NewSetupDeltaFactory(&fakePPValidator{pp: &fakePublicParameters{}}, &fakePP{raw: currentPP}, testDomain(), nil)

		delta, err := factory.Build(context.Background(), &EndorseRequest{
			Kind: KindSetup, PublicParamsRaw: newPP, TMSID: testTMSID(), Anchor: anchor,
		})
		if err != nil {
			return
		}
		if !delta.IsSetup || string(delta.SetupParameters) != string(newPP) {
			t.Fatalf("Build returned a delta that is not a setup of the requested parameters")
		}
	})
}

// funcPPValidator unmarshals through a function.
type funcPPValidator func(raw []byte) (tdriver.PublicParameters, error)

func (f funcPPValidator) PublicParametersFromBytes(raw []byte) (tdriver.PublicParameters, error) {
	return f(raw)
}

// FuzzSetupAuthorization fuzzes the check that a current issuer authorized a public-parameters update.
// The signer, the signature and the new parameters are chosen by the requester. Whatever they are,
// Build may return a delta only when the signer is the chain's issuer and its signature verifies over
// SetupAuthorizationMessage of exactly these parameters.
func FuzzSetupAuthorization(f *testing.F) {
	// Coordinator and workers must use the same issuer so shared corpus entries pass membership
	// checks and reach signature verification. Scalar 1 is a public, test-only P-256 key.
	var scalar [32]byte
	scalar[31] = 1
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), scalar[:])
	if err != nil {
		f.Fatal(err)
	}
	id, err := priv.PublicKey.Bytes()
	if err != nil {
		f.Fatal(err)
	}
	issuer := &ecdsaKey{priv: priv, id: id}
	currentRaw := []byte(testPPRaw)
	validSig := func(next []byte) []byte {
		sig, err := issuer.Sign(SetupAuthorizationMessage(testDomain(), testPPVer, currentRaw, next))
		if err != nil {
			f.Fatal(err)
		}

		return sig
	}
	next := []byte("new-pp")

	f.Add([]byte(issuer.id), validSig(next), next)
	f.Add([]byte(issuer.id), validSig([]byte("other")), next)
	f.Add([]byte(issuer.id), []byte(nil), next)
	f.Add([]byte(nil), []byte(nil), next)
	f.Add([]byte(nil), validSig(next), next)
	f.Add([]byte(issuer.id), validSig(next), []byte(testPPRaw))
	f.Add([]byte(issuer.id), validSig(next)[:8], next)
	f.Add([]byte("not-an-identity"), []byte("not-a-signature"), next)

	validator := funcPPValidator(func(raw []byte) (tdriver.PublicParameters, error) {
		if string(raw) == string(currentRaw) {
			return &issuerPP{issuers: []tdriver.Identity{issuer.id}}, nil
		}

		return &issuerPP{}, nil
	})
	factory := NewSetupDeltaFactory(validator, &fakePP{raw: currentRaw, version: testPPVer}, testDomain(),
		func() (IssuerVerifierProvider, error) { return derivedVerifiers{}, nil })

	// Pin the valid seed's precondition in every process before fuzzing its mutations.
	if _, err := factory.Build(context.Background(), &EndorseRequest{
		Kind: KindSetup, PublicParamsRaw: next, TMSID: testTMSID(), Anchor: anchorHex(0xC1),
		SetupAuthorization: &SetupAuthorization{Signer: issuer.id, Signature: validSig(next)},
	}); err != nil {
		f.Fatalf("valid setup authorization seed rejected: %v", err)
	}

	f.Fuzz(func(t *testing.T, signer, sig, newPP []byte) {
		delta, err := factory.Build(context.Background(), &EndorseRequest{
			Kind: KindSetup, PublicParamsRaw: newPP, TMSID: testTMSID(), Anchor: anchorHex(0xC1),
			SetupAuthorization: &SetupAuthorization{Signer: signer, Signature: sig},
		})
		if err != nil {
			return
		}
		verifier, verr := derivedVerifiers{}.IssuerVerifier(context.Background(), signer)
		if verr != nil ||
			bytes.Equal(newPP, currentRaw) ||
			string(signer) != string(issuer.id) ||
			verifier.Verify(SetupAuthorizationMessage(testDomain(), testPPVer, currentRaw, newPP), sig) != nil ||
			string(delta.SetupParameters) != string(newPP) {
			t.Fatalf("Build endorsed an update that the current issuer did not authorize")
		}
	})
}
