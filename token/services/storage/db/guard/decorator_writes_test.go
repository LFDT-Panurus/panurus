/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"

	token2 "github.com/LFDT-Panurus/panurus/token"
	tokendriver "github.com/LFDT-Panurus/panurus/token/driver"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	driver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/guard"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/pagination"
	"github.com/LFDT-Panurus/panurus/token/services/utils/types/transaction"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/stretchr/testify/require"
)

// This file covers the guard decorators whose size checks the SQL-backed tests in
// decorator_test.go do not reach: the wallet, identity, endorser, token and audit
// transaction stores.
//
// Each fake below embeds its driver store interface and leaves it nil, overriding
// only the method under test. That makes two failure modes loud instead of silent:
// a guard that stops intercepting delegates to the fake (so the expected rejection
// never happens), and a guard that reaches for any other store method panics
// rather than quietly passing.

// --- boundary helper -------------------------------------------------------

// callFn performs the guarded write under policy p and reports how many times it
// reached the underlying store.
type callFn func(t *testing.T, p guard.Policy) (delegated int, err error)

// assertSizeBoundary pins a guarded write's size arithmetic from both sides: a
// payload of wantSize bytes must be rejected when the limit is one byte below it
// and must reach the store when the limit is exactly wantSize.
//
// Pinning both sides is what makes this a regression test rather than a
// decoration. wantSize is stated independently of the implementation, so adding a
// field to the guard's sum breaks the at-the-limit case and dropping one breaks
// the over-the-limit case.
func assertSizeBoundary(t *testing.T, op string, wantSize int, call callFn) {
	t.Helper()

	delegated, err := call(t, guard.Policy{MaxPayloadSize: wantSize - 1, MaxPageSize: guard.DefaultMaxPageSize})
	require.Error(t, err, "%s: a %d-byte payload must be rejected under a %d-byte limit", op, wantSize, wantSize-1)
	require.Contains(t, err.Error(), "exceeds maximum")
	require.Contains(t, err.Error(), op, "the error must name the rejected operation")
	require.Zero(t, delegated, "%s: a rejected write must not reach the store", op)

	delegated, err = call(t, guard.Policy{MaxPayloadSize: wantSize, MaxPageSize: guard.DefaultMaxPageSize})
	require.NoError(t, err, "%s: a payload of exactly %d bytes must be allowed", op, wantSize)
	require.Equal(t, 1, delegated, "%s: an allowed write must reach the store exactly once", op)
}

// --- wallet store ----------------------------------------------------------

type fakeWalletStore struct {
	driver.WalletStore
	calls int
}

func (f *fakeWalletStore) StoreIdentity(context.Context, token2.Identity, string, driver.WalletID, int, []byte, string) error {
	f.calls++

	return nil
}

// TestGuardBoundsStoreIdentity verifies the wallet-store guard sums the identity,
// enrollment id, wallet id, metadata and configuration id of a StoreIdentity call.
func TestGuardBoundsStoreIdentity(t *testing.T) {
	assertSizeBoundary(t, "StoreIdentity", 4+5+6+7+8, func(t *testing.T, p guard.Policy) (int, error) {
		t.Helper()
		fake := &fakeWalletStore{}
		err := guard.WrapWallet(fake, p).StoreIdentity(
			t.Context(),
			token2.Identity(make([]byte, 4)),
			strings.Repeat("e", 5),
			strings.Repeat("w", 6),
			1,
			make([]byte, 7),
			strings.Repeat("c", 8),
		)

		return fake.calls, err
	})
}

// TestWrapWalletPassesThroughNil verifies wrapping a nil store yields nil rather
// than a decorator over nothing.
func TestWrapWalletPassesThroughNil(t *testing.T) {
	require.Nil(t, guard.WrapWallet(nil, guard.DefaultPolicy()))
	require.Nil(t, guard.WrapIdentity(nil, guard.DefaultPolicy()))
	require.Nil(t, guard.WrapEndorser(nil, guard.DefaultPolicy()))
	require.Nil(t, guard.WrapToken(nil, guard.DefaultPolicy()))
	require.Nil(t, guard.WrapOwnerTransaction(nil, guard.DefaultPolicy()))
	require.Nil(t, guard.WrapAuditTransaction(nil, guard.DefaultPolicy()))
	require.Nil(t, guard.WrapKeyStore(nil, guard.DefaultPolicy()))
}

// --- identity store --------------------------------------------------------

type fakeIdentityStore struct {
	driver.IdentityStore
	calls int
}

func (f *fakeIdentityStore) AddConfiguration(context.Context, idriver.IdentityConfiguration) error {
	f.calls++

	return nil
}

func (f *fakeIdentityStore) StoreIdentityData(context.Context, []byte, []byte, []byte, []byte) error {
	f.calls++

	return nil
}

func (f *fakeIdentityStore) StoreSignerInfo(context.Context, tokendriver.Identity, []byte) error {
	f.calls++

	return nil
}

func (f *fakeIdentityStore) UpsertSignerInfo(context.Context, tokendriver.Identity, []byte) error {
	f.calls++

	return nil
}

func (f *fakeIdentityStore) DeleteSignerInfo(context.Context, tokendriver.Identity) error {
	f.calls++

	return nil
}

func (f *fakeIdentityStore) RegisterIdentityDescriptor(context.Context, *idriver.IdentityDescriptor, tokendriver.Identity) error {
	f.calls++

	return nil
}

func (f *fakeIdentityStore) IterateSigners(context.Context, int, int) ([]idriver.SignerEntry, error) {
	f.calls++

	return nil, nil
}

