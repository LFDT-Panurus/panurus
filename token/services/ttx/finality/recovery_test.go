/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality_test

import (
	"context"
	"encoding/base64"
	"testing"

	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	"github.com/LFDT-Panurus/panurus/token/services/ttx/finality"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestTTXRecoveryHandler_Recover_ValidTransaction_CachedRequest(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx123"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	mockTx := &TransactionStoreTransaction{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil, // metrics provider is nil-safe
	)

	// Setup test data
	msgToSign := []byte("message")
	// Compute the expected hash and decode it to get the raw bytes
	expectedHashString := utils.Hashable(msgToSign).String()
	tokenRequestHash, err := base64.StdEncoding.DecodeString(expectedHashString)
	require.NoError(t, err)
	mockRequest := &token.Request{}

	// Mock expectations
	mockNetwork.GetTransactionStatusReturns(network.Valid, tokenRequestHash, "", nil)
	mockTokens.GetCachedTokenRequestReturns(mockRequest, msgToSign)
	mockTTXDB.NewTransactionReturns(mockTx, nil)
	publishedAfterCommits := -1
	mockTokens.AppendValidReturns(func(context.Context) { publishedAfterCommits = mockTx.CommitCallCount() }, nil)
	mockTx.SetStatusReturns(nil)
	mockTx.CommitReturns(nil)
	mockTTXDB.SetStatusReturns(nil)

	// Execute
	recoverErr := handler.Recover(ctx, txID)

	// Verify
	require.NoError(t, recoverErr)
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 1, mockTokens.GetCachedTokenRequestCallCount())
	require.Equal(t, 1, mockTTXDB.NewTransactionCallCount())
	require.Equal(t, 1, mockTokens.AppendValidCallCount())
	require.Equal(t, 1, mockTx.SetStatusCallCount())
	require.Equal(t, 1, mockTx.CommitCallCount())
	require.Equal(t, 0, mockTTXDB.SetStatusCallCount())
	// the token events must be published, and only once the transaction was committed
	require.Equal(t, 1, publishedAfterCommits)
}

func TestTTXRecoveryHandler_Recover_ValidTransaction_LoadFromDB(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx456"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	mockTx := &TransactionStoreTransaction{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Setup test data
	tokenRequestRaw := []byte("raw_request")
	msgToSign := []byte("message")
	expectedHashString := utils.Hashable(msgToSign).String()
	tokenRequestHash, err := base64.StdEncoding.DecodeString(expectedHashString)
	require.NoError(t, err)
	mockRequest := &token.Request{}

	// Mock expectations
	mockNetwork.GetTransactionStatusReturns(network.Valid, tokenRequestHash, "", nil)
	mockTokens.GetCachedTokenRequestReturns(nil, nil) // Not cached
	mockTTXDB.GetTokenRequestReturns(tokenRequestRaw, nil)
	mockHasher.ProcessTokenRequestReturns(mockRequest, msgToSign, nil)
	mockTTXDB.NewTransactionReturns(mockTx, nil)
	publishedAfterCommits := -1
	mockTokens.AppendValidReturns(func(context.Context) { publishedAfterCommits = mockTx.CommitCallCount() }, nil)
	mockTx.SetStatusReturns(nil)
	mockTx.CommitReturns(nil)
	mockTTXDB.SetStatusReturns(nil)

	// Execute
	err = handler.Recover(ctx, txID)

	// Verify
	require.NoError(t, err)
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 1, mockTokens.GetCachedTokenRequestCallCount())
	require.Equal(t, 1, mockTTXDB.GetTokenRequestCallCount())
	require.Equal(t, 1, mockHasher.ProcessTokenRequestCallCount())
	require.Equal(t, 1, mockTTXDB.NewTransactionCallCount())
	require.Equal(t, 1, mockTokens.AppendValidCallCount())
	require.Equal(t, 1, mockTx.SetStatusCallCount())
	require.Equal(t, 1, mockTx.CommitCallCount())
	require.Equal(t, 0, mockTTXDB.SetStatusCallCount())
	// the token events must be published, and only once the transaction was committed
	require.Equal(t, 1, publishedAfterCommits)
}

// fakeSelectorManager is a minimal token.SelectorManager that records every
// txID it was asked to Unlock, for asserting the #2395 mechanism-4 fix: locks
// must be released once a transaction's status is terminal, not just left to
// the lease-expiry sweep.
type fakeSelectorManager struct {
	unlockCalls []string
	unlockErr   error
}

func (f *fakeSelectorManager) NewSelector(_ string) (token.Selector, error) { return nil, nil }

