/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package boolpolicy

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idbp "github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func wrapRawPolicy(t *testing.T, policy string, ids ...[]byte) []byte {
	t.Helper()
	pi := &idbp.PolicyIdentity{Policy: policy, Identities: ids}
	raw, err := pi.Serialize()
	require.NoError(t, err)
	typed, err := identity.WrapWithType(idbp.Policy, raw)
	require.NoError(t, err)

	return typed
}

func TestWallet_Nil(t *testing.T) {
	assert.Nil(t, Wallet(nil, nil))
}

func TestContainsPolicy(t *testing.T) {
	assert.False(t, containsPolicy(nil))
	assert.False(t, containsPolicy(&token2.UnspentToken{Owner: []byte("bad")}))
	assert.False(t, containsPolicy(&token2.UnspentToken{Owner: wrapRawPolicy(t, "NOT A POLICY", []byte("alice"))}))
	assert.True(t, containsPolicy(&token2.UnspentToken{Owner: wrapRawPolicy(t, "$0 OR $1", []byte("alice"), []byte("bob"))}))
}

func TestVerifyApprover(t *testing.T) {
	w := &OwnerWallet{}

	// Nil token and empty approver must be rejected.
	require.ErrorContains(t, w.VerifyApprover(nil, token.Identity("alice")), "token is nil")

	emptyComponentTok := &token2.UnspentToken{
		Owner: wrapRawPolicy(t, "$0 OR $1", []byte("alice"), []byte{}),
	}
	require.ErrorContains(t, w.VerifyApprover(emptyComponentTok, nil), "approver identity is empty")
	require.ErrorContains(t, w.VerifyApprover(emptyComponentTok, []byte{}), "approver identity is empty")

	// Unreferenced component index ($1 not in "$0") must be rejected.
	unreferencedTok := &token2.UnspentToken{
		Owner: wrapRawPolicy(t, "$0", []byte("attacker"), []byte("approver")),
	}
	require.ErrorContains(t, w.VerifyApprover(unreferencedTok, token.Identity("approver")), "not referenced in policy")

	// Invalid policy expression must be rejected.
	invalidPolicyTok := &token2.UnspentToken{
		Owner: wrapRawPolicy(t, "INVALID", []byte("approver")),
	}
	require.ErrorContains(t, w.VerifyApprover(invalidPolicyTok, token.Identity("approver")), "invalid policy expression")

	// Valid mandatory approver passes.
	validTok := &token2.UnspentToken{
		Owner: wrapRawPolicy(t, "$0 AND $1", []byte("alice"), []byte("approver")),
	}
	require.NoError(t, w.VerifyApprover(validTok, token.Identity("approver")))

	// Non-mandatory approver in OR policy must be rejected (policy bypass prevention).
	orTok := &token2.UnspentToken{
		Owner: wrapRawPolicy(t, "$0 OR $1", []byte("attacker"), []byte("approver")),
	}
	require.ErrorContains(t, w.VerifyApprover(orTok, token.Identity("approver")), "not required")

	// Out-of-range $N reference in policy must be rejected.
	oobTok := &token2.UnspentToken{
		Owner: wrapRawPolicy(t, "$0 AND $5", []byte("alice"), []byte("approver")),
	}
	require.ErrorContains(t, w.VerifyApprover(oobTok, token.Identity("approver")), "out-of-range")

	// WrapPolicyIdentity also rejects out-of-range $N at wrap time.
	_, err := idbp.WrapPolicyIdentity("$0 AND $5", []byte("alice"), []byte("approver"))
	require.ErrorContains(t, err, "out-of-range")
}

func TestRequestRecipientIdentity_RejectsOutOfRangeRef(t *testing.T) {
	_, err := RequestRecipientIdentity(nil, "$0 AND $2", []token.Identity{[]byte("a"), []byte("b")})
	require.ErrorContains(t, err, "out-of-range")
}

func TestRequestSpendView_RejectsUnsatisfyingPolicySignersAndZeroTimeout(t *testing.T) {
	owner := wrapRawPolicy(t, "$0 AND $1", []byte("alice"), []byte("bob"))
	tok := &token2.UnspentToken{Id: token2.ID{TxId: "tx1"}, Owner: owner}

	v := NewRequestSpendView(tok, ttx.WithPolicySigners(token.Identity("alice")))
	require.ErrorContains(t, v.err, "do not satisfy policy")

	v2 := NewRequestSpendView(tok).WithTimeout(0)
	assert.Equal(t, defaultSpendRequestTimeout, v2.timeout)
}

func TestEscrowAuth_IsMine_NestedPolicyIdentity(t *testing.T) {
	ws := &fakeWalletService{wallets: map[string]driver.OwnerWallet{
		"alice": &fakeOwnerWallet{id: "wa"},
	}}
	auth := NewEscrowAuth(ws)
	inner := wrapRawPolicy(t, "$0 OR $1", []byte("alice"), []byte("bob"))
	outer := wrapRawPolicy(t, "$0 AND $1", inner, []byte("carol"))

	_, ids, mine := auth.IsMine(t.Context(), &token2.Token{Owner: outer})
	assert.True(t, mine)
	assert.Equal(t, []string{"policywa"}, ids)
}