// TestGuardBoundsIdentityWrites verifies the size arithmetic of every guarded
// identity-store write.
func TestGuardBoundsIdentityWrites(t *testing.T) {
	tests := []struct {
		op       string
		wantSize int
		write    func(ctx context.Context, s driver.IdentityStore) error
	}{
		{
			op:       "AddConfiguration",
			wantSize: 2 + 4 + 3 + 5 + 6, // id + type + url + config + raw
			write: func(ctx context.Context, s driver.IdentityStore) error {
				return s.AddConfiguration(ctx, idriver.IdentityConfiguration{
					ID:     strings.Repeat("i", 2),
					Type:   strings.Repeat("t", 4),
					URL:    strings.Repeat("u", 3),
					Config: make([]byte, 5),
					Raw:    make([]byte, 6),
				})
			},
		},
		{
			op:       "StoreIdentityData",
			wantSize: 2 + 3 + 4 + 5, // id + identity audit + token metadata + token metadata audit
			write: func(ctx context.Context, s driver.IdentityStore) error {
				return s.StoreIdentityData(ctx, make([]byte, 2), make([]byte, 3), make([]byte, 4), make([]byte, 5))
			},
		},
		{
			op:       "StoreSignerInfo",
			wantSize: 3 + 4, // id + info
			write: func(ctx context.Context, s driver.IdentityStore) error {
				return s.StoreSignerInfo(ctx, tokendriver.Identity(make([]byte, 3)), make([]byte, 4))
			},
		},
		{
			op:       "UpsertSignerInfo",
			wantSize: 3 + 4, // id + info
			write: func(ctx context.Context, s driver.IdentityStore) error {
				return s.UpsertSignerInfo(ctx, tokendriver.Identity(make([]byte, 3)), make([]byte, 4))
			},
		},
		{
			op:       "RegisterIdentityDescriptor",
			wantSize: 2 + 3 + 4 + 5, // alias + descriptor identity + audit info + signer info
			write: func(ctx context.Context, s driver.IdentityStore) error {
				return s.RegisterIdentityDescriptor(ctx, &idriver.IdentityDescriptor{
					Identity:   idriver.Identity(make([]byte, 3)),
					AuditInfo:  make([]byte, 4),
					SignerInfo: make([]byte, 5),
				}, tokendriver.Identity(make([]byte, 2)))
			},
		},
	}

	for _, test := range tests {
		t.Run(test.op, func(t *testing.T) {
			assertSizeBoundary(t, test.op, test.wantSize, func(t *testing.T, p guard.Policy) (int, error) {
				t.Helper()
				fake := &fakeIdentityStore{}
				err := test.write(t.Context(), guard.WrapIdentity(fake, p))

				return fake.calls, err
			})
		})
	}
}

// TestGuardRejectsOversizeDescriptorAliasWithoutDescriptor verifies the
// RegisterIdentityDescriptor guard sizes the alias on its own when the descriptor
// is nil, instead of dereferencing it.
func TestGuardRejectsOversizeDescriptorAliasWithoutDescriptor(t *testing.T) {
	fake := &fakeIdentityStore{}
	store := guard.WrapIdentity(fake, guard.Policy{MaxPayloadSize: 8, MaxPageSize: guard.DefaultMaxPageSize})

	err := store.RegisterIdentityDescriptor(t.Context(), nil, tokendriver.Identity(make([]byte, 9)))
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum")
	require.Zero(t, fake.calls)
}

// --- endorser store --------------------------------------------------------

type fakeEndorserStore struct {
	driver.EndorserStore
	tx      *fakeEndorserStoreTx
	calls   int
	openErr error
}

func (f *fakeEndorserStore) NewEndorserStoreTransaction() (driver.EndorserStoreTransaction, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}

	return f.tx, nil
}

func (f *fakeEndorserStore) RecordValidationFailure(context.Context, string, []byte, tokendriver.PPHash, string) error {
	f.calls++

	return nil
}

type fakeEndorserStoreTx struct {
	driver.EndorserStoreTransaction
	calls int
}

func (f *fakeEndorserStoreTx) AddValidationRecord(context.Context, string, []byte, map[string][]byte, tokendriver.PPHash) error {
	f.calls++

	return nil
}

func (f *fakeEndorserStoreTx) SetStatus(context.Context, string, driver.TxStatus, string) error {
	f.calls++

	return nil
}

// TestGuardBoundsAddValidationRecord verifies the endorser-transaction guard sums
// the tx id, token request, metadata map (keys included) and ppHash of a validation record.
func TestGuardBoundsAddValidationRecord(t *testing.T) {
	assertSizeBoundary(t, "AddValidationRecord", 4+5+(1+3)+6, func(t *testing.T, p guard.Policy) (int, error) {
		t.Helper()
		fake := &fakeEndorserStore{tx: &fakeEndorserStoreTx{}}
		w, err := guard.WrapEndorser(fake, p).NewEndorserStoreTransaction()
		require.NoError(t, err)

		err = w.AddValidationRecord(
			t.Context(),
			strings.Repeat("t", 4),
			make([]byte, 5),
			map[string][]byte{"k": make([]byte, 3)},
			tokendriver.PPHash(make([]byte, 6)),
		)

		return fake.tx.calls, err
	})
}

func TestGuardBoundsEndorserSetStatus(t *testing.T) {
	assertSizeBoundary(t, "SetStatus", 4+7, func(t *testing.T, p guard.Policy) (int, error) {
		t.Helper()
		fake := &fakeEndorserStore{tx: &fakeEndorserStoreTx{}}
		w, err := guard.WrapEndorser(fake, p).NewEndorserStoreTransaction()
		require.NoError(t, err)

		err = w.SetStatus(t.Context(), strings.Repeat("t", 4), driver.Confirmed, strings.Repeat("m", 7))

		return fake.tx.calls, err
	})
}

// TestGuardBoundsRecordValidationFailure verifies the endorser-store guard sums the tx id,
// token request, public parameters hash and reason of a recorded validation failure.
func TestGuardBoundsRecordValidationFailure(t *testing.T) {
	assertSizeBoundary(t, "RecordValidationFailure", 4+5+6+7, func(t *testing.T, p guard.Policy) (int, error) {
		t.Helper()
		fake := &fakeEndorserStore{}
		err := guard.WrapEndorser(fake, p).RecordValidationFailure(
			t.Context(),
			strings.Repeat("t", 4),
			make([]byte, 5),
			tokendriver.PPHash(make([]byte, 6)),
			strings.Repeat("r", 7),
		)

		return fake.calls, err
	})
}

// --- token store -----------------------------------------------------------

type fakeTokenStore struct {
	driver.TokenStore
	calls   int
	tx      *fakeTokenStoreTx
	openErr error
}

func (f *fakeTokenStore) StorePublicParams(context.Context, []byte) error {
	f.calls++

	return nil
}

