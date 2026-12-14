/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard

import (
	"context"
	"time"

	driver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
)

// WrapToken wraps a token store with the guard policy.
func WrapToken(s driver.TokenStore, p Policy) driver.TokenStore {
	if s == nil {
		return s
	}

	return &guardedTokenStore{TokenStore: s, policy: p}
}

type guardedTokenStore struct {
	driver.TokenStore
	policy Policy
}

// Token-store streaming reads are intentionally not row-capped: their consumers
// (selectors, integrity checks, token upgrade) drain them in full, so a cap would
// break a legitimate read once a wallet holds more than MaxPageSize tokens. They
// delegate to the embedded store unchanged. Writes are still payload-capped below.

// --- writes: cap payload size ---

func (g *guardedTokenStore) StorePublicParams(ctx context.Context, raw []byte) error {
	if err := CheckPayload("StorePublicParams", len(raw), g.policy.MaxPayloadSize); err != nil {
		return err
	}

	return g.TokenStore.StorePublicParams(ctx, raw)
}

func (g *guardedTokenStore) StoreCertifications(ctx context.Context, certifications map[*token.ID][]byte) error {
	size := 0
	for k, v := range certifications {
		if k != nil {
			size += len(k.TxId)
		}
		size += len(v)
	}
	if len(certifications) > size {
		size = len(certifications)
	}
	if err := CheckPayload("StoreCertifications", size, g.policy.MaxPayloadSize); err != nil {
		return err
	}

	return g.TokenStore.StoreCertifications(ctx, certifications)
}

func (g *guardedTokenStore) DeleteTokens(ctx context.Context, deletedBy string, toDelete ...*token.ID) error {
	size := len(deletedBy)
	for _, id := range toDelete {
		if id != nil {
			size += len(id.TxId)
		}
	}
	if len(toDelete) > size {
		size = len(toDelete)
	}
	if err := CheckPayload("DeleteTokens", size, g.policy.MaxPayloadSize); err != nil {
		return err
	}

	return g.TokenStore.DeleteTokens(ctx, deletedBy, toDelete...)
}

func (g *guardedTokenStore) MarkTokenCleaned(ctx context.Context, txID string, index uint64, cleanedBy string) error {
	if err := CheckPayload("MarkTokenCleaned", len(txID)+len(cleanedBy), g.policy.MaxPayloadSize); err != nil {
		return err
	}

	return g.TokenStore.MarkTokenCleaned(ctx, txID, index, cleanedBy)
}

func (g *guardedTokenStore) GetDeletedTokensPendingSKICleanup(ctx context.Context, olderThan time.Duration, limit int) ([]driver.DeletedToken, error) {
	if err := checkLimit("GetDeletedTokensPendingSKICleanup", limit, g.policy.MaxPageSize); err != nil {
		return nil, err
	}

	return g.TokenStore.GetDeletedTokensPendingSKICleanup(ctx, olderThan, limit)
}

func (g *guardedTokenStore) NewTokenDBTransaction() (driver.TokenStoreTransaction, error) {
	w, err := g.TokenStore.NewTokenDBTransaction()
	if err != nil {
		return nil, err
	}

	return wrapTokenStoreTx(w, g.policy), nil
}

func (g *guardedTokenStore) ContinueTokenDBTransaction(tx driver.Transaction) (driver.TokenStoreTransaction, error) {
	w, err := g.TokenStore.ContinueTokenDBTransaction(tx)
	if err != nil {
		return nil, err
	}

	return wrapTokenStoreTx(w, g.policy), nil
}

func wrapTokenStoreTx(w driver.TokenStoreTransaction, p Policy) driver.TokenStoreTransaction {
	g := &guardedTokenStoreTx{TokenStoreTransaction: w, policy: p}
	if inserter, ok := w.(driver.TokenInserter); ok {
		return &guardedTokenInserterTx{guardedTokenStoreTx: g, inserter: inserter}
	}

	return g
}

type guardedTokenStoreTx struct {
	driver.TokenStoreTransaction
	policy Policy
}

func checkStoreTokenPayload(tr driver.TokenRecord, owners []string, maxPayloadSize int) error {
	size := len(tr.TxID) + len(tr.IssuerRaw) + len(tr.OwnerRaw) + len(tr.OwnerIdentity) +
		len(tr.OwnerType) + len(tr.OwnerWalletID) + len(tr.Ledger) + len(tr.LedgerFormat) +
		len(tr.LedgerMetadata) + len(tr.Quantity) + len(tr.Type) + amountLen(tr.Amount)
	for _, o := range owners {
		size += len(o)
	}
	if len(owners) > size {
		size = len(owners)
	}

	return CheckPayload("StoreToken", size, maxPayloadSize)
}

func (w *guardedTokenStoreTx) Delete(ctx context.Context, tokenID token.ID, deletedBy string) error {
	if err := CheckPayload("Delete", len(tokenID.TxId)+len(deletedBy), w.policy.MaxPayloadSize); err != nil {
		return err
	}

	return w.TokenStoreTransaction.Delete(ctx, tokenID, deletedBy)
}

func (w *guardedTokenStoreTx) StoreToken(ctx context.Context, tr driver.TokenRecord, owners []string) error {
	if err := checkStoreTokenPayload(tr, owners, w.policy.MaxPayloadSize); err != nil {
		return err
	}

	return w.TokenStoreTransaction.StoreToken(ctx, tr, owners)
}

// guardedTokenInserterTx is returned only when the wrapped transaction itself
// implements driver.TokenInserter, preserving optional interface assertions.
type guardedTokenInserterTx struct {
	*guardedTokenStoreTx
	inserter driver.TokenInserter
}

func (w *guardedTokenInserterTx) StoreTokenIfAbsent(ctx context.Context, tr driver.TokenRecord, owners []string) (bool, error) {
	if err := checkStoreTokenPayload(tr, owners, w.policy.MaxPayloadSize); err != nil {
		return false, err
	}

	return w.inserter.StoreTokenIfAbsent(ctx, tr, owners)
}
