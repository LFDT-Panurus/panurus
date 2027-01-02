/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package deserializer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/identity/deserializer"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	htlcidentity "github.com/LFDT-Panurus/panurus/token/services/identity/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/require"
)

const testPQIdemixType idriver.IdentityType = 99
const testLegacyType idriver.IdentityType = 98

// pqMatcher models a PQIdemix-style MatcherDeserializer implementing driver.SpendAuditMatcher:
// - auditInfo format: "<issuer>:<nymEID>:<rh>"
// - sig format: "sig:<rh>"
// - Match checks nymEID; MatchSpendIdentity requires non-empty sig and checks both nymEID and rh.
type pqMatcher struct {
	issuer string
}

func (p *pqMatcher) GetAuditInfoMatcher(_ context.Context, _ driver.Identity, auditInfo []byte) (driver.Matcher, error) {
	parts := bytes.Split(auditInfo, []byte(":"))
	if len(parts) != 3 || string(parts[0]) != p.issuer {
		return nil, errors.Errorf("invalid pq audit info for issuer [%s]", p.issuer)
	}

	return &pqStaticMatcher{expectedID: parts[1]}, nil
}

func (p *pqMatcher) MatchSpendIdentity(_ context.Context, id driver.Identity, auditInfo, sig []byte) error {
	if len(sig) == 0 {
		return errors.New("spend signature is required for pqidemix")
	}
	parts := bytes.Split(auditInfo, []byte(":"))
	if len(parts) != 3 || string(parts[0]) != p.issuer {
		return errors.Errorf("invalid pq audit info for issuer [%s]", p.issuer)
	}
	if !bytes.Equal(id, parts[1]) {
		return errors.New("pqidemix nymEID mismatch")
	}
	sigParts := bytes.Split(sig, []byte(":"))
	if len(sigParts) != 2 || string(sigParts[0]) != "sig" {
		return errors.New("malformed pqidemix signature")
	}
	if !bytes.Equal(sigParts[1], parts[2]) {
		return errors.Errorf("revocation handle mismatch: sig has [%s], auditInfo has [%s]", sigParts[1], parts[2])
	}

	return nil
}

type pqStaticMatcher struct{ expectedID []byte }

func (m *pqStaticMatcher) Match(_ context.Context, id []byte) error {
	if !bytes.Equal(id, m.expectedID) {
		return errors.New("nymEID mismatch")
	}

	return nil
}

type legacyMatcher struct{}

func (l *legacyMatcher) GetAuditInfoMatcher(_ context.Context, _ driver.Identity, auditInfo []byte) (driver.Matcher, error) {
	return &pqStaticMatcher{expectedID: auditInfo}, nil
}

func wrapID(t *testing.T, typ idriver.IdentityType, raw []byte) driver.Identity {
	t.Helper()
	b, err := identity.WrapWithType(typ, raw)
	require.NoError(t, err)

	return b
}

func newTestMultiplex() *deserializer.TypedVerifierDeserializerMultiplex {
	mux := deserializer.NewTypedVerifierDeserializerMultiplex()
	mux.AddTypedVerifierDeserializer(testPQIdemixType, deserializer.NewTypedIdentityVerifierDeserializer(nil, &pqMatcher{issuer: "iss1"}))
	mux.AddTypedVerifierDeserializer(testPQIdemixType, deserializer.NewTypedIdentityVerifierDeserializer(nil, &pqMatcher{issuer: "iss2"}))
	mux.AddTypedVerifierDeserializer(testLegacyType, deserializer.NewTypedIdentityVerifierDeserializer(nil, &legacyMatcher{}))
	mux.AddTypedVerifierDeserializer(multisig.Multisig, multisig.NewTypedIdentityDeserializer(mux, mux))
	mux.AddTypedVerifierDeserializer(boolpolicy.Policy, boolpolicy.NewTypedIdentityDeserializer(mux, mux))
	mux.AddTypedVerifierDeserializer(htlcidentity.ScriptType, htlcidentity.NewTypedIdentityDeserializer(mux))

	return mux
}