func (f *fakeTokenStore) StoreCertifications(context.Context, map[*token.ID][]byte) error {
	f.calls++

	return nil
}

func (f *fakeTokenStore) NewTokenDBTransaction() (driver.TokenStoreTransaction, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}

	return f.tx, nil
}

func (f *fakeTokenStore) ContinueTokenDBTransaction(driver.Transaction) (driver.TokenStoreTransaction, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}

	return f.tx, nil
}

type fakeTokenStoreTx struct {
	driver.TokenStoreTransaction
	calls int
}

func (f *fakeTokenStoreTx) StoreToken(context.Context, driver.TokenRecord, []string) error {
	f.calls++

	return nil
}

// TestGuardBoundsTokenStoreWrites verifies the size arithmetic of the guarded
// token-store writes: public parameters, certifications (values only) and the
// per-token record written inside a token-store transaction.
func TestGuardBoundsTokenStoreWrites(t *testing.T) {
	// StoreToken sums every persisted string/blob field of the record plus each
	// owner identifier.
	const storeTokenSize = 4 + 5 + 6 + 7 + 8 + 9 + 10 + 11 + 12 + 13 + 14 + 6

	tests := []struct {
		op       string
		wantSize int
		write    func(t *testing.T, ctx context.Context, s driver.TokenStore) (int, error)
	}{
		{
			op:       "StorePublicParams",
			wantSize: 9,
			write: func(t *testing.T, ctx context.Context, s driver.TokenStore) (int, error) {
				t.Helper()

				return -1, s.StorePublicParams(ctx, make([]byte, 9))
			},
		},
		{
			// Sums both the token-id TxId and the certification blob.
			op:       "StoreCertifications",
			wantSize: 6 + 7,
			write: func(t *testing.T, ctx context.Context, s driver.TokenStore) (int, error) {
				t.Helper()

				return -1, s.StoreCertifications(ctx, map[*token.ID][]byte{
					{TxId: strings.Repeat("x", 6), Index: 0}: make([]byte, 7),
				})
			},
		},
		{
			op:       "StoreToken",
			wantSize: storeTokenSize,
			write: func(t *testing.T, ctx context.Context, s driver.TokenStore) (int, error) {
				t.Helper()
				w, err := s.NewTokenDBTransaction()
				require.NoError(t, err)

				return -1, w.StoreToken(ctx, tokenRecord(), []string{strings.Repeat("o", 6)})
			},
		},
		{
			// The same guard must apply to a transaction continued from an
			// existing one, not only to a freshly opened transaction.
			op:       "StoreToken",
			wantSize: storeTokenSize,
			write: func(t *testing.T, ctx context.Context, s driver.TokenStore) (int, error) {
				t.Helper()
				w, err := s.ContinueTokenDBTransaction(nil)
				require.NoError(t, err)

				return -1, w.StoreToken(ctx, tokenRecord(), []string{strings.Repeat("o", 6)})
			},
		},
	}

	for _, test := range tests {
		t.Run(test.op, func(t *testing.T) {
			assertSizeBoundary(t, test.op, test.wantSize, func(t *testing.T, p guard.Policy) (int, error) {
				t.Helper()
				fake := &fakeTokenStore{tx: &fakeTokenStoreTx{}}
				_, err := test.write(t, t.Context(), guard.WrapToken(fake, p))

				return fake.calls + fake.tx.calls, err
			})
		})
	}
}

// tokenRecord returns a token record whose persisted fields have distinct,
// known lengths so the guard's per-field sum can be pinned exactly.
func tokenRecord() driver.TokenRecord {
	return driver.TokenRecord{
		TxID:           strings.Repeat("a", 4),
		IssuerRaw:      make([]byte, 5),
		OwnerRaw:       make([]byte, 6),
		OwnerIdentity:  make([]byte, 7),
		OwnerType:      strings.Repeat("b", 8),
		OwnerWalletID:  strings.Repeat("c", 9),
		Ledger:         make([]byte, 10),
		LedgerFormat:   token.Format(strings.Repeat("d", 11)),
		LedgerMetadata: make([]byte, 12),
		Quantity:       strings.Repeat("e", 13),
		Type:           token.Type(strings.Repeat("f", 14)),
	}
}

// --- audit transaction store -----------------------------------------------

type fakeAuditTxStore struct {
	driver.AuditTransactionStore
	queries int
	tx      *fakeStoreTx
	openErr error
}

func (f *fakeAuditTxStore) QueryTransactions(context.Context, driver.QueryTransactionsParams, driver2.Pagination) (*driver2.PageIterator[*driver.TransactionRecord], error) {
	f.queries++

	return &driver2.PageIterator[*driver.TransactionRecord]{}, nil
}

func (f *fakeAuditTxStore) NewTransactionStoreTransaction() (driver.TransactionStoreTransaction, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}

	return f.tx, nil
}

func (f *fakeAuditTxStore) QueryMovements(context.Context, driver.QueryMovementsParams) ([]*driver.MovementRecord, error) {
	f.queries++

	return nil, nil
}

func (f *fakeAuditTxStore) SetStatus(context.Context, string, driver.TxStatus, string) error {
	f.queries++

	return nil
}

func (f *fakeAuditTxStore) ReleaseRecoveryClaim(context.Context, string, string, string) error {
	f.queries++

	return nil
}

func (f *fakeAuditTxStore) UpsertFindings(context.Context, []driver.FindingRecord, time.Time) error {
	f.queries++

	return nil
}

type fakeStoreTx struct {
	driver.TransactionStoreTransaction
	calls int
}

func (f *fakeStoreTx) AddTokenRequest(context.Context, string, []byte, map[string][]byte, map[string][]byte, tokendriver.PPHash) error {
	f.calls++

	return nil
}

func (f *fakeStoreTx) AddTransaction(context.Context, ...driver.TransactionRecord) error {
	f.calls++

	return nil
}

func (f *fakeStoreTx) AddMovement(context.Context, ...driver.MovementRecord) error {
	f.calls++

	return nil
}

func (f *fakeStoreTx) SetStatus(context.Context, string, tokendriver.TxStatus, string) error {
	f.calls++

	return nil
}

