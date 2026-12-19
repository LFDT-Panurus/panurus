/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc

import (
	"context"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/collections/iterators"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type sentFakeWalletService struct {
	driver.WalletService
	wallet driver.OwnerWallet
}

func (f *sentFakeWalletService) OwnerWallet(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
	if id != "alice" {
		return nil, errors.New("not found")
	}

	return f.wallet, nil
}

type sentFakeOwnerWallet struct {
	driver.OwnerWallet
	id string
}

func (f *sentFakeOwnerWallet) ID() string { return f.id }

type sentFakeQueryEngine struct {
	walletID string
	tokens   []*token2.UnspentToken
}

func (f *sentFakeQueryEngine) UnspentTokensIteratorBy(_ context.Context, id string, _ token2.Type) (driver.UnspentTokensIterator, error) {
	f.walletID = id

	return iterators.Slice(f.tokens), nil
}

// TestSentTokensIteratorIncludesExpired checks that the tokens DeleteClaimedSentTokens looks at
// include the expired ones: a token claimed before its deadline must still be cleaned up when the
// cleanup runs after the deadline.
func TestSentTokensIteratorIncludesExpired(t *testing.T) {
	wm := token.NewWalletManager(&sentFakeWalletService{wallet: &sentFakeOwnerWallet{id: "w1"}})
	wallet, err := wm.OwnerWallet(t.Context(), "alice")
	require.NoError(t, err)

	expired := makeFilterToken(t, &Script{Sender: []byte("s"), Recipient: []byte("r"), Deadline: time.Now().Add(-time.Hour)})
	expired.Id = token2.ID{TxId: "expired"}
	live := makeFilterToken(t, &Script{Sender: []byte("s"), Recipient: []byte("r"), Deadline: time.Now().Add(time.Hour)})
	live.Id = token2.ID{TxId: "live"}
	notHTLC := &token2.UnspentToken{Id: token2.ID{TxId: "plain"}, Owner: []byte("not-a-script"), Type: "USD", Quantity: "10"}

	qe := &sentFakeQueryEngine{tokens: []*token2.UnspentToken{expired, live, notHTLC}}
	w := &OwnerWallet{wallet: wallet, queryEngine: qe}

	it, err := w.sentTokensIterator(t.Context())
	require.NoError(t, err)
	got, err := iterators.ReadAllPointers(it)
	require.NoError(t, err)

	assert.Equal(t, "htlc.senderw1", qe.walletID)
	ids := make([]string, 0, len(got))
	for _, tok := range got {
		ids = append(ids, tok.Id.TxId)
	}
	assert.ElementsMatch(t, []string{"expired", "live"}, ids)

	// ListTokensAsSender, which DeleteClaimedSentTokens used before, skips the expired token
	it, err = w.ListTokensAsSender(t.Context())
	require.NoError(t, err)
	got, err = iterators.ReadAllPointers(it)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "live", got[0].Id.TxId)
}