func (f *fakeSelectorManager) Unlock(_ context.Context, id string) error {
	f.unlockCalls = append(f.unlockCalls, id)

	return f.unlockErr
}

func (f *fakeSelectorManager) Close(_ string) error { return nil }

// TestTTXRecoveryHandler_Recover_ReleasesLocksOnConfirmed is the regression
// test for #2395 mechanism 4: a transaction recovered as Confirmed must
// release the locks it took during selection immediately, rather than
// leaving them for the 3-minute lease-expiry sweep.
func TestTTXRecoveryHandler_Recover_ReleasesLocksOnConfirmed(t *testing.T) {
	ctx := context.Background()
	txID := "tx-confirmed"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	mockTx := &TransactionStoreTransaction{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	sm := &fakeSelectorManager{}
	smProvider := &finality.FakeSelectorManagerProvider{}
	smProvider.SelectorManagerReturns(sm, nil)

	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		smProvider,
		tracer,
		nil,
	)

	msgToSign := []byte("message")
	expectedHashString := utils.Hashable(msgToSign).String()
	tokenRequestHash, err := base64.StdEncoding.DecodeString(expectedHashString)
	require.NoError(t, err)

	mockNetwork.GetTransactionStatusReturns(network.Valid, tokenRequestHash, "", nil)
	mockTokens.GetCachedTokenRequestReturns(&token.Request{}, msgToSign)
	mockTTXDB.NewTransactionReturns(mockTx, nil)
	mockTokens.AppendValidReturns(nil, nil)
	mockTx.SetStatusReturns(nil)
	mockTx.CommitReturns(nil)

	require.NoError(t, handler.Recover(ctx, txID))
	require.Equal(t, []string{txID}, sm.unlockCalls,
		"a confirmed transaction must release its selection locks (#2395 mechanism 4)")
}

// TestTTXRecoveryHandler_Recover_ReleasesLocksOnDeleted is the Deleted-status
// counterpart: a failed transaction must also release its locks, since it
// will never spend the tokens it selected.
func TestTTXRecoveryHandler_Recover_ReleasesLocksOnDeleted(t *testing.T) {
	ctx := context.Background()
	txID := "tx-deleted"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	sm := &fakeSelectorManager{}
	smProvider := &finality.FakeSelectorManagerProvider{}
	smProvider.SelectorManagerReturns(sm, nil)

	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		smProvider,
		tracer,
		nil,
	)

	mockNetwork.GetTransactionStatusReturns(network.Invalid, nil, "rejected", nil)
	mockTTXDB.SetStatusReturns(nil)

	require.NoError(t, handler.Recover(ctx, txID))
	require.Equal(t, []string{txID}, sm.unlockCalls,
		"a deleted transaction must also release its selection locks (#2395 mechanism 4)")
}

// TestTTXRecoveryHandler_Recover_LockReleaseErrorDoesNotFailRecovery verifies
// that a failure to release locks is logged and swallowed, not propagated:
// releasing locks is a best-effort cleanup and must never fail the
// settlement path, mirroring Transaction.Release's existing error handling.
func TestTTXRecoveryHandler_Recover_LockReleaseErrorDoesNotFailRecovery(t *testing.T) {
	ctx := context.Background()
	txID := "tx-unlock-fails"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	sm := &fakeSelectorManager{unlockErr: errors.New("store unavailable")}
	smProvider := &finality.FakeSelectorManagerProvider{}
	smProvider.SelectorManagerReturns(sm, nil)

	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		smProvider,
		tracer,
		nil,
	)

	mockNetwork.GetTransactionStatusReturns(network.Invalid, nil, "rejected", nil)
	mockTTXDB.SetStatusReturns(nil)

	require.NoError(t, handler.Recover(ctx, txID))
	require.Equal(t, []string{txID}, sm.unlockCalls)
}