// TestGuardBoundsAuditQueryTransactions verifies the audit-store read guard
// rejects unbounded and oversize pages and lets a page within the cap through.
func TestGuardBoundsAuditQueryTransactions(t *testing.T) {
	const maxPageSize = 10

	overMax, err := pagination.Offset(0, maxPageSize+1)
	require.NoError(t, err)
	atMax, err := pagination.Offset(0, maxPageSize)
	require.NoError(t, err)

	rejected := []struct {
		name string
		p    driver2.Pagination
	}{
		{name: "nil", p: nil},
		{name: "none", p: pagination.None()},
		{name: "over max page size", p: overMax},
	}
	for _, test := range rejected {
		t.Run(test.name, func(t *testing.T) {
			fake := &fakeAuditTxStore{}
			store := guard.WrapAuditTransaction(fake, guard.Policy{MaxPayloadSize: guard.DefaultMaxPayloadSize, MaxPageSize: maxPageSize})

			_, err := store.QueryTransactions(t.Context(), driver.QueryTransactionsParams{}, test.p)
			require.Error(t, err)
			require.Zero(t, fake.queries, "a rejected read must not reach the store")
		})
	}

	t.Run("at max page size", func(t *testing.T) {
		fake := &fakeAuditTxStore{}
		store := guard.WrapAuditTransaction(fake, guard.Policy{MaxPayloadSize: guard.DefaultMaxPayloadSize, MaxPageSize: maxPageSize})

		it, err := store.QueryTransactions(t.Context(), driver.QueryTransactionsParams{}, atMax)
		require.NoError(t, err)
		require.NotNil(t, it)
		require.Equal(t, 1, fake.queries)
	})
}

// TestGuardBoundsAuditStoreTransactionWrites verifies the transaction opened on
// the audit store is guarded too, not just the owner store's.
func TestGuardBoundsAuditStoreTransactionWrites(t *testing.T) {
	fake := &fakeAuditTxStore{tx: &fakeStoreTx{}}
	store := guard.WrapAuditTransaction(fake, guard.Policy{MaxPayloadSize: 20, MaxPageSize: guard.DefaultMaxPageSize})

	w, err := store.NewTransactionStoreTransaction()
	require.NoError(t, err)

	err = w.AddTokenRequest(t.Context(), "tx", make([]byte, 100), nil, nil, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum")
	require.Zero(t, fake.tx.calls, "a rejected write must not reach the store")

	require.NoError(t, w.AddTokenRequest(t.Context(), "tx", make([]byte, 18), nil, nil, nil))
	require.Equal(t, 1, fake.tx.calls)
}

// --- owner transaction store: endorsement acks -----------------------------

type fakeOwnerTxStore struct {
	driver.TokenTransactionStore
	calls   int
	queries int
	tx      *fakeStoreTx
	openErr error
}

func (f *fakeOwnerTxStore) QueryTransactions(context.Context, driver.QueryTransactionsParams, driver2.Pagination) (*driver2.PageIterator[*driver.TransactionRecord], error) {
	f.queries++

	return &driver2.PageIterator[*driver.TransactionRecord]{}, nil
}

func (f *fakeOwnerTxStore) NewTransactionStoreTransaction() (driver.TransactionStoreTransaction, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}

	return f.tx, nil
}

func (f *fakeOwnerTxStore) AddTransactionEndorsementAck(context.Context, string, token2.Identity, []byte) error {
	f.calls++

	return nil
}

func (f *fakeOwnerTxStore) QueryMovements(context.Context, driver.QueryMovementsParams) ([]*driver.MovementRecord, error) {
	f.queries++

	return nil, nil
}

func (f *fakeOwnerTxStore) SetStatus(context.Context, string, driver.TxStatus, string) error {
	f.calls++

	return nil
}

func (f *fakeOwnerTxStore) ReleaseRecoveryClaim(context.Context, string, string, string) error {
	f.calls++

	return nil
}

func (f *fakeOwnerTxStore) UpsertFindings(context.Context, []driver.FindingRecord, time.Time) error {
	f.calls++

	return nil
}

// TestGuardBoundsAddTransactionEndorsementAck verifies the guard sums the tx id,
// endorser identity and signature of an endorsement ack.
func TestGuardBoundsAddTransactionEndorsementAck(t *testing.T) {
	assertSizeBoundary(t, "AddTransactionEndorsementAck", 4+5+6, func(t *testing.T, p guard.Policy) (int, error) {
		t.Helper()
		fake := &fakeOwnerTxStore{}
		err := guard.WrapOwnerTransaction(fake, p).AddTransactionEndorsementAck(
			t.Context(),
			strings.Repeat("t", 4),
			token2.Identity(make([]byte, 5)),
			make([]byte, 6),
		)

		return fake.calls, err
	})
}

// TestGuardBoundsOwnerQueryTransactions verifies the owner-store read guard lets a
// page within the cap through and rejects one above it. decorator_test.go covers
// the nil and None cases against the SQL store.
func TestGuardBoundsOwnerQueryTransactions(t *testing.T) {
	const maxPageSize = 10

	atMax, err := pagination.Offset(0, maxPageSize)
	require.NoError(t, err)
	overMax, err := pagination.Offset(0, maxPageSize+1)
	require.NoError(t, err)

	fake := &fakeOwnerTxStore{}
	store := guard.WrapOwnerTransaction(fake, guard.Policy{MaxPayloadSize: guard.DefaultMaxPayloadSize, MaxPageSize: maxPageSize})

	_, err = store.QueryTransactions(t.Context(), driver.QueryTransactionsParams{}, overMax)
	require.Error(t, err)
	require.Zero(t, fake.queries, "a rejected read must not reach the store")

	it, err := store.QueryTransactions(t.Context(), driver.QueryTransactionsParams{}, atMax)
	require.NoError(t, err)
	require.NotNil(t, it)
	require.Equal(t, 1, fake.queries)
}

