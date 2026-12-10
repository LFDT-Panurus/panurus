/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard

import (
	"context"
	"database/sql"
	"math/big"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	driver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/pagination"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
)

// WrapOwnerTransaction wraps an owner transaction store with the guard policy.
func WrapOwnerTransaction(s driver.TokenTransactionStore, p Policy) driver.TokenTransactionStore {
	if s == nil {
		return s
	}

	return &guardedOwnerTx{TokenTransactionStore: s, policy: p}
}

// WrapAuditTransaction wraps an audit transaction store with the guard policy.
func WrapAuditTransaction(s driver.AuditTransactionStore, p Policy) driver.AuditTransactionStore {
	if s == nil {
		return s
	}

	g := &guardedAuditTx{AuditTransactionStore: s, policy: p}
	if w, ok := s.(writeDBProvider); ok {
		return &guardedSQLAuditTx{guardedAuditTx: g, db: w}
	}

	return g
}

// writeDBProvider mirrors locker.WriteDBProvider.
type writeDBProvider interface {
	WriteDB() *sql.DB
}

// skipCreateTableProvider mirrors locker.SkipCreateTableProvider.
type skipCreateTableProvider interface {
	SkipCreateTable() bool
}

// queryTimeoutProvider mirrors locker.QueryTimeoutProvider.
type queryTimeoutProvider interface {
	QueryTimeout() time.Duration
}

// externalSchemaProvider mirrors locker.ExternalSchemaProvider.
type externalSchemaProvider interface {
	ExternalSchema() bool
}

// migrationProvider mirrors locker.MigrationProvider.
type migrationProvider interface {
	TablePrefix() string
	MigrateOptions() []migrate.Option
}

// guardedSQLAuditTx keeps WriteDB, SkipCreateTable, ExternalSchema, QueryTimeout, TablePrefix and
// MigrateOptions visible through the guard so the postgres auditor locker can still reach the underlying
// *sql.DB and honour the persistence configuration of the store: skipCreateTable, queryTimeout
// and the schema migration.
type guardedSQLAuditTx struct {
	*guardedAuditTx
	db writeDBProvider
}

func (g *guardedSQLAuditTx) WriteDB() *sql.DB {
	return g.db.WriteDB()
}

// SkipCreateTable delegates to the wrapped store. It returns false when the
// wrapped store does not report the flag, the locker's default.
func (g *guardedSQLAuditTx) SkipCreateTable() bool {
	if s, ok := g.AuditTransactionStore.(skipCreateTableProvider); ok {
		return s.SkipCreateTable()
	}

	return false
}

// ExternalSchema delegates to the wrapped store. It returns false, a schema managed by Panurus,
// when the wrapped store does not report it.
func (g *guardedSQLAuditTx) ExternalSchema() bool {
	if s, ok := g.AuditTransactionStore.(externalSchemaProvider); ok {
		return s.ExternalSchema()
	}

	return false
}

// QueryTimeout delegates to the wrapped store. It returns zero, no deadline, when the wrapped store
// does not report one.
func (g *guardedSQLAuditTx) QueryTimeout() time.Duration {
	if s, ok := g.AuditTransactionStore.(queryTimeoutProvider); ok {
		return s.QueryTimeout()
	}

	return 0
}

// TablePrefix delegates to the wrapped store. It returns the empty prefix, the default one, when
// the wrapped store does not report one.
func (g *guardedSQLAuditTx) TablePrefix() string {
	if s, ok := g.AuditTransactionStore.(migrationProvider); ok {
		return s.TablePrefix()
	}

	return ""
}

// MigrateOptions delegates to the wrapped store. It returns no options when the wrapped store does
// not report any.
func (g *guardedSQLAuditTx) MigrateOptions() []migrate.Option {
	if s, ok := g.AuditTransactionStore.(migrationProvider); ok {
		return s.MigrateOptions()
	}

	return nil
}

type guardedOwnerTx struct {
	driver.TokenTransactionStore
	policy Policy
}

func (g *guardedOwnerTx) QueryTransactions(ctx context.Context, params driver.QueryTransactionsParams, p driver2.Pagination) (*driver2.PageIterator[*driver.TransactionRecord], error) {
	if err := pagination.ValidateLimited(p, g.policy.MaxPageSize); err != nil {
		return nil, err
	}

	return g.TokenTransactionStore.QueryTransactions(ctx, params, p)
}