func TestTypedVerifierDeserializerMultiplex_MatchSpendIdentity(t *testing.T) {
	ctx := t.Context()
	mux := newTestMultiplex()

	pqID := wrapID(t, testPQIdemixType, []byte("nymEID-1"))
	legacyID := wrapID(t, testLegacyType, []byte("x509-alice"))

	t.Run("accepts matching sig.NymRH and auditInfo.NymRH", func(t *testing.T) {
		require.NoError(t, mux.MatchSpendIdentity(ctx, pqID, []byte("iss1:nymEID-1:rh2"), []byte("sig:rh2")))
	})

	t.Run("tries second issuer in multiplex (multi-issuer)", func(t *testing.T) {
		require.NoError(t, mux.MatchSpendIdentity(ctx, pqID, []byte("iss2:nymEID-1:rh2"), []byte("sig:rh2")))
	})

	t.Run("rejects revocation bypass (sig.NymRH != auditInfo.NymRH)", func(t *testing.T) {
		err := mux.MatchSpendIdentity(ctx, pqID, []byte("iss1:nymEID-1:rh2"), []byte("sig:rh1-revoked"))
		require.Error(t, err)
		require.ErrorContains(t, err, "revocation handle mismatch")
	})

	t.Run("fails closed when signature is empty for SpendAuditMatcher", func(t *testing.T) {
		err := mux.MatchSpendIdentity(ctx, pqID, []byte("iss1:nymEID-1:rh2"), nil)
		require.Error(t, err)
		require.ErrorContains(t, err, "spend signature is required")
	})

	t.Run("falls back to MatchIdentity for legacy identity without SpendAuditMatcher", func(t *testing.T) {
		require.NoError(t, mux.MatchSpendIdentity(ctx, legacyID, []byte("x509-alice"), nil))
		require.Error(t, mux.MatchSpendIdentity(ctx, legacyID, []byte("x509-bob"), nil))
	})

	t.Run("HasSpendAuditMatcher distinguishes native SpendAuditMatcher from fallback", func(t *testing.T) {
		require.True(t, mux.HasSpendAuditMatcher(pqID))
		require.False(t, mux.HasSpendAuditMatcher(legacyID))
	})
}

func TestComposite_Multisig_MatchSpendIdentity(t *testing.T) {
	ctx := t.Context()
	mux := newTestMultiplex()

	pqID := wrapID(t, testPQIdemixType, []byte("nymEID-1"))
	legacyID := wrapID(t, testLegacyType, []byte("x509-alice"))

	msID, err := multisig.WrapIdentities(pqID, legacyID)
	require.NoError(t, err)

	aiBytes, err := (&multisig.AuditInfo{
		IdentityAuditInfos: []multisig.IdentityAuditInfo{
			{AuditInfo: []byte("iss1:nymEID-1:rh2")},
			{AuditInfo: []byte("x509-alice")},
		},
	}).Bytes()
	require.NoError(t, err)

	validSig, err := (&multisig.MultiSignature{Signatures: [][]byte{[]byte("sig:rh2"), []byte("x509-sig")}}).Bytes()
	require.NoError(t, err)
	require.NoError(t, mux.MatchSpendIdentity(ctx, msID, aiBytes, validSig))

	badSig, err := (&multisig.MultiSignature{Signatures: [][]byte{[]byte("sig:rh1-revoked"), []byte("x509-sig")}}).Bytes()
	require.NoError(t, err)
	require.ErrorContains(t, mux.MatchSpendIdentity(ctx, msID, aiBytes, badSig), "revocation handle mismatch")

	// Empty signature fails closed because one member implements SpendAuditMatcher.
	require.ErrorContains(t, mux.MatchSpendIdentity(ctx, msID, aiBytes, nil), "spend signature is required")

	// Non-empty MultiSignature with an empty member slot is rejected.
	emptyMemberSig, err := (&multisig.MultiSignature{Signatures: [][]byte{[]byte("sig:rh2"), nil}}).Bytes()
	require.NoError(t, err)
	require.ErrorContains(t, mux.MatchSpendIdentity(ctx, msID, aiBytes, emptyMemberSig), "multisig signature at index [1] is empty")
}