// TestGuardBoundsMultiRecordWrites verifies AddTransaction and AddMovement sum
// every record in a batch, and that a nil amount contributes nothing while a
// non-nil one contributes its decimal-string length.
func TestGuardBoundsMultiRecordWrites(t *testing.T) {
	tests := []struct {
		op       string
		wantSize int
		write    func(ctx context.Context, w driver.TransactionStoreTransaction) error
	}{
		{
			op: "AddTransaction",
			// first record: tx id + sender + recipient + token type + len("100")
			// second record: tx id + sender + recipient + token type + nil amount
			wantSize: (4 + 5 + 6 + 7 + 3) + (2 + 3 + 4 + 5 + 0),
			write: func(ctx context.Context, w driver.TransactionStoreTransaction) error {
				return w.AddTransaction(ctx,
					driver.TransactionRecord{
						TxID:         strings.Repeat("a", 4),
						SenderEID:    strings.Repeat("s", 5),
						RecipientEID: strings.Repeat("r", 6),
						TokenType:    token.Type(strings.Repeat("t", 7)),
						Amount:       big.NewInt(100),
					},
					driver.TransactionRecord{
						TxID:         strings.Repeat("b", 2),
						SenderEID:    strings.Repeat("s", 3),
						RecipientEID: strings.Repeat("r", 4),
						TokenType:    token.Type(strings.Repeat("t", 5)),
						Amount:       nil,
					},
				)
			},
		},
		{
			op: "AddMovement",
			// first record: tx id + enrollment id + token type + len("-1234")
			// second record: tx id + enrollment id + token type + nil amount
			wantSize: (3 + 4 + 5 + 5) + (2 + 2 + 2 + 0),
			write: func(ctx context.Context, w driver.TransactionStoreTransaction) error {
				return w.AddMovement(ctx,
					driver.MovementRecord{
						TxID:         strings.Repeat("a", 3),
						EnrollmentID: strings.Repeat("e", 4),
						TokenType:    token.Type(strings.Repeat("t", 5)),
						Amount:       big.NewInt(-1234),
					},
					driver.MovementRecord{
						TxID:         strings.Repeat("b", 2),
						EnrollmentID: strings.Repeat("e", 2),
						TokenType:    token.Type(strings.Repeat("t", 2)),
						Amount:       nil,
					},
				)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.op, func(t *testing.T) {
			assertSizeBoundary(t, test.op, test.wantSize, func(t *testing.T, p guard.Policy) (int, error) {
				t.Helper()
				fake := &fakeOwnerTxStore{tx: &fakeStoreTx{}}
				w, err := guard.WrapOwnerTransaction(fake, p).NewTransactionStoreTransaction()
				require.NoError(t, err)

				return fake.tx.calls, test.write(t.Context(), w)
			})
		})
	}
}

// TestGuardPropagatesTransactionOpenError verifies each decorator that opens a
// nested transaction returns the store's error unchanged instead of handing back a
// guard wrapped around a nil transaction, which would panic on first use.
func TestGuardPropagatesTransactionOpenError(t *testing.T) {
	openErr := errors.New("cannot open transaction")

	t.Run("endorser", func(t *testing.T) {
		w, err := guard.WrapEndorser(&fakeEndorserStore{openErr: openErr}, guard.DefaultPolicy()).NewEndorserStoreTransaction()
		require.ErrorIs(t, err, openErr)
		require.Nil(t, w)
	})

	t.Run("token new", func(t *testing.T) {
		w, err := guard.WrapToken(&fakeTokenStore{openErr: openErr}, guard.DefaultPolicy()).NewTokenDBTransaction()
		require.ErrorIs(t, err, openErr)
		require.Nil(t, w)
	})

	t.Run("token continue", func(t *testing.T) {
		w, err := guard.WrapToken(&fakeTokenStore{openErr: openErr}, guard.DefaultPolicy()).ContinueTokenDBTransaction(nil)
		require.ErrorIs(t, err, openErr)
		require.Nil(t, w)
	})

	t.Run("owner transaction", func(t *testing.T) {
		w, err := guard.WrapOwnerTransaction(&fakeOwnerTxStore{openErr: openErr}, guard.DefaultPolicy()).NewTransactionStoreTransaction()
		require.ErrorIs(t, err, openErr)
		require.Nil(t, w)
	})

	t.Run("audit transaction", func(t *testing.T) {
		w, err := guard.WrapAuditTransaction(&fakeAuditTxStore{openErr: openErr}, guard.DefaultPolicy()).NewTransactionStoreTransaction()
		require.ErrorIs(t, err, openErr)
		require.Nil(t, w)
	})
}

// --- token inserter optional interface -------------------------------------

type fakeTokenInserterTx struct {
	fakeTokenStoreTx
	ifAbsentCalls int
}

func (f *fakeTokenInserterTx) StoreTokenIfAbsent(context.Context, driver.TokenRecord, []string) (bool, error) {
	f.ifAbsentCalls++

	return true, nil
}

type fakeTokenStoreWithTx struct {
	driver.TokenStore
	tx driver.TokenStoreTransaction
}

func (f *fakeTokenStoreWithTx) NewTokenDBTransaction() (driver.TokenStoreTransaction, error) {
	return f.tx, nil
}

func (f *fakeTokenStoreWithTx) ContinueTokenDBTransaction(driver.Transaction) (driver.TokenStoreTransaction, error) {
	return f.tx, nil
}

func TestGuardTokenStoreTxPreservesTokenInserter(t *testing.T) {
	plain := &fakeTokenStoreWithTx{tx: &fakeTokenStoreTx{}}
	w, err := guard.WrapToken(plain, guard.DefaultPolicy()).NewTokenDBTransaction()
	require.NoError(t, err)
	_, ok := w.(driver.TokenInserter)
	require.False(t, ok, "wrapped tx must not implement TokenInserter when underlying tx does not")

	inserter := &fakeTokenInserterTx{}
	withInserter := &fakeTokenStoreWithTx{tx: inserter}
	w2, err := guard.WrapToken(withInserter, guard.Policy{MaxPayloadSize: 10}).ContinueTokenDBTransaction(nil)
	require.NoError(t, err)
	ti, ok := w2.(driver.TokenInserter)
	require.True(t, ok, "wrapped tx must implement TokenInserter when underlying tx does")

	_, err = ti.StoreTokenIfAbsent(t.Context(), driver.TokenRecord{TxID: strings.Repeat("x", 11)}, nil)
	require.Error(t, err)
	require.Zero(t, inserter.ifAbsentCalls)

	inserted, err := ti.StoreTokenIfAbsent(t.Context(), driver.TokenRecord{TxID: strings.Repeat("x", 10)}, nil)
	require.NoError(t, err)
	require.True(t, inserted)
	require.Equal(t, 1, inserter.ifAbsentCalls)
}

func TestGuardStoreCertificationsNilKey(t *testing.T) {
	fake := &fakeTokenStore{}
	store := guard.WrapToken(fake, guard.Policy{MaxPayloadSize: 5})
	err := store.StoreCertifications(t.Context(), map[*token.ID][]byte{nil: make([]byte, 6)})
	require.Error(t, err)
	require.Zero(t, fake.calls)

	require.NoError(t, store.StoreCertifications(t.Context(), map[*token.ID][]byte{nil: make([]byte, 5)}))
	require.Equal(t, 1, fake.calls)
}

// --- additional transaction, identity and keystore guards ------------------

func TestGuardBoundsAddTokenRequestIncludesTxIDAndPPHash(t *testing.T) {
	assertSizeBoundary(t, "AddTokenRequest", 4+5+(1+2)+(1+3)+6, func(t *testing.T, p guard.Policy) (int, error) {
		t.Helper()
		fake := &fakeOwnerTxStore{tx: &fakeStoreTx{}}
		w, err := guard.WrapOwnerTransaction(fake, p).NewTransactionStoreTransaction()
		require.NoError(t, err)

		err = w.AddTokenRequest(
			t.Context(),
			strings.Repeat("t", 4),
			make([]byte, 5),
			map[string][]byte{"a": make([]byte, 2)},
			map[string][]byte{"p": make([]byte, 3)},
			tokendriver.PPHash(make([]byte, 6)),
		)

		return fake.tx.calls, err
	})
}

func TestGuardBoundsTransactionMutations(t *testing.T) {
	t.Run("owner SetStatus", func(t *testing.T) {
		assertSizeBoundary(t, "SetStatus", 4+6, func(t *testing.T, p guard.Policy) (int, error) {
			t.Helper()
			fake := &fakeOwnerTxStore{}
			err := guard.WrapOwnerTransaction(fake, p).SetStatus(t.Context(), strings.Repeat("t", 4), driver.Confirmed, strings.Repeat("m", 6))

			return fake.calls, err
		})
	})

	t.Run("audit SetStatus", func(t *testing.T) {
		assertSizeBoundary(t, "SetStatus", 4+6, func(t *testing.T, p guard.Policy) (int, error) {
			t.Helper()
			fake := &fakeAuditTxStore{}
			err := guard.WrapAuditTransaction(fake, p).SetStatus(t.Context(), strings.Repeat("t", 4), driver.Confirmed, strings.Repeat("m", 6))

			return fake.queries, err
		})
	})

	t.Run("tx SetStatus", func(t *testing.T) {
		assertSizeBoundary(t, "SetStatus", 4+6, func(t *testing.T, p guard.Policy) (int, error) {
			t.Helper()
			fake := &fakeOwnerTxStore{tx: &fakeStoreTx{}}
			w, err := guard.WrapOwnerTransaction(fake, p).NewTransactionStoreTransaction()
			require.NoError(t, err)
			err = w.SetStatus(t.Context(), strings.Repeat("t", 4), driver.Confirmed, strings.Repeat("m", 6))

			return fake.tx.calls, err
		})
	})

	t.Run("owner ReleaseRecoveryClaim", func(t *testing.T) {
		assertSizeBoundary(t, "ReleaseRecoveryClaim", 4+5+6, func(t *testing.T, p guard.Policy) (int, error) {
			t.Helper()
			fake := &fakeOwnerTxStore{}
			err := guard.WrapOwnerTransaction(fake, p).ReleaseRecoveryClaim(t.Context(), strings.Repeat("t", 4), strings.Repeat("o", 5), strings.Repeat("m", 6))

			return fake.calls, err
		})
	})

	t.Run("audit ReleaseRecoveryClaim", func(t *testing.T) {
		assertSizeBoundary(t, "ReleaseRecoveryClaim", 4+5+6, func(t *testing.T, p guard.Policy) (int, error) {
			t.Helper()
			fake := &fakeAuditTxStore{}
			err := guard.WrapAuditTransaction(fake, p).ReleaseRecoveryClaim(t.Context(), strings.Repeat("t", 4), strings.Repeat("o", 5), strings.Repeat("m", 6))

			return fake.queries, err
		})
	})

	findings := []driver.FindingRecord{{
		Key:     strings.Repeat("k", 2),
		Checker: strings.Repeat("c", 3),
		Code:    strings.Repeat("d", 4),
		TxID:    strings.Repeat("t", 5),
		TokenID: strings.Repeat("i", 6),
		Message: strings.Repeat("m", 7),
	}}
	const findingsSize = 2 + 3 + 4 + 5 + 6 + 7

	t.Run("owner UpsertFindings", func(t *testing.T) {
		assertSizeBoundary(t, "UpsertFindings", findingsSize, func(t *testing.T, p guard.Policy) (int, error) {
			t.Helper()
			fake := &fakeOwnerTxStore{}
			err := guard.WrapOwnerTransaction(fake, p).UpsertFindings(t.Context(), findings, time.Now())

			return fake.calls, err
		})
	})

	t.Run("audit UpsertFindings", func(t *testing.T) {
		assertSizeBoundary(t, "UpsertFindings", findingsSize, func(t *testing.T, p guard.Policy) (int, error) {
			t.Helper()
			fake := &fakeAuditTxStore{}
			err := guard.WrapAuditTransaction(fake, p).UpsertFindings(t.Context(), findings, time.Now())

			return fake.queries, err
		})
	})
}

func TestGuardBoundsQueryMovements(t *testing.T) {
	const maxPage = 10
	p := guard.Policy{MaxPayloadSize: guard.DefaultMaxPayloadSize, MaxPageSize: maxPage}

	for _, name := range []string{"owner", "audit"} {
		t.Run(name, func(t *testing.T) {
			var query func(params driver.QueryMovementsParams) (int, error)
			if name == "owner" {
				fake := &fakeOwnerTxStore{}
				s := guard.WrapOwnerTransaction(fake, p)
				query = func(params driver.QueryMovementsParams) (int, error) {
					_, err := s.QueryMovements(t.Context(), params)

					return fake.queries, err
				}
			} else {
				fake := &fakeAuditTxStore{}
				s := guard.WrapAuditTransaction(fake, p)
				query = func(params driver.QueryMovementsParams) (int, error) {
					_, err := s.QueryMovements(t.Context(), params)

					return fake.queries, err
				}
			}

			calls, err := query(driver.QueryMovementsParams{NumRecords: -1})
			require.Error(t, err)
			require.Zero(t, calls)

			calls, err = query(driver.QueryMovementsParams{NumRecords: maxPage + 1})
			require.Error(t, err)
			require.Zero(t, calls)

			calls, err = query(driver.QueryMovementsParams{NumRecords: maxPage})
			require.NoError(t, err)
			require.Equal(t, 1, calls)

			calls, err = query(driver.QueryMovementsParams{NumRecords: 0})
			require.NoError(t, err)
			require.Equal(t, 2, calls)
		})
	}
}

func TestGuardBoundsHugeBigIntAmount(t *testing.T) {
	// 1 << 10000 has >3000 decimal digits; amountLen must reject it without allocating via big.Int.String().
	huge := new(big.Int).Lsh(big.NewInt(1), 10000)
	fake := &fakeOwnerTxStore{tx: &fakeStoreTx{}}
	w, err := guard.WrapOwnerTransaction(fake, guard.Policy{MaxPayloadSize: 100}).NewTransactionStoreTransaction()
	require.NoError(t, err)

	err = w.AddTransaction(t.Context(), driver.TransactionRecord{Amount: huge})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum")
	require.Zero(t, fake.tx.calls)
}

func TestGuardBoundsIterateSigners(t *testing.T) {
	const maxPage = 10
	p := guard.Policy{MaxPayloadSize: guard.DefaultMaxPayloadSize, MaxPageSize: maxPage}

	fake := &fakeIdentityStore{}
	s := guard.WrapIdentity(fake, p)

	_, err := s.IterateSigners(t.Context(), 0, 0)
	require.Error(t, err)
	require.Zero(t, fake.calls)

	_, err = s.IterateSigners(t.Context(), 0, -5)
	require.Error(t, err)
	require.Zero(t, fake.calls)

	_, err = s.IterateSigners(t.Context(), 0, maxPage+1)
	require.Error(t, err)
	require.Zero(t, fake.calls)

	_, err = s.IterateSigners(t.Context(), 0, maxPage)
	require.NoError(t, err)
	require.Equal(t, 1, fake.calls)
}

type fakeKeyStore struct {
	driver.KeyStore
	calls int
}

func (f *fakeKeyStore) Put(string, any) error {
	f.calls++

	return nil
}

func TestGuardBoundsKeyStorePut(t *testing.T) {
	// "abcd" (4 bytes) + "12345" (5 bytes) => 9 bytes.
	assertSizeBoundary(t, "Put", 4+5, func(t *testing.T, p guard.Policy) (int, error) {
		t.Helper()
		fake := &fakeKeyStore{}
		err := guard.WrapKeyStore(fake, p).Put("abcd", "12345")

		return fake.calls, err
	})

	// Opaque non-JSON-marshalable values are not forced through json.Marshal at the guard layer.
	fake := &fakeKeyStore{}
	require.NoError(t, guard.WrapKeyStore(fake, guard.Policy{MaxPayloadSize: 10}).Put("id", make(chan int)))
	require.Equal(t, 1, fake.calls)
}

type fakeConditionalOwnerTxStore struct {
	fakeOwnerTxStore
	ifPendingCalls int
}

func (f *fakeConditionalOwnerTxStore) SetStatusIfPending(context.Context, string, driver.TxStatus, string) (bool, error) {
	f.ifPendingCalls++

	return true, nil
}

type fakeConditionalAuditTxStore struct {
	fakeAuditTxStore
	ifPendingCalls int
}

func (f *fakeConditionalAuditTxStore) SetStatusIfPending(context.Context, string, driver.TxStatus, string) (bool, error) {
	f.ifPendingCalls++

	return true, nil
}

func TestGuardConditionalSetStatusIfPending(t *testing.T) {
	type condStatus interface {
		SetStatusIfPending(ctx context.Context, txID string, status driver.TxStatus, message string) (bool, error)
	}
	p := guard.Policy{MaxPayloadSize: 16}

	// Plain fakes do not implement SetStatusIfPending, so wrapped stores must not expose it either.
	_, ok := guard.WrapOwnerTransaction(&fakeOwnerTxStore{}, p).(condStatus)
	require.False(t, ok)
	_, ok = guard.WrapAuditTransaction(&fakeAuditTxStore{}, p).(condStatus)
	require.False(t, ok)

	// Conditional stores preserve SetStatusIfPending and enforce payload bounds.
	condOwner := &fakeConditionalOwnerTxStore{}
	csOwner, ok := guard.WrapOwnerTransaction(condOwner, p).(condStatus)
	require.True(t, ok)
	_, err := csOwner.SetStatusIfPending(t.Context(), "tx-1", driver.Confirmed, strings.Repeat("m", 13))
	require.Error(t, err)
	require.Zero(t, condOwner.ifPendingCalls)
	updated, err := csOwner.SetStatusIfPending(t.Context(), "tx-1", driver.Confirmed, strings.Repeat("m", 12))
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, 1, condOwner.ifPendingCalls)

	condAudit := &fakeConditionalAuditTxStore{}
	csAudit, ok := guard.WrapAuditTransaction(condAudit, p).(condStatus)
	require.True(t, ok)
	_, err = csAudit.SetStatusIfPending(t.Context(), "tx-1", driver.Confirmed, strings.Repeat("m", 13))
	require.Error(t, err)
	require.Zero(t, condAudit.ifPendingCalls)
	updated, err = csAudit.SetStatusIfPending(t.Context(), "tx-1", driver.Confirmed, strings.Repeat("m", 12))
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, 1, condAudit.ifPendingCalls)
}

