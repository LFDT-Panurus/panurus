/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sherdlock

import (
	"context"
	"math/big"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/utils/types/transaction"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
)

// Iterator represents a generic iterator with error return and Close method.
//
//go:generate counterfeiter -test -o fake_iterator_test.go -fake-name FakeIterator . Iterator
type Iterator[k any] interface {
	Next() (k, error)
	Close()
}

// TokenLocker interface for token locking operations.
//
//go:generate counterfeiter -test -o fake_token_locker_test.go -fake-name FakeTokenLocker . TokenLocker
type TokenLocker interface {
	// TryLock attempts to lock the token for the selecting wallet (walletID).
	// It returns whether the lock was acquired and, when it was not, the underlying
	// error. When that error wraps token.SelectorRateLimited the selector aborts.
	TryLock(ctx context.Context, tokenID *token2.ID, walletID string) (bool, error)
	UnlockAll(ctx context.Context) error
}

// TokenFetcher interface for fetching tokens.
//
//go:generate counterfeiter -test -o fake_token_fetcher_test.go -fake-name FakeTokenFetcher . TokenFetcher
type TokenFetcher interface {
	UnspentTokensIteratorBy(ctx context.Context, walletID string, currency token2.Type) (Iterator[*token2.UnspentTokenInWallet], error)
	// HasEnoughSpendableTokens reports whether the wallet's total spendable balance of
	// currency is at least target, ignoring locks. See TokenDB's method of the same name
	// for why the selector needs this.
	HasEnoughSpendableTokens(ctx context.Context, walletID string, currency token2.Type, target *big.Int) (bool, error)
}

// FetcherProvider interface for providing fetcher instances.
//
//go:generate counterfeiter -test -o fake_fetcher_provider_test.go -fake-name FakeFetcherProvider . FetcherProvider
type FetcherProvider interface {
	GetFetcher(tmsID token.TMSID) (TokenFetcher, error)
}

// TokenDB interface for database token operations.
//
//go:generate counterfeiter -test -o fake_tokendb_test.go -fake-name FakeTokenDB . TokenDB
type TokenDB interface {
	SpendableTokensIteratorBy(ctx context.Context, walletID string, typ token2.Type) (driver.SpendableTokensIterator, error)
	// HasEnoughSpendableTokens reports whether the wallet's total spendable balance of typ
	// is at least target, ignoring locks. SpendableTokensIteratorBy excludes already-locked
	// tokens (#2395, mechanism 3), so an empty result from it does not prove the wallet has no
	// funds — it may just mean every token is momentarily locked by another process. This
	// method answers the balance question directly, without the lock exclusion, so the
	// selector can fail fast on a wallet that could never cover the request instead of
	// consuming its immediate-retry/backoff budget (see selector.go's use of it).
	HasEnoughSpendableTokens(ctx context.Context, walletID string, typ token2.Type, target *big.Int) (bool, error)
}

// ConfigProvider interface for configuration provider.
//
//go:generate counterfeiter -test -o fake_config_provider_test.go -fake-name FakeConfigProvider . ConfigProvider
type ConfigProvider interface {
	UnmarshalKey(key string, rawVal any) error
}

//go:generate counterfeiter -test -o fake_tms_test.go -fake-name FakeTMS . TMS
type TMS interface {
	ID() token.TMSID
	PublicParameters() *token.PublicParameters
}

// Locker interface for manager locking.
//
//go:generate counterfeiter -test -o fake_locker_test.go -fake-name FakeLocker . Locker
type Locker interface {
	// Lock locks a specific token for the consumer TX on behalf of walletID (the wallet
	// the tokens are selected for). A Locker implementation may use walletID to apply
	// per-wallet policies such as rate limiting, returning an error wrapping
	// token.SelectorRateLimited to make the selection fail fast.
	Lock(ctx context.Context, tokenID *token2.ID, consumerTxID transaction.ID, walletID string) error
	// UnlockByTxID unlocks all tokens locked by the consumer TX
	UnlockByTxID(ctx context.Context, consumerTxID transaction.ID) error
	// Cleanup removes the locks such that either:
	// 1. The transaction that locked that token is valid or invalid;
	// 2. The lock is too old.
	Cleanup(ctx context.Context, leaseExpiry time.Duration) error
	// AcquireCleanupLeadership attempts to acquire leadership for the
	// cleanup tick, so only one replica runs Cleanup per tick. Non-distributed
	// backends (sqlite, in-memory) always grant leadership locally. The lock
	// id (if any) is owned internally by the implementation. See #1798.
	AcquireCleanupLeadership(ctx context.Context) (dbdriver.CleanupLeadership, bool, error)
}

