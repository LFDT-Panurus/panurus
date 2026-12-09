# Selector Resource Limits

## Overview

Token selection acquires a short-lived *lock* on each candidate token so that two
concurrent transactions do not try to spend the same token. Under load, a single
wallet can drive a large number of selection/lock requests. To protect the lock store,
to enforce fairness between wallets, or to integrate with an existing quota system,
Panurus offers two ways to throttle this:

1. A **built-in per-wallet rate limiter**, activated from configuration. It is a token
   bucket per wallet, in process, and it is **disabled by default**.
2. A **fail-fast contract**, `token.SelectorRateLimited`, plus a **wallet-id-aware lock
   function**. Both selector drivers (simple and sherdlock) pass the wallet id the tokens
   are being selected for into the lock function, and abort the selection immediately
   when a lock is denied with an error wrapping that sentinel. For the sherdlock selector,
   the lock store behind that function comes from the token lock storage driver, so a
   custom `TokenLockStore` is the integration point for applications that would rather
   reuse the rate-limiting infrastructure they already run (for example a Redis-backed
   limiter shared across processes).

## The built-in limiter

Package `token/internal/selector/ratelimit`. One **selection request** — one
`Selector.Select` call — costs one unit from the bucket of the wallet it selects for,
regardless of how many tokens the request ends up locking or how many times the selector
retries internally on contention. Deliberately *not* per token lock attempt: charging
there would make a large transfer cost more than a small one and would let the selector's
own contention retries drain a wallet's allowance.

Properties worth knowing:

- **Per wallet, per TMS.** Buckets are keyed by the wallet id *and* the TMS id, so the
  same wallet id in two networks or namespaces gets two independent allowances.
- **Bounded memory.** Buckets are created on first use and pruned without any background
  goroutine: idle ones (idle for at least `rateLimitIdleTimeout`, default 5m) are swept
  during ordinary access, and a hard cap (`rateLimitMaxBuckets`) evicts the least recently
  used ones if the sweep is not enough.
- **Unlocking is never throttled.** Only `Select` is metered; `Unlock` and `Close` pass
  through, so a throttled wallet can always clean up after itself.
- **Empty wallet ids are never throttled.**
- **Nothing is leaked on a denial.** The request is rejected before the selector runs, so
  no token is locked and there is nothing to release.

### Enabling it from configuration

Under `token.selector` (see [../configuration.md](../configuration.md)):

```yaml
token:
  selector:
    driver: sherdlock
    # Enables the limiter with the defaults below.
    rateLimitEnabled: true
    # Selection requests per second per wallet. A positive value implies rateLimitEnabled: true.
    # Defaults to 100.
    rateLimit: 100
    # Back-to-back requests allowed to one wallet. Defaults to 2 × rateLimit, so 200.
    rateLimitBurst: 200
    # Maximum number of per-wallet buckets held in memory. Defaults to 4096.
    rateLimitMaxBuckets: 4096
    # How long an idle bucket is kept before it becomes eligible for eviction. Has no effect
    # unless rate limiting is enabled, and may be raised further to the bucket refill
    # duration. Defaults to 5m.
    rateLimitIdleTimeout: 5m
```

Omitting all five keys, which is the default, leaves selection unmetered.

### No code-level options