type fakeTokenLockStore struct {
	driver.TokenLockStore
	calls      int
	batchCalls int
}

func (f *fakeTokenLockStore) Lock(context.Context, *token.ID, transaction.ID, string) error {
	f.calls++

	return nil
}

func (f *fakeTokenLockStore) LockAt(context.Context, *token.ID, transaction.ID, string, time.Time) error {
	f.calls++

	return nil
}

type fakeBatchTokenLockStore struct {
	fakeTokenLockStore
}

func (f *fakeBatchTokenLockStore) LockBatch(context.Context, []*token.ID, transaction.ID, string) (driver.BatchLockOutcome, error) {
	f.batchCalls++

	return driver.BatchLockOutcome{}, nil
}

func TestGuardBoundsTokenLock(t *testing.T) {
	p := guard.Policy{MaxPayloadSize: 10}
	require.Nil(t, guard.WrapTokenLock(nil, p))

	fake := &fakeTokenLockStore{}
	g := guard.WrapTokenLock(fake, p)

	require.Error(t, g.Lock(t.Context(), &token.ID{TxId: "123456"}, "12345", ""))
	require.Zero(t, fake.calls)

	require.NoError(t, g.Lock(t.Context(), &token.ID{TxId: "12345"}, "12345", ""))
	require.Equal(t, 1, fake.calls)

	require.Error(t, g.LockAt(t.Context(), &token.ID{TxId: "123456"}, "12345", "", time.Now()))
	require.Equal(t, 1, fake.calls)
	require.NoError(t, g.LockAt(t.Context(), &token.ID{TxId: "12345"}, "12345", "", time.Now()))
	require.Equal(t, 2, fake.calls)

	type batchLocker interface {
		LockBatch(context.Context, []*token.ID, transaction.ID, string) (driver.BatchLockOutcome, error)
	}
	_, ok := g.(batchLocker)
	require.False(t, ok)

	bf := &fakeBatchTokenLockStore{}
	bg, ok := guard.WrapTokenLock(bf, p).(batchLocker)
	require.True(t, ok)
	// Cardinality bypass check: 11 empty token IDs must exceed MaxPayloadSize=10.
	emptyIDs := make([]*token.ID, 11)
	for i := range emptyIDs {
		emptyIDs[i] = &token.ID{}
	}
	_, err := bg.LockBatch(t.Context(), emptyIDs, "", "")
	require.Error(t, err)
	require.Zero(t, bf.batchCalls)

	_, err = bg.LockBatch(t.Context(), []*token.ID{{TxId: "12345"}}, "12345", "")
	require.NoError(t, err)
	require.Equal(t, 1, bf.batchCalls)
}