// TestTTXRecoveryHandler_Recover_ShadowedForgery_StaysConfirmed is the recovery-layer
// regression for #2647: a forged envelope ordered ahead of the honest one in the
// same block makes a point lookup return BAD_PROPOSAL_TXID for a transaction that is
// in fact committed Valid. fabric-smart-client's Ledger.GetTransactionByID resolves
// the shadowing VALID envelope (see committer.ShadowedEnvelopes), so the network
// reports the txID Valid with the honest envelope's token request hash; recovery must
// then leave the transaction Confirmed — not Deleted, as it did when the forgery's
// Invalid verdict reached this handler. This test pins that handler behaviour
// independently of where the shadowing is resolved.
func TestTTXRecoveryHandler_Recover_ShadowedForgery_StaysConfirmed(t *testing.T) {
	ctx := context.Background()
	txID := "tx-shadowed"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	mockTx := &TransactionStoreTransaction{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// The honest envelope's token request hash, as the fixed ledger lookup returns it.
	msgToSign := []byte("message")
	tokenRequestHash, err := base64.StdEncoding.DecodeString(utils.Hashable(msgToSign).String())
	require.NoError(t, err)

	// The network reports Valid with the honest envelope's hash, which is what
	// GetTransactionStatus now returns for a forged-then-honest block.
	mockNetwork.GetTransactionStatusReturns(network.Valid, tokenRequestHash, "", nil)
	mockTokens.GetCachedTokenRequestReturns(&token.Request{}, msgToSign)
	mockTTXDB.NewTransactionReturns(mockTx, nil)
	mockTokens.AppendValidReturns(nil, nil)
	mockTx.SetStatusReturns(nil)
	mockTx.CommitReturns(nil)

	require.NoError(t, handler.Recover(ctx, txID))

	// Confirmed: the token request was applied and committed, and the status was
	// never set to Deleted.
	require.Equal(t, 1, mockTx.CommitCallCount(), "the honest transaction must be committed")
	require.Equal(t, 0, mockTTXDB.SetStatusCallCount(),
		"a confirmed transaction must not have its status overwritten (never Deleted)")
}

func TestTTXRecoveryHandler_Recover_InvalidTransaction(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx789"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Mock expectations
	mockNetwork.GetTransactionStatusReturns(network.Invalid, nil, "invalid tx", nil)
	mockTTXDB.SetStatusReturns(nil)

	// Execute
	err := handler.Recover(ctx, txID)

	// Verify
	require.NoError(t, err)
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 0, mockTokens.GetCachedTokenRequestCallCount()) // Should not check cache for invalid tx
	require.Equal(t, 1, mockTTXDB.SetStatusCallCount())

	// Verify SetStatus was called with Deleted
	_, actualTxID, actualStatus, _ := mockTTXDB.SetStatusArgsForCall(0)
	require.Equal(t, txID, actualTxID)
	require.Equal(t, dbdriver.Deleted, actualStatus)
}

func TestTTXRecoveryHandler_Recover_BusyTransaction(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx_busy"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Mock expectations - Busy status
	mockNetwork.GetTransactionStatusReturns(network.Busy, nil, "", nil)

	// Execute
	err := handler.Recover(ctx, txID)

	// Verify - should return nil (graceful handling) for non-finalized transaction
	// This allows the transaction to be retried on the next scan without error churn
	require.NoError(t, err)
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 0, mockTTXDB.SetStatusCallCount()) // Should not update status for Busy
}

func TestTTXRecoveryHandler_Recover_NetworkError(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx_error"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Mock expectations - network error
	expectedErr := errors.New("network connection failed")
	mockNetwork.GetTransactionStatusReturns(0, nil, "", expectedErr)

	// Execute
	err := handler.Recover(ctx, txID)

	// Verify
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to get transaction status")
	require.Contains(t, err.Error(), "network connection failed")
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
}

func TestTTXRecoveryHandler_Recover_HashMismatch(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx_hash_mismatch"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Setup test data with mismatched hashes
	tokenRequestHash := []byte("wrong_hash")
	msgToSign := []byte("message")
	mockRequest := &token.Request{}

	// Mock expectations
	mockNetwork.GetTransactionStatusReturns(network.Valid, tokenRequestHash, "", nil)
	mockTokens.GetCachedTokenRequestReturns(mockRequest, msgToSign)
	mockTTXDB.SetStatusReturns(nil)

	// Execute
	err := handler.Recover(ctx, txID)

	// Verify
	require.NoError(t, err) // Should not error, but mark as Deleted
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 1, mockTokens.GetCachedTokenRequestCallCount())
	require.Equal(t, 0, mockTokens.AppendValidCallCount()) // Should not append due to hash mismatch
	require.Equal(t, 1, mockTTXDB.SetStatusCallCount())

	// Verify SetStatus was called with Deleted due to hash mismatch
	_, actualTxID, actualStatus, actualMessage := mockTTXDB.SetStatusArgsForCall(0)
	require.Equal(t, txID, actualTxID)
	require.Equal(t, dbdriver.Deleted, actualStatus)
	require.Contains(t, actualMessage, "token requests do not match")
}