func TestComposite_BoolPolicy_MatchSpendIdentity(t *testing.T) {
	ctx := t.Context()
	mux := newTestMultiplex()

	pqID := wrapID(t, testPQIdemixType, []byte("nymEID-1"))
	legacyID := wrapID(t, testLegacyType, []byte("x509-alice"))

	policyID, err := boolpolicy.WrapPolicyIdentity("$0 OR $1", pqID, legacyID)
	require.NoError(t, err)

	aiBytes, err := (&boolpolicy.AuditInfo{
		IdentityAuditInfos: []boolpolicy.IdentityAuditInfo{
			{AuditInfo: []byte("iss1:nymEID-1:rh2")},
			{AuditInfo: []byte("x509-alice")},
		},
	}).Bytes()
	require.NoError(t, err)

	// Branch 0 (pqID) signs, branch 1 (legacyID) is nil (non-signing OR branch).
	sigPQ, err := (&boolpolicy.PolicySignature{Signatures: [][]byte{[]byte("sig:rh2"), nil}}).Bytes()
	require.NoError(t, err)
	require.NoError(t, mux.MatchSpendIdentity(ctx, policyID, aiBytes, sigPQ))

	// Branch 1 (legacyID) signs, branch 0 (pqID) is nil (non-signing OR branch) -> succeeds via MatchIdentity on branch 0.
	sigLegacy, err := (&boolpolicy.PolicySignature{Signatures: [][]byte{nil, []byte("x509-sig")}}).Bytes()
	require.NoError(t, err)
	require.NoError(t, mux.MatchSpendIdentity(ctx, policyID, aiBytes, sigLegacy))

	// Revocation bypass on signing branch 0 is rejected.
	sigRevoked, err := (&boolpolicy.PolicySignature{Signatures: [][]byte{[]byte("sig:rh1-revoked"), nil}}).Bytes()
	require.NoError(t, err)
	require.ErrorContains(t, mux.MatchSpendIdentity(ctx, policyID, aiBytes, sigRevoked), "revocation handle mismatch")

	// Empty overall signature fails closed because branch 0 implements SpendAuditMatcher.
	require.ErrorContains(t, mux.MatchSpendIdentity(ctx, policyID, aiBytes, nil), "spend signature is required")

	// Non-empty PolicySignature with all-empty slots does not satisfy the policy and is rejected.
	allEmptySig, err := (&boolpolicy.PolicySignature{Signatures: [][]byte{nil, nil}}).Bytes()
	require.NoError(t, err)
	require.ErrorContains(t, mux.MatchSpendIdentity(ctx, policyID, aiBytes, allEmptySig), "policy signature slots do not satisfy policy")

	// AND policy rejects a PolicySignature missing an AND-required PQIdemix component.
	andPolicyID, err := boolpolicy.WrapPolicyIdentity("$0 AND $1", pqID, legacyID)
	require.NoError(t, err)
	require.ErrorContains(t, mux.MatchSpendIdentity(ctx, andPolicyID, aiBytes, sigLegacy), "policy signature slots do not satisfy policy")
}

func TestComposite_HTLC_MatchSpendIdentity(t *testing.T) {
	mux := newTestMultiplex()

	senderID := wrapID(t, testPQIdemixType, []byte("nymEID-sender"))
	recipientID := wrapID(t, testPQIdemixType, []byte("nymEID-recipient"))
	deadline := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	script := &htlc.Script{
		Sender:    view.Identity(senderID),
		Recipient: view.Identity(recipientID),
		Deadline:  deadline,
	}
	scriptRaw, err := json.Marshal(script)
	require.NoError(t, err)
	htlcOwner := wrapID(t, htlcidentity.ScriptType, scriptRaw)

	scriptInfoRaw, err := json.Marshal(&htlcidentity.ScriptInfo{
		Sender:    []byte("iss1:nymEID-sender:rh-sender"),
		Recipient: []byte("iss1:nymEID-recipient:rh-recipient"),
	})
	require.NoError(t, err)

	t.Run("claim before deadline checks recipient spend sig", func(t *testing.T) {
		ctx := htlc.WithValidationTime(t.Context(), deadline.Add(-time.Minute))
		claimSig, err := json.Marshal(&htlc.ClaimSignature{
			RecipientSignature: []byte("sig:rh-recipient"),
			Preimage:           []byte("secret"),
		})
		require.NoError(t, err)
		require.NoError(t, mux.MatchSpendIdentity(ctx, htlcOwner, scriptInfoRaw, claimSig))

		badClaimSig, err := json.Marshal(&htlc.ClaimSignature{
			RecipientSignature: []byte("sig:rh-revoked"),
			Preimage:           []byte("secret"),
		})
		require.NoError(t, err)
		require.ErrorContains(t, mux.MatchSpendIdentity(ctx, htlcOwner, scriptInfoRaw, badClaimSig), "revocation handle mismatch")
	})

	t.Run("reclaim after deadline checks sender spend sig", func(t *testing.T) {
		ctx := htlc.WithValidationTime(t.Context(), deadline.Add(time.Minute))
		require.NoError(t, mux.MatchSpendIdentity(ctx, htlcOwner, scriptInfoRaw, []byte("sig:rh-sender")))
		require.ErrorContains(t, mux.MatchSpendIdentity(ctx, htlcOwner, scriptInfoRaw, []byte("sig:rh-revoked")), "revocation handle mismatch")
	})

	t.Run("empty signature fails closed", func(t *testing.T) {
		ctx := htlc.WithValidationTime(t.Context(), deadline.Add(-time.Minute))
		require.ErrorContains(t, mux.MatchSpendIdentity(ctx, htlcOwner, scriptInfoRaw, nil), "spend signature is required")
	})
}