func TestGuardEmptySliceCardinalityAndNamedKeyStoreValues(t *testing.T) {
	p := guard.Policy{MaxPayloadSize: 10}

	// AddTransaction with 11 zero-value records must be rejected.
	txFake := &fakeStoreTx{}
	auditFake := &fakeAuditTxStore{tx: txFake}
	w, err := guard.WrapAuditTransaction(auditFake, p).NewTransactionStoreTransaction()
	require.NoError(t, err)
	require.Error(t, w.AddTransaction(t.Context(), make([]driver.TransactionRecord, 11)...))
	require.Zero(t, txFake.calls)

	// AddMovement with 11 zero-value records must be rejected.
	require.Error(t, w.AddMovement(t.Context(), make([]driver.MovementRecord, 11)...))
	require.Zero(t, txFake.calls)

	// StoreToken with 11 empty owners must be rejected.
	tokTxFake := &fakeTokenStoreTx{}
	tokStore := guard.WrapToken(&fakeTokenStore{tx: tokTxFake}, p)
	tw, err := tokStore.NewTokenDBTransaction()
	require.NoError(t, err)
	require.Error(t, tw.StoreToken(t.Context(), driver.TokenRecord{}, make([]string, 11)))
	require.Zero(t, tokTxFake.calls)

	// KeyStore.Put with named byte-slice/string types and pointers must be bounded.
	ksFake := &fakeKeyStore{}
	ks := guard.WrapKeyStore(ksFake, p)
	require.Error(t, ks.Put("k", json.RawMessage(strings.Repeat("a", 10))))
	named := token2.Identity(strings.Repeat("b", 10))
	require.Error(t, ks.Put("k", named))
	require.Error(t, ks.Put("k", &named))
	bigStr := strings.Repeat("c", 10)
	require.Error(t, ks.Put("k", &bigStr))
	require.Zero(t, ksFake.calls)
	require.NoError(t, ks.Put("k", json.RawMessage("12345")))
	require.Equal(t, 1, ksFake.calls)
}