func TestTTXRecoveryHandler_Recover_GetTokenRequestError(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx_db_error"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Mock expectations
	mockNetwork.GetTransactionStatusReturns(network.Valid, []byte("hash"), "", nil)
	mockTokens.GetCachedTokenRequestReturns(nil, nil) // Not cached
	expectedErr := errors.New("database error")
	mockTTXDB.GetTokenRequestReturns(nil, expectedErr)

	// Execute
	err := handler.Recover(ctx, txID)

	// Verify
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed retrieving token request")
	require.Contains(t, err.Error(), "database error")
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 1, mockTTXDB.GetTokenRequestCallCount())
}

func TestTTXRecoveryHandler_Recover_AppendError(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx_append_error"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	mockTx := &TransactionStoreTransaction{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Setup test data
	msgToSign := []byte("message")
	// Compute the expected hash and decode it to get the raw bytes
	expectedHashString := utils.Hashable(msgToSign).String()
	tokenRequestHash, err := base64.StdEncoding.DecodeString(expectedHashString)
	require.NoError(t, err)
	mockRequest := &token.Request{}

	// Mock expectations
	mockNetwork.GetTransactionStatusReturns(network.Valid, tokenRequestHash, "", nil)
	mockTokens.GetCachedTokenRequestReturns(mockRequest, msgToSign)
	mockTTXDB.NewTransactionReturns(mockTx, nil)
	expectedErr := errors.New("append failed")
	mockTokens.AppendValidReturns(nil, expectedErr)

	// Execute
	recoverErr := handler.Recover(ctx, txID)

	// Verify
	require.Error(t, recoverErr)
	require.Contains(t, recoverErr.Error(), "failed to append valid token request to token db")
	require.Contains(t, recoverErr.Error(), "append failed")
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 1, mockTTXDB.NewTransactionCallCount())
	require.Equal(t, 1, mockTokens.AppendValidCallCount())
	require.Equal(t, 0, mockTTXDB.SetStatusCallCount()) // Should not update status due to append error
}

func TestTTXRecoveryHandler_Recover_SetStatusError(t *testing.T) {
	// Setup
	ctx := context.Background()
	txID := "tx_setstatus_error"
	namespace := "testns"
	tmsID := token.TMSID{Network: "testnet", Channel: "testchannel", Namespace: "testns"}

	// Create mocks
	mockNetwork := &finality.FakeNetwork{}
	mockHasher := &finality.FakeTokenRequestHasher{}
	mockTTXDB := &finality.FakeTransactionDB{}
	mockTokens := &finality.FakeTokensService{}
	logger := logging.MustGetLogger()
	tracer := noop.NewTracerProvider().Tracer("test")

	// Create handler
	handler := finality.NewTTXRecoveryHandler(
		logger,
		mockNetwork,
		namespace,
		mockHasher,
		tmsID,
		mockTTXDB,
		mockTokens,
		&finality.FakeSelectorManagerProvider{},
		tracer,
		nil,
	)

	// Mock expectations
	mockNetwork.GetTransactionStatusReturns(network.Invalid, nil, "invalid", nil)
	expectedErr := errors.New("set status failed")
	mockTTXDB.SetStatusReturns(expectedErr)

	// Execute
	err := handler.Recover(ctx, txID)

	// Verify
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to set status")
	require.Contains(t, err.Error(), "set status failed")
	require.Equal(t, 1, mockNetwork.GetTransactionStatusCallCount())
	require.Equal(t, 1, mockTTXDB.SetStatusCallCount())
}

// TestTTXRecoveryHandler_Recover_NotFoundClassification checks that only the
// ledger's not-found answer is reported as storage.ErrTxNotFound.
func TestTTXRecoveryHandler_Recover_NotFoundClassification(t *testing.T) {
	cause := errors.New("ledger failure")
	for name, tc := range map[string]struct {
		err      error
		notFound bool
	}{
		"ledger not found": {err: errors.Join(network.ErrTxNotFound, cause), notFound: true},
		"other error":      {err: cause, notFound: false},
	} {
		t.Run(name, func(t *testing.T) {
			mockNetwork := &finality.FakeNetwork{}
			mockNetwork.GetTransactionStatusReturns(network.Unknown, nil, "", tc.err)
			handler := finality.NewTTXRecoveryHandler(
				logging.MustGetLogger(), mockNetwork, "testns", &finality.FakeTokenRequestHasher{},
				token.TMSID{}, &finality.FakeTransactionDB{}, &finality.FakeTokensService{},
				&finality.FakeSelectorManagerProvider{}, noop.NewTracerProvider().Tracer("test"), nil,
			)

			err := handler.Recover(context.Background(), "tx1")

			require.Error(t, err)
			require.Equal(t, tc.notFound, errors.Is(err, storage.ErrTxNotFound))
			require.ErrorIs(t, err, tc.err)
		})
	}
}
