/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	drivermock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/memory"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/LFDT-Panurus/panurus/token/services/ttx/finality"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/require"
)

// Regression tests for GHSA-wh8g-22f8-6cqm (payee side).
//
// A sender used to make the receiving node mark the receiver's own, unrelated token as spent in its
// token store, through an input token ID carried in the unsigned request metadata. The ledger was not
// affected. The forged request must now be rejected and the store left untouched. An honest payment
// must keep working. Real code: fabtoken/zkatdlog drivers, token.Request, tokens.Service over the
// in-memory SQL token store, finality.Commit, the ledger validator and the RWSet translator.
// Uses metadata_ids_harness_test.go.

type mapCache struct {
	mu sync.Mutex
	m  map[string]*tokens.CacheEntry
}

func (c *mapCache) Get(k string) (*tokens.CacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]

	return e, ok
}

func (c *mapCache) Add(k string, v *tokens.CacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
}

func (c *mapCache) Delete(k string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, k)
}

type staticTMSProvider struct{ ms *token.ManagementService }

func (p staticTMSProvider) GetManagementService(...token.ServiceOption) (*token.ManagementService, error) {
	return p.ms, nil
}

// ttxDBAdapter is the part of the ttx transaction DB that finality.Commit uses.
type ttxDBAdapter struct {
	store dbdriver.TokenTransactionStore
}

func (a *ttxDBAdapter) NewTransaction() (dbdriver.TransactionStoreTransaction, error) {
	return a.store.NewTransactionStoreTransaction()
}

func (a *ttxDBAdapter) GetTokenRequest(context.Context, string) ([]byte, error) {
	return nil, errors.New("not used")
}

func (a *ttxDBAdapter) SetStatus(context.Context, string, storage.TxStatus, string) error {
	return nil
}
func (a *ttxDBAdapter) NotifyStatus(context.Context, string, storage.TxStatus, string) {}

// partyWS returns a wallet service that owns the passed parties' identities in wallet walletID.
func partyWS(walletID string, owned []*fxParty, all []*fxParty) *drivermock.WalletService {
	ws := &drivermock.WalletService{}
	ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
		for _, p := range all {
			if p.id.Equal(id) {
				return p.auditInfo, nil
			}
		}

		return nil, errors.New("unknown")
	}
	ws.OwnerWalletStub = func(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
		var raw driver.Identity
		switch v := id.(type) {
		case driver.Identity:
			raw = v
		case []byte:
			raw = v
		case view.Identity:
			raw = driver.Identity(v)
		}
		if raw != nil {
			for _, p := range owned {
				if p.id.Equal(raw) {
					w := &drivermock.OwnerWallet{}
					w.IDReturns(walletID)

					return w, nil
				}
			}
		}

		return nil, errors.New("not mine")
	}
	ws.IssuerWalletReturns(nil, errors.New("not an issuer"))
	ws.AuditorWalletReturns(nil, errors.New("not an auditor"))

	return ws
}

type bobStore struct {
	tokens *tokens.Service
	ts     dbdriver.TokenStore
	ttx    *ttxDBAdapter
}

func (b *bobStore) unspent(t *testing.T, typ token2.Type) []string {
	t.Helper()
	it, err := b.ts.UnspentTokensIteratorBy(t.Context(), "bob-wallet", typ)
	require.NoError(t, err)
	defer it.Close()
	var res []string
	for {
		tok, err := it.Next()
		require.NoError(t, err)
		if tok == nil {
			return res
		}
		res = append(res, tok.Id.String())
	}
}

func (b *bobStore) dump(t *testing.T, label string) {
	t.Helper()
	it, err := b.ts.QueryTokenDetails(t.Context(), dbdriver.QueryTokenDetailsParams{IncludeDeleted: true})
	require.NoError(t, err)
	defer it.Close()
	for {
		d, err := it.Next()
		require.NoError(t, err)
		if d == nil {
			return
		}
		t.Logf("%s Bob's token store row: %s:%d %s %s owner-eid=%q spent=%v spentBy=%s", label, d.TxID[:8], d.Index, d.Amount, d.Type, d.OwnerEnrollment, d.IsSpent, d.SpentBy)
	}
}