The selector implementations, the limiter included, live under `token/internal/selector`
and are not part of the public API (#2740). The configuration above is the only way to
turn the built-in limiter on, and a custom limiter cannot be plugged in from outside
Panurus. For a cluster-wide budget, throttle in a custom `TokenLockStore`
([below](#integrating-your-own-rate-limiting-in-the-lock-store)).

## The fail-fast contract

`token/selector.go` defines:

```go
// SelectorRateLimited is the contract error returned (directly or wrapped) to deny a
// selection for policy reasons such as rate limiting or quota.
var SelectorRateLimited = errors.New("selection rate limit exceeded")
```

When a `Locker` returns an error `e` with `errors.Is(e, token.SelectorRateLimited)`, the
selector:

- stops iterating candidate tokens,
- releases any tokens it already locked for this request, and
- returns `e` to the caller.

Any *other* error from the lock function keeps the existing semantics: the token is
treated as unavailable (e.g. already locked by another transaction) and selection
continues / retries as before.

## The lock function

Both selector drivers route through a `Locker` whose lock function receives the
wallet id, so a lock implementation can apply per-wallet policies of its own — per token
lock rather than per selection request. The simple selector's `Locker` is internal; the
sherdlock selector's lock store is a storage driver type and can be replaced.

**Simple selector** — `token/internal/selector/simple/selector.go`:

```go
type Locker interface {
    // Lock locks the token id for the consumer transaction txID on behalf of owner
    // (ownerFilter.ID()). Return an error wrapping token.SelectorRateLimited to deny
    // the lock and make the selection fail fast.
    Lock(ctx context.Context, owner string, id *token.ID, txID string, reclaim bool) (string, error)
    UnlockIDs(ctx context.Context, owner string, ids ...*token.ID) []*token.ID
    UnlockByTxID(ctx context.Context, txID string)
    IsLocked(id *token.ID) bool
}
```

**Sherdlock selector** — the lock store it drives is
`token/services/storage/db/driver/token.go` `TokenLockStore`:

```go
type TokenLockStore interface {
    common.DBObject
    // Lock locks tokenID for consumerTxID on behalf of walletID. A custom store may use
    // walletID to throttle per wallet, returning an error wrapping token.SelectorRateLimited.
    Lock(ctx context.Context, tokenID *token.ID, consumerTxID transaction.ID, walletID string) error
    UnlockByTxID(ctx context.Context, consumerTxID transaction.ID) error
    Cleanup(ctx context.Context, leaseExpiry time.Duration) error
}
```

The built-in in-memory locker and the SQL-backed `TokenLockStore` accept `walletID`
but do not act on it — they apply no rate limiting or quota.

### Integrating your own rate limiting in the lock store

For the sherdlock selector, provide a `TokenLockStore` (through the token lock storage
driver behind the `tokenlockdb.StoreServiceManager`) whose `Lock` enforces your policy
before delegating to the SQL-backed store. Below, a Redis-backed limiter throttles per
wallet; the same shape works for an in-process limiter, a quota table, etc. Note that this
is charged **per token lock attempt**, unlike the built-in limiter above.

```go
import (
    "context"

    "github.com/LFDT-Panurus/panurus/token"
    "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
    "github.com/LFDT-Panurus/panurus/token/services/utils/types/transaction"
    tokenapi "github.com/LFDT-Panurus/panurus/token/token"
    "github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// rateLimitedLockStore decorates the default lock store with per-wallet throttling.
type rateLimitedLockStore struct {
    driver.TokenLockStore              // embeds the default store
    limiter               RedisLimiter // your existing infrastructure
}

func (l *rateLimitedLockStore) Lock(ctx context.Context, id *tokenapi.ID, txID transaction.ID, walletID string) error {
    if !l.limiter.Allow(ctx, walletID) {
        return errors.Wrapf(token.SelectorRateLimited, "wallet %s throttled", walletID)
    }

    return l.TokenLockStore.Lock(ctx, id, txID, walletID)
}
```

The simple selector's locker cannot be replaced from outside Panurus.

## Handling the error

Callers should treat `token.SelectorRateLimited` as a transient, retryable-later
condition rather than an insufficient-funds error:

```go
ids, sum, err := selector.Select(ctx, ownerFilter, amount, tokenType)
if errors.Is(err, token.SelectorRateLimited) {
    // back off and retry later, shed the request, or surface a 429-style response
}
```

The built-in limiter's error message states how long to wait before the wallet has a
request available again.

## Notes

- Passing an empty `walletID` is valid; a `Locker` that keys its policy on wallet id
  should treat empty as "no throttling" (the default lockers ignore it entirely, and so
  does the built-in limiter).
- The built-in limiter is per process. If a wallet's traffic is spread over several nodes,
  each node enforces its own allowance; supply a shared `Limiter` if you need a
  cluster-wide budget.