// QueryTokenRequests is intentionally not row-capped on either transaction store
// and delegates to the embedded store unchanged: QueryTokenRequestsParams carries
// only a status filter, with no page size or cursor, so a caller that hits a cap
// cannot page around it. Bounding this read needs a SQL-level LIMIT on the query
// itself (tracked follow-up). QueryTransactions above is capped instead, because
// it does take a pagination argument, so rejecting an unbounded page is actionable.

func (g *guardedOwnerTx) AddTransactionEndorsementAck(ctx context.Context, txID string, endorser token.Identity, sigma []byte) error {
	if err := CheckPayload("AddTransactionEndorsementAck", len(txID)+len(endorser)+len(sigma), g.policy.MaxPayloadSize); err != nil {
		return err
	}

	return g.TokenTransactionStore.AddTransactionEndorsementAck(ctx, txID, endorser, sigma)
}

func (g *guardedOwnerTx) NewTransactionStoreTransaction() (driver.TransactionStoreTransaction, error) {
	w, err := g.TokenTransactionStore.NewTransactionStoreTransaction()
	if err != nil {
		return nil, err
	}

	return &guardedStoreTx{TransactionStoreTransaction: w, policy: g.policy}, nil
}

type guardedAuditTx struct {
	driver.AuditTransactionStore
	policy Policy
}

func (g *guardedAuditTx) QueryTransactions(ctx context.Context, params driver.QueryTransactionsParams, p driver2.Pagination) (*driver2.PageIterator[*driver.TransactionRecord], error) {
	if err := pagination.ValidateLimited(p, g.policy.MaxPageSize); err != nil {
		return nil, err
	}

	return g.AuditTransactionStore.QueryTransactions(ctx, params, p)
}

func (g *guardedAuditTx) NewTransactionStoreTransaction() (driver.TransactionStoreTransaction, error) {
	w, err := g.AuditTransactionStore.NewTransactionStoreTransaction()
	if err != nil {
		return nil, err
	}

	return &guardedStoreTx{TransactionStoreTransaction: w, policy: g.policy}, nil
}

// guardedStoreTx enforces the write payload limit on the atomic write path used
// by both the owner and audit transaction stores.
type guardedStoreTx struct {
	driver.TransactionStoreTransaction
	policy Policy
}

func (w *guardedStoreTx) AddTransaction(ctx context.Context, records ...driver.TransactionRecord) error {
	// The summed fields mirror the columns the SQL store actually persists for a
	// transaction row (tx_id, sender/recipient EID, token type, amount); the
	// record's metadata maps are stored via AddTokenRequest, which is guarded
	// separately, so they are deliberately not counted here.
	size := 0
	for _, r := range records {
		size += len(r.TxID) + len(r.SenderEID) + len(r.RecipientEID) + len(r.TokenType) + amountLen(r.Amount)
	}
	if err := CheckPayload("AddTransaction", size, w.policy.MaxPayloadSize); err != nil {
		return err
	}

	return w.TransactionStoreTransaction.AddTransaction(ctx, records...)
}

func (w *guardedStoreTx) AddMovement(ctx context.Context, records ...driver.MovementRecord) error {
	size := 0
	for _, r := range records {
		size += len(r.TxID) + len(r.EnrollmentID) + len(r.TokenType) + amountLen(r.Amount)
	}
	if err := CheckPayload("AddMovement", size, w.policy.MaxPayloadSize); err != nil {
		return err
	}

	return w.TransactionStoreTransaction.AddMovement(ctx, records...)
}

func (w *guardedStoreTx) AddTokenRequest(ctx context.Context, txID string, tr []byte, applicationMetadata, publicMetadata map[string][]byte, ppHash tdriver.PPHash) error {
	size := len(tr) + BlobMapSize(applicationMetadata) + BlobMapSize(publicMetadata)
	if err := CheckPayload("AddTokenRequest", size, w.policy.MaxPayloadSize); err != nil {
		return err
	}

	return w.TransactionStoreTransaction.AddTokenRequest(ctx, txID, tr, applicationMetadata, publicMetadata, ppHash)
}

// amountLen returns the decimal-string length of a token amount, treating a nil
// amount as zero-length (the underlying store validates the amount itself).
func amountLen(amount *big.Int) int {
	if amount == nil {
		return 0
	}

	return len(amount.String())
}
