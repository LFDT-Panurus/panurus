/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard

import (
	"context"
	"time"

	driver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/utils/types/transaction"
	"github.com/LFDT-Panurus/panurus/token/token"
)

type batchTokenLocker interface {
	LockBatch(ctx context.Context, tokenIDs []*token.ID, consumerTxID transaction.ID, walletID string) (driver.BatchLockOutcome, error)
}

// WrapTokenLock wraps a token lock store with the guard policy, preserving
// optional batch-locking capability when the underlying store implements it.
func WrapTokenLock(s driver.TokenLockStore, p Policy) driver.TokenLockStore {
	if s == nil {
		return s
	}
	g := &guardedTokenLockStore{TokenLockStore: s, policy: p}
	if bl, ok := s.(batchTokenLocker); ok {
		return &guardedBatchTokenLockStore{guardedTokenLockStore: g, bl: bl}
	}

	return g
}

type guardedTokenLockStore struct {
	driver.TokenLockStore
	policy Policy
}

// Unwrap returns the store this guard wraps, so a caller can discover the concrete driver.
func (g *guardedTokenLockStore) Unwrap() driver.TokenLockStore { return g.TokenLockStore }

func (g *guardedTokenLockStore) Lock(ctx context.Context, tokenID *token.ID, consumerTxID transaction.ID, walletID string) error {
	size := len(consumerTxID) + len(walletID)
	if tokenID != nil {
		size += len(tokenID.TxId)
	}
	if err := CheckPayload("Lock", size, g.policy.MaxPayloadSize); err != nil {
		return err
	}

	return g.TokenLockStore.Lock(ctx, tokenID, consumerTxID, walletID)
}

func (g *guardedTokenLockStore) LockAt(ctx context.Context, tokenID *token.ID, consumerTxID transaction.ID, walletID string, createdAt time.Time) error {
	size := len(consumerTxID) + len(walletID)
	if tokenID != nil {
		size += len(tokenID.TxId)
	}
	if err := CheckPayload("LockAt", size, g.policy.MaxPayloadSize); err != nil {
		return err
	}

	return g.TokenLockStore.LockAt(ctx, tokenID, consumerTxID, walletID, createdAt)
}

type guardedBatchTokenLockStore struct {
	*guardedTokenLockStore
	bl batchTokenLocker
}

func (g *guardedBatchTokenLockStore) LockBatch(ctx context.Context, tokenIDs []*token.ID, consumerTxID transaction.ID, walletID string) (driver.BatchLockOutcome, error) {
	size := len(consumerTxID) + len(walletID)
	for _, id := range tokenIDs {
		if id != nil {
			size += len(id.TxId)
		}
	}
	if len(tokenIDs) > size {
		size = len(tokenIDs)
	}
	if err := CheckPayload("LockBatch", size, g.policy.MaxPayloadSize); err != nil {
		return driver.BatchLockOutcome{}, err
	}

	return g.bl.LockBatch(ctx, tokenIDs, consumerTxID, walletID)
}