func (b *bobStore) details(t *testing.T, id *token2.ID) *dbdriver.TokenDetails {
	t.Helper()
	it, err := b.ts.QueryTokenDetails(t.Context(), dbdriver.QueryTokenDetailsParams{IDs: []*token2.ID{id}, IncludeDeleted: true})
	require.NoError(t, err)
	defer it.Close()
	d, err := it.Next()
	require.NoError(t, err)

	return d
}

// receive runs what Bob's node does with a transaction it receives and later sees committed:
// ReceiveTransaction's IsValid, AcceptView's CacheRequest, the finality listener's token
// request hash check against the ledger, and finality.Commit.
func (b *bobStore) receive(t *testing.T, received *token.Request, ledgerReq *token.Request) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, received.IsValid(ctx), "Bob's IsValid on the received request")
	require.NoError(t, b.tokens.CacheRequest(ctx, received), "AcceptView: CacheRequest")
	// listener.handleValidStatus: the hash the ledger reports covers MarshalToSign (actions + anchor)
	got, err := received.MarshalToSign()
	require.NoError(t, err)
	want, err := ledgerReq.MarshalToSign()
	require.NoError(t, err)
	require.Equal(t, want, got, "finality hash check: received request matches the committed one")
	cached, _ := b.tokens.GetCachedTokenRequest(string(received.Anchor))
	require.NotNil(t, cached)
	require.NoError(t, finality.Commit(ctx, logging.MustGetLogger("metadata-ids"), b.tokens, b.ttx, string(received.Anchor), cached))
}

