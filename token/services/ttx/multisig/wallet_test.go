/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package multisig

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	identityMultisig "github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWallet_Nil(t *testing.T) {
	assert.Nil(t, Wallet(nil, nil))
}

func TestContainsEscrow(t *testing.T) {
	nonMultisig, err := identity.WrapWithType(identity.Type(1), []byte("single-owner"))
	require.NoError(t, err)

	badMultisig, err := identity.WrapWithType(identityMultisig.Multisig, []byte("corrupt"))
	require.NoError(t, err)

	validMultisig, err := identityMultisig.WrapIdentities([]byte("alice"), []byte("bob"))
	require.NoError(t, err)

	assert.False(t, containsEscrow(&token2.UnspentToken{Owner: []byte("not-typed")}))
	assert.False(t, containsEscrow(&token2.UnspentToken{Owner: nonMultisig}))
	assert.False(t, containsEscrow(&token2.UnspentToken{Owner: badMultisig}))
	assert.True(t, containsEscrow(&token2.UnspentToken{Owner: validMultisig}))
}

func TestSpendResponse_JSONRoundTripWithError(t *testing.T) {
	orig := &SpendResponse{Err: "co-signer rejected spend"}
	raw, err := json.Marshal(orig)
	require.NoError(t, err)

	var decoded SpendResponse
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, orig.Err, decoded.Err)
}

func TestNewFinalityView_NilTxDoesNotPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		v := NewFinalityView(nil)
		assert.NotNil(t, v)
	})
}

func TestTransactionLock_RejectsNonMultisigRecipient(t *testing.T) {
	tx := Wrap(&ttx.Transaction{})
	singleOwner, err := identity.WrapWithType(identity.Type(1), []byte("alice"))
	require.NoError(t, err)

	err = tx.Lock(t.Context(), nil, "USD", 10, singleOwner)
	require.ErrorContains(t, err, "not a valid multisig identity")
}

func TestTransactionSpend_RejectsNilToken(t *testing.T) {
	tx := Wrap(&ttx.Transaction{})
	err := tx.Spend(t.Context(), nil, nil, token.Identity("bob"))
	require.ErrorContains(t, err, "unspent token is nil")
}

type fakeWalletService struct {
	driver.WalletService
	wallets map[string]driver.OwnerWallet
}

func (f *fakeWalletService) OwnerWallet(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
	b, ok := id.(driver.Identity)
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

func TestEscrowAuth_IsMine_DeduplicatesAndEnforcesComponentLimit(t *testing.T) {
	ws := &fakeWalletService{wallets: map[string]driver.OwnerWallet{
		"alice-1": &fakeOwnerWallet{id: "w1"},
		"alice-2": &fakeOwnerWallet{id: "w1"},
		"alice-3": &fakeOwnerWallet{id: "w1"},
	}}
	auth := NewEscrowAuth(ws)

	// Duplicate component identities are rejected as unspendable (matching DeserializeVerifier).
	dupMI := &identityMultisig.MultiIdentity{
		Identities: []driver.Identity{[]byte("alice-1"), []byte("alice-1")},
	}
	rawDup, err := dupMI.Serialize()
	require.NoError(t, err)
	dupOwner, err := identity.WrapWithType(identityMultisig.Multisig, rawDup)
	require.NoError(t, err)
	_, ids, mine := auth.IsMine(t.Context(), &token2.Token{Owner: dupOwner, Type: "USD", Quantity: "10"})
	assert.False(t, mine)
	assert.Empty(t, ids)

	// Distinct component identities belonging to the same wallet deduplicate wallet IDs.
	mi := &identityMultisig.MultiIdentity{
		Identities: []driver.Identity{[]byte("alice-1"), []byte("alice-2"), []byte("alice-3")},
	}
	rawMI, err := mi.Serialize()
	require.NoError(t, err)
	owner, err := identity.WrapWithType(identityMultisig.Multisig, rawMI)
	require.NoError(t, err)

	_, ids, mine = auth.IsMine(t.Context(), &token2.Token{Owner: owner, Type: "USD", Quantity: "10"})
	assert.True(t, mine)
	assert.Equal(t, []string{"escroww1"}, ids)

	// Exceeding MaxIdentityComponents must be rejected.
	limitedCtx := idriver.WithIdentityNestingLimits(t.Context(), 2, 2)
	_, ids, mine = auth.IsMine(limitedCtx, &token2.Token{Owner: owner, Type: "USD", Quantity: "10"})
	assert.False(t, mine)
	assert.Empty(t, ids)

	// Nested multisig composite identity is recognized within nesting bounds.
	innerMI := &identityMultisig.MultiIdentity{
		Identities: []driver.Identity{[]byte("alice-1"), []byte("bob")},
	}
	rawInner, err := innerMI.Serialize()
	require.NoError(t, err)
	innerOwner, err := identity.WrapWithType(identityMultisig.Multisig, rawInner)
	require.NoError(t, err)
	outerMI := &identityMultisig.MultiIdentity{
		Identities: []driver.Identity{innerOwner, []byte("carol")},
	}
	rawOuter, err := outerMI.Serialize()
	require.NoError(t, err)
	outerOwner, err := identity.WrapWithType(identityMultisig.Multisig, rawOuter)
	require.NoError(t, err)

	_, ids, mine = auth.IsMine(t.Context(), &token2.Token{Owner: outerOwner, Type: "USD", Quantity: "10"})
	assert.True(t, mine)
	assert.Equal(t, []string{"escroww1"}, ids)
}

func TestContainsEscrow_NilAndEmpty(t *testing.T) {
	assert.False(t, containsEscrow(nil))

	emptyMI, err := (&identityMultisig.MultiIdentity{}).Serialize()
	require.NoError(t, err)
	emptyOwner, err := identity.WrapWithType(identityMultisig.Multisig, emptyMI)
	require.NoError(t, err)
	assert.False(t, containsEscrow(&token2.UnspentToken{Owner: emptyOwner}))
}

func TestRequestSpendView_ZeroTimeoutUsesDefault(t *testing.T) {
	mi := &identityMultisig.MultiIdentity{
		Identities: []driver.Identity{[]byte("alice"), []byte("bob")},
	}
	rawMI, err := mi.Serialize()
	require.NoError(t, err)
	owner, err := identity.WrapWithType(identityMultisig.Multisig, rawMI)
	require.NoError(t, err)

	v := NewRequestSpendView(&token2.UnspentToken{Id: token2.ID{TxId: "tx1"}, Owner: owner}).WithTimeout(0)
	require.NoError(t, v.err)
	assert.Equal(t, defaultSpendRequestTimeout, v.timeout)
}