type fakeWalletService struct {
	driver.WalletService
	wallets map[string]driver.OwnerWallet
}

func (f *fakeWalletService) OwnerWallet(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
	b, ok := driver.AsIdentity(id)
	if !ok {
		return nil, errors.New("not found")
	}
	w, exists := f.wallets[string(b)]
	if !exists {
		return nil, errors.New("not found")
	}

	return w, nil
}

type fakeOwnerWallet struct {
	driver.OwnerWallet
	id string
}

func (f *fakeOwnerWallet) ID() string { return f.id }

func TestEscrowAuth_IsMine_Hardening(t *testing.T) {
	ws := &fakeWalletService{wallets: map[string]driver.OwnerWallet{
		"victim":   &fakeOwnerWallet{id: "wv"},
		"victim-1": &fakeOwnerWallet{id: "wv"},
		"victim-2": &fakeOwnerWallet{id: "wv"},
		"victim-3": &fakeOwnerWallet{id: "wv"},
	}}
	auth := NewEscrowAuth(ws)

	// Invalid policy is never mine.
	_, ids, mine := auth.IsMine(t.Context(), &token2.Token{Owner: wrapRawPolicy(t, "INVALID", []byte("victim"))})
	assert.False(t, mine)
	assert.Empty(t, ids)

	// Unreferenced index ($1 not in "$0") is never mine.
	_, ids, mine = auth.IsMine(t.Context(), &token2.Token{Owner: wrapRawPolicy(t, "$0", []byte("attacker"), []byte("victim"))})
	assert.False(t, mine)
	assert.Empty(t, ids)

	// Duplicate component identities are rejected as unspendable (matching DeserializeVerifier).
	dupOwner := wrapRawPolicy(t, "$0 OR $1", []byte("victim"), []byte("victim"))
	_, ids, mine = auth.IsMine(t.Context(), &token2.Token{Owner: dupOwner})
	assert.False(t, mine)
	assert.Empty(t, ids)

	// Out-of-range $N is rejected as unspendable.
	oobOwner := wrapRawPolicy(t, "$0 AND $5", []byte("victim"), []byte("victim-1"))
	_, ids, mine = auth.IsMine(t.Context(), &token2.Token{Owner: oobOwner})
	assert.False(t, mine)
	assert.Empty(t, ids)

	// Distinct referenced identities belonging to the same wallet are deduplicated.
	multiOwner := wrapRawPolicy(t, "$0 OR $1 OR $2", []byte("victim-1"), []byte("victim-2"), []byte("victim-3"))
	_, ids, mine = auth.IsMine(t.Context(), &token2.Token{Owner: multiOwner})
	assert.True(t, mine)
	assert.Equal(t, []string{"policywv"}, ids)

	// Exceeding MaxIdentityComponents is rejected.
	limitedCtx := idriver.WithIdentityNestingLimits(t.Context(), 2, 2)
	_, ids, mine = auth.IsMine(limitedCtx, &token2.Token{Owner: multiOwner})
	assert.False(t, mine)
	assert.Empty(t, ids)
}

func TestRequestRecipientIdentity_Validation(t *testing.T) {
	_, err := RequestRecipientIdentity(nil, "$0 OR $1", nil)
	require.ErrorContains(t, err, "at least 1 party")

	_, err = RequestRecipientIdentity(nil, "", []token.Identity{[]byte("a"), []byte("b")})
	require.ErrorContains(t, err, "policy expression cannot be empty")

	_, err = RequestRecipientIdentity(nil, "INVALID", []token.Identity{[]byte("a"), []byte("b")})
	require.ErrorContains(t, err, "invalid policy expression")
}

func TestRequestSpendView_WithPolicySignersSubset(t *testing.T) {
	owner := wrapRawPolicy(t, "($0 AND $1) OR ($0 AND $2)", []byte("alice"), []byte("bob"), []byte("carol"))
	tok := &token2.UnspentToken{Id: token2.ID{TxId: "tx1"}, Owner: owner}

	v := NewRequestSpendView(tok, ttx.WithPolicySigners(token.Identity("alice"), token.Identity("bob")))
	require.NoError(t, v.err)
	require.Len(t, v.parties, 2)
	assert.Equal(t, []byte("alice"), []byte(v.parties[0]))
	assert.Equal(t, []byte("bob"), []byte(v.parties[1]))
}

func TestSpendResponse_JSONRoundTripWithError(t *testing.T) {
	orig := &SpendResponse{Err: "rejected by policy co-owner"}
	raw, err := json.Marshal(orig)
	require.NoError(t, err)

	var decoded SpendResponse
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, orig.Err, decoded.Err)
}

func TestNewFinalityView_NilTxDoesNotPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		assert.NotNil(t, NewFinalityView(nil))
	})
}

func TestTransactionLockAndSpend_Guards(t *testing.T) {
	tx := Wrap(&ttx.Transaction{})
	singleOwner, err := identity.WrapWithType(identity.Type(1), []byte("alice"))
	require.NoError(t, err)

	require.ErrorContains(t, tx.Lock(t.Context(), nil, "USD", 10, singleOwner), "not a valid policy identity")
	require.ErrorContains(t, tx.Spend(t.Context(), nil, nil, token.Identity("bob")), "unspent token is nil")
}