func runReceiverStore(t *testing.T, drv *fxDrv, forge bool) {
	t.Helper()
	ctx := t.Context()
	alice, bob, carol := newFxParty(t, "alice"), newFxParty(t, "bob"), newFxParty(t, "carol")
	all := []*fxParty{alice, bob, carol}
	drv.init(t, carol.id) // (issuer unused here)

	ledger := &memRWSet{state: map[string][]byte{}}
	idC := &token2.ID{TxId: "00dd00dd00dd00dd00dd00dd00dd00dd00dd00dd00dd00dd00dd00dd00dd00dd", Index: 0} // Carol, 10 EUR
	idA := &token2.ID{TxId: "00ee00ee00ee00ee00ee00ee00ee00ee00ee00ee00ee00ee00ee00ee00ee00ee", Index: 0} // Alice, 5 USD
	drv.putToken(t, ledger, idC, carol.id, "EUR", 10)
	drv.putToken(t, ledger, idA, alice.id, "USD", 5)

	carolNode := drv.newNode(t, partyWS("carol-wallet", []*fxParty{carol}, all), &drivermock.IdentityProvider{}, ledger, []*token2.ID{idC})
	aliceNode := drv.newNode(t, partyWS("alice-wallet", []*fxParty{alice}, all), &drivermock.IdentityProvider{}, ledger, []*token2.ID{idA})
	bobNode := drv.newNode(t, partyWS("bob-wallet", []*fxParty{bob}, all), &drivermock.IdentityProvider{}, ledger, nil)

	// Bob's token store: in-memory SQL (sqlite) store; ttx and token DB share one database.
	mem := memory.NewDriver()
	dbName := fmt.Sprintf("bob%d", time.Now().UnixNano())
	ts, err := mem.NewToken("", dbName)
	require.NoError(t, err)
	ownerTx, err := mem.NewOwnerTransaction("", dbName)
	require.NoError(t, err)
	tmsID := token.TMSID{Network: "fxnet", Channel: "fxch", Namespace: fxNS}
	st, err := tokens.NewDBStorage(nil, &tokendb.StoreService{TokenStore: ts}, tmsID)
	require.NoError(t, err)
	bs := &bobStore{
		tokens: tokens.NewService(tmsID, staticTMSProvider{ms: bobNode.ms}, nil, st, &mapCache{m: map[string]*tokens.CacheEntry{}}),
		ts:     ts,
		ttx:    &ttxDBAdapter{store: ownerTx},
	}

	// ---- tx1 (honest): Carol pays Bob 10 EUR. Bob's token V = tx1:0 -------------------------
	tx1 := "0011001100110011001100110011001100110011001100110011001100110011"
	req1 := token.NewRequest(carolNode.ms, token.RequestAnchor(tx1))
	carolNode.transfer(t, req1, []*token2.ID{idC}, []*token2.Token{{Owner: bob.id, Type: "EUR", Quantity: "0xa"}})
	signAll(t, req1, carol)
	commitOnLedger(t, drv, ledger, tx1, req1)
	raw1, err := req1.Bytes()
	require.NoError(t, err)
	recv1 := token.NewRequest(bobNode.ms, token.RequestAnchor(tx1))
	require.NoError(t, recv1.FromBytes(raw1))
	bs.receive(t, recv1, req1)
	V := &token2.ID{TxId: tx1, Index: 0}
	bs.dump(t, "STEP1")
	t.Logf("STEP1 Bob's unspent EUR after tx1: %v (V=%s on ledger: %v)", bs.unspent(t, "EUR"), V, onLedger(t, ledger, V))
	require.Equal(t, []string{V.String()}, bs.unspent(t, "EUR"), "Bob owns V")

	// ---- tx2 (malicious sender): Alice pays Bob 5 USD from her token A. Honest actions; in the
	// copy she sends Bob, the input metadata names V instead of A. ----------------------------
	tx2 := "0022002200220022002200220022002200220022002200220022002200220022"
	req2 := token.NewRequest(aliceNode.ms, token.RequestAnchor(tx2))
	aliceNode.transfer(t, req2, []*token2.ID{idA}, []*token2.Token{{Owner: bob.id, Type: "USD", Quantity: "0x5"}})
	signAll(t, req2, alice)
	commitOnLedger(t, drv, ledger, tx2, req2) // the ledger spends A only
	raw2, err := req2.Bytes()
	require.NoError(t, err)
	recv2 := token.NewRequest(bobNode.ms, token.RequestAnchor(tx2))
	require.NoError(t, recv2.FromBytes(raw2))
	if forge {
		require.NotEqual(t, V.String(), recv2.Metadata.Actions[0].TransferMetadata.Inputs[0].TokenID.String(), "the honest ID is not V")
		recv2.Metadata.Actions[0].TransferMetadata.Inputs[0].TokenID = V // the only change: unsigned metadata

		// Every path that reads the inputs must reject the forged ID.
		require.ErrorContains(t, recv2.IsValid(ctx), "token ID mismatch")
		_, err = recv2.Inputs(ctx)
		require.ErrorContains(t, err, "token ID mismatch")
		_, _, err = recv2.InputsAndOutputsNoRecipients(ctx)
		require.ErrorContains(t, err, "token ID mismatch")
		// AcceptView caches the request without IsValid: the store must still be protected.
		require.ErrorContains(t, bs.tokens.CacheRequest(ctx, recv2), "token ID mismatch")
		cached, _ := bs.tokens.GetCachedTokenRequest(string(recv2.Anchor))
		require.Nil(t, cached, "a rejected request must not be cached")

		bs.dump(t, "STEP3")
		require.Equal(t, []string{V.String()}, bs.unspent(t, "EUR"), "V must stay in Bob's wallet")
		d := bs.details(t, V)
		require.NotNil(t, d)
		require.False(t, d.IsSpent, "V must not be marked spent")
		require.Empty(t, bs.unspent(t, "USD"), "nothing was received")
		require.True(t, onLedger(t, ledger, V), "V is unspent on the ledger")

		return
	}

	// Honest copy: accepted, V untouched, the 5 USD received.
	_, err = recv2.Inputs(ctx)
	require.NoError(t, err)
	bs.receive(t, recv2, req2)
	require.Equal(t, []string{V.String()}, bs.unspent(t, "EUR"), "V stays in Bob's wallet")
	require.Equal(t, []string{(&token2.ID{TxId: tx2, Index: 0}).String()}, bs.unspent(t, "USD"), "Bob received the 5 USD")
}

func TestReceiverStore_ForgedMetadataID_Rejected_Fabtoken(t *testing.T) {
	runReceiverStore(t, newFabtokenDrv(), true)
}

func TestReceiverStore_ForgedMetadataID_Rejected_Zkatdlog(t *testing.T) {
	runReceiverStore(t, newZkatdlogDrv(), true)
}

func TestReceiverStore_HonestPayment_Accepted_Fabtoken(t *testing.T) {
	runReceiverStore(t, newFabtokenDrv(), false)
}

func TestReceiverStore_HonestPayment_Accepted_Zkatdlog(t *testing.T) {
	runReceiverStore(t, newZkatdlogDrv(), false)
}