type fakeConditionalSQLAuditStore struct {
	fakeConditionalAuditTxStore
	db *sql.DB
}

func (f *fakeConditionalSQLAuditStore) WriteDB() *sql.DB      { return f.db }
func (f *fakeConditionalSQLAuditStore) TablePrefix() string   { return "p" }
func (f *fakeConditionalSQLAuditStore) SkipCreateTable() bool { return false }
func (f *fakeConditionalSQLAuditStore) ExternalSchema() bool  { return false }
func (f *fakeConditionalSQLAuditStore) PrefixedTableName(s string) string {
	return "p_" + s
}

func TestWrapAuditTransaction_PreservesBothWriteDBAndConditionalStatus(t *testing.T) {
	type writeDBProvider interface {
		WriteDB() *sql.DB
		TablePrefix() string
		SkipCreateTable() bool
		ExternalSchema() bool
		PrefixedTableName(string) string
	}
	type condStatus interface {
		SetStatusIfPending(context.Context, string, driver.TxStatus, string) (bool, error)
	}

	raw := &fakeConditionalSQLAuditStore{db: &sql.DB{}}
	wrapped := guard.WrapAuditTransaction(raw, guard.Policy{MaxPayloadSize: 10})

	wp, ok := wrapped.(writeDBProvider)
	require.True(t, ok, "must preserve writeDBProvider when both optional interfaces are implemented")
	require.Equal(t, raw.db, wp.WriteDB())

	cs, ok := wrapped.(condStatus)
	require.True(t, ok, "must preserve conditionalStatusStore when both optional interfaces are implemented")

	_, err := cs.SetStatusIfPending(t.Context(), "123456", driver.Orphan, "12345")
	require.Error(t, err)
	require.Zero(t, raw.ifPendingCalls)

	updated, err := cs.SetStatusIfPending(t.Context(), "tx1", driver.Orphan, "ok")
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, 1, raw.ifPendingCalls)
}