// BatchLocker is optionally implemented by a Locker that can claim several candidate
// tokens in a single call. The selector type-asserts for it and, when present, claims a
// covering window of candidates per round trip instead of one token at a time; when
// absent, it falls back to Locker.Lock unchanged. Every backend that satisfies BatchLocker
// must also satisfy Locker's ordinary single-token behaviour, since callers may mix both.
//
//go:generate counterfeiter -test -o fake_batch_locker_test.go -fake-name FakeBatchLocker . BatchLocker
type BatchLocker interface {
	// LockBatch attempts to lock every token in tokenIDs on behalf of consumerTxID and
	// reports, per candidate, how the claim resolved: the tokens it won, and those it
	// refused as no longer spendable. It never claims a token outside tokenIDs. A backend
	// that cannot separate a stale candidate from a lost race leaves
	// BatchLockOutcome.Stale empty; see dbdriver.BatchLockOutcome. An error may come with a
	// partially populated outcome - the claim can commit before the call fails - and the
	// verdicts in it are authoritative for the locks they name.
	//
	// A backend claiming the batch in one statement may bound how large a batch it accepts
	// and refuse a longer one outright, locking nothing (postgres.MaxLockBatchCandidates),
	// so a caller with more candidates than that must claim them in several windows. The
	// selector's own window cap (maxBatchWindow) is well inside every such bound.
	LockBatch(ctx context.Context, tokenIDs []*token2.ID, consumerTxID transaction.ID, walletID string) (dbdriver.BatchLockOutcome, error)
}

// lockerUnwrapper is implemented by a Locker that wraps another store rather than being one
// (tokenlockdb.StoreService embeds the driver.TokenLockStore interface). Such a wrapper
// promotes only that interface's method set, so an optional capability the concrete driver
// offers beyond it is invisible on the wrapper itself and must be looked for underneath.
type lockerUnwrapper interface {
	Unwrap() dbdriver.TokenLockStore
}

// asBatchLocker reports whether l can claim candidates in batches, looking both at l itself
// and at the store it wraps. The two-step lookup is the whole point: the Locker the manager is
// built with is a *tokenlockdb.StoreService, which satisfies BatchLocker only through the
// driver store it embeds, so asserting on the wrapper alone takes the batch path out of every
// deployment without failing a build or a test. See BatchLocker and lockerUnwrapper.
func asBatchLocker(l Locker) (BatchLocker, bool) {
	if bl, ok := l.(BatchLocker); ok {
		return bl, true
	}
	if u, ok := l.(lockerUnwrapper); ok {
		if inner := u.Unwrap(); inner != nil {
			if bl, ok := inner.(BatchLocker); ok {
				return bl, true
			}
		}
	}

	return nil, false
}

// BatchTokenLocker is optionally implemented by a TokenLocker that can claim several
// candidate tokens for its consumer transaction in a single call. See BatchLocker: this is
// the txID-bound counterpart the selector actually type-asserts s.locker against.
//
//go:generate counterfeiter -test -o fake_batch_token_locker_test.go -fake-name FakeBatchTokenLocker . BatchTokenLocker
type BatchTokenLocker interface {
	TokenLocker
	// TryLockBatch attempts to lock every token in tokenIDs for the selecting wallet
	// (walletID) and reports, per candidate, how the claim resolved. It never claims a
	// token outside tokenIDs. See BatchLocker.LockBatch.
	TryLockBatch(ctx context.Context, tokenIDs []*token2.ID, walletID string) (dbdriver.BatchLockOutcome, error)
}

// TokenSelectorUnlocker interface combines Selector and UnlockAll.
type TokenSelectorUnlocker interface {
	token.Selector
	UnlockAll(ctx context.Context) error
}

// Metrics related interfaces

//go:generate counterfeiter -test -o fake_metrics_counter_test.go -fake-name FakeCounter github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics.Counter
type Counter interface {
	Add(float64)
	With(labelValues ...string) Counter
}

//go:generate counterfeiter -test -o fake_metrics_gauge_test.go -fake-name FakeGauge github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics.Gauge
type Gauge interface {
	Add(float64)
	Set(float64)
	With(labelValues ...string) Gauge
}

//go:generate counterfeiter -test -o fake_metrics_histogram_test.go -fake-name FakeHistogram github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics.Histogram
type Histogram interface {
	Observe(float64)
	With(labelValues ...string) Histogram
}

//go:generate counterfeiter -test -o fake_metrics_provider_test.go -fake-name FakeProvider github.com/LFDT-Panurus/panurus/token/core/common/metrics.Provider
type Provider interface {
	NewCounter(opts struct {
		Namespace  string
		Subsystem  string
		Name       string
		Help       string
		LabelNames []string
		Statsd     struct{ LabelNames []string }
	}) Counter
	NewHistogram(opts struct {
		Namespace  string
		Subsystem  string
		Name       string
		Help       string
		Buckets    []float64
		LabelNames []string
		Statsd     struct{ LabelNames []string }
	}) Histogram
}

//go:generate counterfeiter -test -o fake_spendable_tokens_iterator_test.go -fake-name FakeSpendableTokensIterator github.com/LFDT-Panurus/panurus/token/driver.SpendableTokensIterator
//go:generate counterfeiter -test -o fake_store_service_manager_test.go -fake-name FakeTokenDBStoreServiceManager github.com/LFDT-Panurus/panurus/token/services/storage/tokendb.StoreServiceManager
//go:generate counterfeiter -test -o fake_token_lock_store_service_manager_test.go -fake-name FakeTokenLockStoreServiceManager github.com/LFDT-Panurus/panurus/token/services/storage/tokenlockdb.StoreServiceManager

type StoreServiceManager interface {
	StoreServiceByTMSId(id struct {
		Network   string
		Channel   string
		Namespace string
		Public    bool
	}) (*struct{}, error)
}
