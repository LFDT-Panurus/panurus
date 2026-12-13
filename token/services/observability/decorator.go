/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package observability

import (
	"container/list"
	"context"
	"math/big"
	"sync"
	"time"

	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
)

type lruEntry struct {
	key string
	cb  *circuitBreaker
}

// breakerLRU is a thread-safe, bounded LRU cache for CircuitBreakers.
type breakerLRU struct {
	mu        sync.Mutex
	capacity  int
	items     map[string]*list.Element
	evictList *list.List
}

func newBreakerLRU(capacity int) *breakerLRU {
	if capacity <= 0 {
		capacity = 1000
	}

	return &breakerLRU{
		capacity:  capacity,
		items:     make(map[string]*list.Element),
		evictList: list.New(),
	}
}

func (l *breakerLRU) getOrSet(key string, factory func() *circuitBreaker) *circuitBreaker {
	l.mu.Lock()
	defer l.mu.Unlock()

	if elem, ok := l.items[key]; ok {
		l.evictList.MoveToFront(elem)

		return elem.Value.(*lruEntry).cb
	}

	cb := factory()
	if l.evictList.Len() >= l.capacity {
		oldest := l.evictList.Back()
		if oldest != nil {
			l.evictList.Remove(oldest)
			delete(l.items, oldest.Value.(*lruEntry).key)
		}
	}

	elem := l.evictList.PushFront(&lruEntry{key: key, cb: cb})
	l.items[key] = elem

	return cb
}

// WalletServiceDecorator decorates a driver.WalletService with metrics collection and circuit breaking.
//
// Each wallet returned by OwnerWallet, IssuerWallet, AuditorWallet, and CertifierWallet receives
// an independent, cached CircuitBreaker per wallet ID so that failures in one wallet do not trip
// the breaker for unrelated wallets or wallet types. Per-wallet breakers are managed in a bounded LRU cache.
type WalletServiceDecorator struct {
	base     driver.WalletService
	metrics  *WalletMetrics
	cfg      CircuitBreakerConfig
	sharedCB *circuitBreaker

	methodBreakers map[string]*circuitBreaker
	walletLRU      *breakerLRU
}

// NewWalletServiceDecoratorWithConfig constructs a new WalletServiceDecorator wrapping the provided base service
// using the given circuit breaker configuration.
func NewWalletServiceDecoratorWithConfig(base driver.WalletService, provider metrics.Provider, cfg CircuitBreakerConfig) *WalletServiceDecorator {
	if cfg.MaxConsecutiveFailures == 0 {
		cfg.MaxConsecutiveFailures = 5
	}
	if cfg.CooldownTimeout == 0 {
		cfg.CooldownTimeout = 10 * time.Second
	}
	if cfg.MaxWalletBreakers == 0 {
		cfg.MaxWalletBreakers = 1000
	}
	if cfg.IsFailure == nil {
		cfg.IsFailure = defaultIsFailure
	}

	return &WalletServiceDecorator{
		base:    base,
		metrics: NewWalletMetrics(provider),
		cfg:     cfg,
		methodBreakers: map[string]*circuitBreaker{
			"RegisterRecipientIdentity": NewCircuitBreaker(cfg),
			"RegisterOwnerIdentity":     NewCircuitBreaker(cfg),
			"RegisterIssuerIdentity":    NewCircuitBreaker(cfg),
			"OwnerWalletIDs":            NewCircuitBreaker(cfg),
		},
		walletLRU: newBreakerLRU(cfg.MaxWalletBreakers),
	}
}

// newWalletServiceDecorator constructs a new WalletServiceDecorator wrapping the provided base service.
// cb is an optional circuit breaker used for WalletService-level operations. If cb is nil,
// independent per-method circuit breakers are created from DefaultCircuitBreakerConfig.
// Each wallet returned by OwnerWallet/IssuerWallet/AuditorWallet/CertifierWallet receives its own
// independent circuit breaker cached per wallet ID in a bounded LRU cache.
func newWalletServiceDecorator(base driver.WalletService, provider metrics.Provider, cb *circuitBreaker) *WalletServiceDecorator {
	cfg := DefaultCircuitBreakerConfig()
	d := NewWalletServiceDecoratorWithConfig(base, provider, cfg)
	d.sharedCB = cb

	return d
}

func (d *WalletServiceDecorator) getBreaker(method string) *circuitBreaker {
	if d.sharedCB != nil {
		return d.sharedCB
	}

	if cb, ok := d.methodBreakers[method]; ok {
		return cb
	}

	return nil
}

func (d *WalletServiceDecorator) getWalletBreaker(walletType string, id string, method string) *circuitBreaker {
	if d.sharedCB != nil {
		return d.sharedCB
	}

	key := walletType + ":" + id + ":" + method

	return d.walletLRU.getOrSet(key, func() *circuitBreaker {
		return NewCircuitBreaker(d.cfg)
	})
}

// RegisterRecipientIdentity delegates to the base service with metrics and circuit breaker protection.
func (d *WalletServiceDecorator) RegisterRecipientIdentity(ctx context.Context, data *driver.RecipientData) error {
	const method = "RegisterRecipientIdentity"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	cb := d.getBreaker(method)
	start := timeNow()
	var err error
	if cb != nil {
		err = cb.Execute(func() error {
			return d.base.RegisterRecipientIdentity(ctx, data)
		})
		if d.metrics != nil {
			d.metrics.RecordState(method, "", cb.State())
		}
	} else {
		err = d.base.RegisterRecipientIdentity(ctx, data)
	}
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return err
}

// GetAuditInfo delegates to the base service with metrics collection.
//
// Note: GetAuditInfo operates outside the circuit breaker.
// Auditing and cross-party transaction verification routinely query audit info for
// identities that belong to other parties or are not locally registered (resulting in
// benign "not found" misses). Gating GetAuditInfo with a shared circuit breaker would
// allow routine lookup misses to trip the breaker and block valid lookups for known identities.
func (d *WalletServiceDecorator) GetAuditInfo(ctx context.Context, id driver.Identity) ([]byte, error) {
	const method = "GetAuditInfo"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	res, err := d.base.GetAuditInfo(ctx, id)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return res, err
}

// GetEnrollmentID delegates to the base service with metrics collection.
// It operates outside the circuit breaker as it is a CPU-only deserialization operation.
func (d *WalletServiceDecorator) GetEnrollmentID(ctx context.Context, identity driver.Identity, auditInfo []byte) (string, error) {
	const method = "GetEnrollmentID"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	res, err := d.base.GetEnrollmentID(ctx, identity, auditInfo)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return res, err
}

// GetRevocationHandle delegates to the base service with metrics collection.
// It operates outside the circuit breaker as it is a CPU-only deserialization operation.
func (d *WalletServiceDecorator) GetRevocationHandle(ctx context.Context, identity driver.Identity, auditInfo []byte) (string, error) {
	const method = "GetRevocationHandle"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	res, err := d.base.GetRevocationHandle(ctx, identity, auditInfo)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return res, err
}

// GetEIDAndRH delegates to the base service with metrics collection.
// It operates outside the circuit breaker as it is a CPU-only deserialization operation.
func (d *WalletServiceDecorator) GetEIDAndRH(ctx context.Context, identity driver.Identity, auditInfo []byte) (string, string, error) {
	const method = "GetEIDAndRH"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	eid, rh, err := d.base.GetEIDAndRH(ctx, identity, auditInfo)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return eid, rh, err
}

// Wallet delegates to the base service without circuit breaking or metrics.
// It is a transient in-memory identity-to-wallet translation lookup that does
// not perform storage or network operations.
func (d *WalletServiceDecorator) Wallet(ctx context.Context, identity driver.Identity) driver.Wallet {
	return d.base.Wallet(ctx, identity)
}

// RegisterOwnerIdentity delegates to the base service with circuit breaker protection.
func (d *WalletServiceDecorator) RegisterOwnerIdentity(ctx context.Context, config driver.IdentityConfiguration) error {
	const method = "RegisterOwnerIdentity"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	cb := d.getBreaker(method)
	start := timeNow()
	var err error
	if cb != nil {
		err = cb.Execute(func() error {
			return d.base.RegisterOwnerIdentity(ctx, config)
		})
		if d.metrics != nil {
			d.metrics.RecordState(method, "", cb.State())
		}
	} else {
		err = d.base.RegisterOwnerIdentity(ctx, config)
	}
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return err
}

// RegisterIssuerIdentity delegates to the base service with circuit breaker protection.
func (d *WalletServiceDecorator) RegisterIssuerIdentity(ctx context.Context, config driver.IdentityConfiguration) error {
	const method = "RegisterIssuerIdentity"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	cb := d.getBreaker(method)
	start := timeNow()
	var err error
	if cb != nil {
		err = cb.Execute(func() error {
			return d.base.RegisterIssuerIdentity(ctx, config)
		})
		if d.metrics != nil {
			d.metrics.RecordState(method, "", cb.State())
		}
	} else {
		err = d.base.RegisterIssuerIdentity(ctx, config)
	}
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return err
}

// OwnerWalletIDs delegates to the base service with metrics and circuit breaker protection.
func (d *WalletServiceDecorator) OwnerWalletIDs(ctx context.Context) ([]string, error) {
	const method = "OwnerWalletIDs"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	cb := d.getBreaker(method)
	start := timeNow()
	var res []string
	var err error
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = d.base.OwnerWalletIDs(ctx)

			return e
		})
		if d.metrics != nil {
			d.metrics.RecordState(method, "", cb.State())
		}
	} else {
		res, err = d.base.OwnerWalletIDs(ctx)
	}
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	return res, err
}

// OwnerWallet delegates to the base service, wrapping the returned wallet with its own circuit breaker.
// Note: OwnerWallet lookup itself must remain outside the circuit breaker.
// WalletBasedAuthorization.IsMine (and related authorization checks) treats any OwnerWallet error
// as "not mine". Gating wallet lookup behind a breaker would cause IsMine to falsely report not-mine
// on unrelated transient failures, permanently dropping token tracking.
// Instead, the returned wallet is decorated with independent circuit breakers cached per wallet ID and method.
func (d *WalletServiceDecorator) OwnerWallet(ctx context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
	const method = "OwnerWallet"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	w, err := d.base.OwnerWallet(ctx, id)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	if err != nil || w == nil {
		return nil, err
	}

	walletID := w.ID()
	cbGetter := func(m string) *circuitBreaker {
		return d.getWalletBreaker("owner", walletID, m)
	}

	return newOwnerWalletDecoratorWithGetter(w, d.metrics, cbGetter), nil
}

// IssuerWallet delegates to the base service, wrapping the returned wallet with per-method circuit breakers.
// Each issuer wallet gets independent breakers cached per wallet ID and method so failures are isolated.
func (d *WalletServiceDecorator) IssuerWallet(ctx context.Context, id driver.WalletLookupID) (driver.IssuerWallet, error) {
	const method = "IssuerWallet"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	w, err := d.base.IssuerWallet(ctx, id)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	if err != nil || w == nil {
		return nil, err
	}

	walletID := w.ID()
	cbGetter := func(m string) *circuitBreaker {
		return d.getWalletBreaker("issuer", walletID, m)
	}

	return newIssuerWalletDecoratorWithGetter(w, d.metrics, cbGetter), nil
}

// AuditorWallet delegates to the base service, wrapping the returned wallet with metrics and
// an independent circuit breaker cached per wallet ID and method.
func (d *WalletServiceDecorator) AuditorWallet(ctx context.Context, id driver.WalletLookupID) (driver.AuditorWallet, error) {
	const method = "AuditorWallet"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	w, err := d.base.AuditorWallet(ctx, id)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	if err != nil || w == nil {
		return nil, err
	}

	walletID := w.ID()
	cbGetter := func(m string) *circuitBreaker {
		return d.getWalletBreaker("auditor", walletID, m)
	}

	return newAuditorWalletDecoratorWithGetter(w, d.metrics, cbGetter), nil
}

// CertifierWallet delegates to the base service, wrapping the returned wallet with metrics and
// an independent circuit breaker cached per wallet ID and method.
func (d *WalletServiceDecorator) CertifierWallet(ctx context.Context, id driver.WalletLookupID) (driver.CertifierWallet, error) {
	const method = "CertifierWallet"
	if d.metrics != nil {
		d.metrics.InFlight.With("method", method, "wallet_id", "").Add(1)
		defer d.metrics.InFlight.With("method", method, "wallet_id", "").Add(-1)
	}

	start := timeNow()
	w, err := d.base.CertifierWallet(ctx, id)
	if d.metrics != nil {
		d.metrics.Observe(method, "", start, err)
	}

	if err != nil || w == nil {
		return nil, err
	}

	walletID := w.ID()
	cbGetter := func(m string) *circuitBreaker {
		return d.getWalletBreaker("certifier", walletID, m)
	}

	return newCertifierWalletDecoratorWithGetter(w, d.metrics, cbGetter), nil
}

// SpendIDs delegates to the base service without circuit breaking or metrics.
// It is an in-memory key formatting transformation that does not perform
// external network or database calls.
func (d *WalletServiceDecorator) SpendIDs(ids ...*token.ID) ([]string, error) {
	return d.base.SpendIDs(ids...)
}

// Done delegates to the base service without circuit breaking or metrics.
// It signals the end of a local transaction or session lifecycle and is a
// local cleanup operation.
func (d *WalletServiceDecorator) Done() error {
	return d.base.Done()
}

// ownerWalletDecorator decorates a driver.OwnerWallet with metrics and circuit breaker protection.
type ownerWalletDecorator struct {
	base     driver.OwnerWallet
	metrics  *WalletMetrics
	cb       *circuitBreaker
	cbGetter func(method string) *circuitBreaker
}

// NewOwnerWalletDecorator constructs a new OwnerWalletDecorator with a single circuit breaker.
func NewOwnerWalletDecorator(base driver.OwnerWallet, m *WalletMetrics, cb *circuitBreaker) *ownerWalletDecorator {
	return &ownerWalletDecorator{base: base, metrics: m, cb: cb}
}

// newOwnerWalletDecoratorWithGetter constructs a new OwnerWalletDecorator with per-method circuit breaker dispatch.
func newOwnerWalletDecoratorWithGetter(base driver.OwnerWallet, m *WalletMetrics, cbGetter func(string) *circuitBreaker) *ownerWalletDecorator {
	return &ownerWalletDecorator{base: base, metrics: m, cbGetter: cbGetter}
}

func (w *ownerWalletDecorator) getBreaker(method string) *circuitBreaker {
	if w.cbGetter != nil {
		return w.cbGetter(method)
	}

	return w.cb
}

// ID returns the wallet ID.
func (w *ownerWalletDecorator) ID() string { return w.base.ID() }

// Contains delegates to the base wallet.
func (w *ownerWalletDecorator) Contains(ctx context.Context, identity driver.Identity) bool {
	return w.base.Contains(ctx, identity)
}

// ContainsToken delegates to the base wallet.
func (w *ownerWalletDecorator) ContainsToken(ctx context.Context, t *token.UnspentToken) bool {
	return w.base.ContainsToken(ctx, t)
}

// GetSigner delegates to the base wallet.
func (w *ownerWalletDecorator) GetSigner(ctx context.Context, identity driver.Identity) (driver.Signer, error) {
	return w.base.GetSigner(ctx, identity)
}

// GetRecipientIdentity delegates to the base wallet with circuit breaker protection.
func (w *ownerWalletDecorator) GetRecipientIdentity(ctx context.Context) (driver.Identity, error) {
	const method = "OwnerWallet.GetRecipientIdentity"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res driver.Identity
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.GetRecipientIdentity(ctx)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.GetRecipientIdentity(ctx)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// GetRecipientData delegates to the base wallet with circuit breaker protection.
func (w *ownerWalletDecorator) GetRecipientData(ctx context.Context) (*driver.RecipientData, error) {
	const method = "OwnerWallet.GetRecipientData"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res *driver.RecipientData
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.GetRecipientData(ctx)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.GetRecipientData(ctx)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// GetAuditInfo delegates to the base wallet.
func (w *ownerWalletDecorator) GetAuditInfo(ctx context.Context, id driver.Identity) ([]byte, error) {
	return w.base.GetAuditInfo(ctx, id)
}

// GetTokenMetadata delegates to the base wallet.
func (w *ownerWalletDecorator) GetTokenMetadata(id driver.Identity) ([]byte, error) {
	return w.base.GetTokenMetadata(id)
}

// GetTokenMetadataAuditInfo delegates to the base wallet.
func (w *ownerWalletDecorator) GetTokenMetadataAuditInfo(id driver.Identity) ([]byte, error) {
	return w.base.GetTokenMetadataAuditInfo(id)
}

// ListTokens delegates to the base wallet with metrics and circuit breaker protection.
func (w *ownerWalletDecorator) ListTokens(ctx context.Context, opts *driver.ListTokensOptions) (*token.UnspentTokens, error) {
	const method = "OwnerWallet.ListTokens"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res *token.UnspentTokens
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.ListTokens(ctx, opts)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.ListTokens(ctx, opts)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// ListTokensIterator delegates to the base wallet.
func (w *ownerWalletDecorator) ListTokensIterator(ctx context.Context, opts *driver.ListTokensOptions) (driver.UnspentTokensIterator, error) {
	return w.base.ListTokensIterator(ctx, opts)
}

// Balance delegates to the base wallet with metrics and circuit breaker protection.
func (w *ownerWalletDecorator) Balance(ctx context.Context, opts *driver.ListTokensOptions) (*big.Int, error) {
	const method = "OwnerWallet.Balance"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res *big.Int
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.Balance(ctx, opts)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.Balance(ctx, opts)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// EnrollmentID returns the wallet enrollment ID.
func (w *ownerWalletDecorator) EnrollmentID() string { return w.base.EnrollmentID() }

// RegisterRecipient delegates to the base wallet with circuit breaker protection.
func (w *ownerWalletDecorator) RegisterRecipient(ctx context.Context, data *driver.RecipientData) error {
	const method = "OwnerWallet.RegisterRecipient"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			return w.base.RegisterRecipient(ctx, data)
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		err = w.base.RegisterRecipient(ctx, data)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return err
}

// Remote returns whether the wallet is remote.
func (w *ownerWalletDecorator) Remote() bool { return w.base.Remote() }

// issuerWalletDecorator decorates a driver.IssuerWallet with metrics and circuit breaker protection.
type issuerWalletDecorator struct {
	base     driver.IssuerWallet
	metrics  *WalletMetrics
	cb       *circuitBreaker
	cbGetter func(method string) *circuitBreaker
}

// NewIssuerWalletDecorator constructs a new IssuerWalletDecorator with a single circuit breaker.
func NewIssuerWalletDecorator(base driver.IssuerWallet, m *WalletMetrics, cb *circuitBreaker) *issuerWalletDecorator {
	return &issuerWalletDecorator{base: base, metrics: m, cb: cb}
}

// newIssuerWalletDecoratorWithGetter constructs a new IssuerWalletDecorator with per-method circuit breaker dispatch.
func newIssuerWalletDecoratorWithGetter(base driver.IssuerWallet, m *WalletMetrics, cbGetter func(string) *circuitBreaker) *issuerWalletDecorator {
	return &issuerWalletDecorator{base: base, metrics: m, cbGetter: cbGetter}
}

func (w *issuerWalletDecorator) getBreaker(method string) *circuitBreaker {
	if w.cbGetter != nil {
		return w.cbGetter(method)
	}

	return w.cb
}

// ID returns the wallet ID.
func (w *issuerWalletDecorator) ID() string { return w.base.ID() }

// Contains delegates to the base wallet.
func (w *issuerWalletDecorator) Contains(ctx context.Context, identity driver.Identity) bool {
	return w.base.Contains(ctx, identity)
}

// ContainsToken delegates to the base wallet.
func (w *issuerWalletDecorator) ContainsToken(ctx context.Context, t *token.UnspentToken) bool {
	return w.base.ContainsToken(ctx, t)
}

// GetSigner delegates to the base wallet.
func (w *issuerWalletDecorator) GetSigner(ctx context.Context, identity driver.Identity) (driver.Signer, error) {
	return w.base.GetSigner(ctx, identity)
}

// GetIssuerIdentity delegates to the base wallet with circuit breaker protection.
func (w *issuerWalletDecorator) GetIssuerIdentity(tokenType token.Type) (driver.Identity, error) {
	const method = "IssuerWallet.GetIssuerIdentity"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res driver.Identity
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.GetIssuerIdentity(tokenType)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.GetIssuerIdentity(tokenType)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// HistoryTokens delegates to the base wallet with metrics and circuit breaker protection.
func (w *issuerWalletDecorator) HistoryTokens(ctx context.Context, opts *driver.ListTokensOptions) (*token.IssuedTokens, error) {
	const method = "IssuerWallet.HistoryTokens"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res *token.IssuedTokens
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.HistoryTokens(ctx, opts)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.HistoryTokens(ctx, opts)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// IssuedBalance delegates to the base wallet with metrics and circuit breaker protection.
func (w *issuerWalletDecorator) IssuedBalance(ctx context.Context, opts *driver.IssuerBalanceOptions) (*big.Int, error) {
	const method = "IssuerWallet.IssuedBalance"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res *big.Int
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.IssuedBalance(ctx, opts)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.IssuedBalance(ctx, opts)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// RedeemedBalance delegates to the base wallet with metrics and circuit breaker protection.
func (w *issuerWalletDecorator) RedeemedBalance(ctx context.Context, opts *driver.IssuerBalanceOptions) (*big.Int, error) {
	const method = "IssuerWallet.RedeemedBalance"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res *big.Int
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.RedeemedBalance(ctx, opts)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.RedeemedBalance(ctx, opts)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// Balance delegates to the base wallet with metrics and circuit breaker protection.
func (w *issuerWalletDecorator) Balance(ctx context.Context, opts *driver.IssuerBalanceOptions) (*big.Int, error) {
	const method = "IssuerWallet.Balance"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res *big.Int
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.Balance(ctx, opts)

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.Balance(ctx, opts)
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// auditorWalletDecorator decorates a driver.AuditorWallet with metrics and circuit breaker protection.
type auditorWalletDecorator struct {
	base     driver.AuditorWallet
	metrics  *WalletMetrics
	cb       *circuitBreaker
	cbGetter func(method string) *circuitBreaker
}

// NewAuditorWalletDecorator constructs a new AuditorWalletDecorator with a single circuit breaker.
func NewAuditorWalletDecorator(base driver.AuditorWallet, m *WalletMetrics, cb *circuitBreaker) *auditorWalletDecorator {
	return &auditorWalletDecorator{base: base, metrics: m, cb: cb}
}

// newAuditorWalletDecoratorWithGetter constructs a new AuditorWalletDecorator with per-method circuit breaker dispatch.
func newAuditorWalletDecoratorWithGetter(base driver.AuditorWallet, m *WalletMetrics, cbGetter func(string) *circuitBreaker) *auditorWalletDecorator {
	return &auditorWalletDecorator{base: base, metrics: m, cbGetter: cbGetter}
}

func (w *auditorWalletDecorator) getBreaker(method string) *circuitBreaker {
	if w.cbGetter != nil {
		return w.cbGetter(method)
	}

	return w.cb
}

// ID returns the wallet ID.
func (w *auditorWalletDecorator) ID() string { return w.base.ID() }

// Contains delegates to the base wallet.
func (w *auditorWalletDecorator) Contains(ctx context.Context, identity driver.Identity) bool {
	return w.base.Contains(ctx, identity)
}

// ContainsToken delegates to the base wallet.
func (w *auditorWalletDecorator) ContainsToken(ctx context.Context, t *token.UnspentToken) bool {
	return w.base.ContainsToken(ctx, t)
}

// GetSigner delegates to the base wallet.
func (w *auditorWalletDecorator) GetSigner(ctx context.Context, identity driver.Identity) (driver.Signer, error) {
	return w.base.GetSigner(ctx, identity)
}

// GetAuditorIdentity delegates to the base wallet with circuit breaker protection.
func (w *auditorWalletDecorator) GetAuditorIdentity() (driver.Identity, error) {
	const method = "AuditorWallet.GetAuditorIdentity"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res driver.Identity
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.GetAuditorIdentity()

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.GetAuditorIdentity()
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}

// certifierWalletDecorator decorates a driver.CertifierWallet with metrics and circuit breaker protection.
type certifierWalletDecorator struct {
	base     driver.CertifierWallet
	metrics  *WalletMetrics
	cb       *circuitBreaker
	cbGetter func(method string) *circuitBreaker
}

// NewCertifierWalletDecorator constructs a new CertifierWalletDecorator with a single circuit breaker.
func NewCertifierWalletDecorator(base driver.CertifierWallet, m *WalletMetrics, cb *circuitBreaker) *certifierWalletDecorator {
	return &certifierWalletDecorator{base: base, metrics: m, cb: cb}
}

// newCertifierWalletDecoratorWithGetter constructs a new CertifierWalletDecorator with per-method circuit breaker dispatch.
func newCertifierWalletDecoratorWithGetter(base driver.CertifierWallet, m *WalletMetrics, cbGetter func(string) *circuitBreaker) *certifierWalletDecorator {
	return &certifierWalletDecorator{base: base, metrics: m, cbGetter: cbGetter}
}

func (w *certifierWalletDecorator) getBreaker(method string) *circuitBreaker {
	if w.cbGetter != nil {
		return w.cbGetter(method)
	}

	return w.cb
}

// ID returns the wallet ID.
func (w *certifierWalletDecorator) ID() string { return w.base.ID() }

// Contains delegates to the base wallet.
func (w *certifierWalletDecorator) Contains(ctx context.Context, identity driver.Identity) bool {
	return w.base.Contains(ctx, identity)
}

// ContainsToken delegates to the base wallet.
func (w *certifierWalletDecorator) ContainsToken(ctx context.Context, t *token.UnspentToken) bool {
	return w.base.ContainsToken(ctx, t)
}

// GetSigner delegates to the base wallet.
func (w *certifierWalletDecorator) GetSigner(ctx context.Context, identity driver.Identity) (driver.Signer, error) {
	return w.base.GetSigner(ctx, identity)
}

// GetCertifierIdentity delegates to the base wallet with circuit breaker protection.
func (w *certifierWalletDecorator) GetCertifierIdentity() (driver.Identity, error) {
	const method = "CertifierWallet.GetCertifierIdentity"
	if w.metrics != nil {
		w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(1)
		defer w.metrics.InFlight.With("method", method, "wallet_id", w.ID()).Add(-1)
	}

	start := timeNow()
	var res driver.Identity
	var err error
	cb := w.getBreaker(method)
	if cb != nil {
		err = cb.Execute(func() error {
			var e error
			res, e = w.base.GetCertifierIdentity()

			return e
		})
		if w.metrics != nil {
			w.metrics.RecordState(method, w.ID(), cb.State())
		}
	} else {
		res, err = w.base.GetCertifierIdentity()
	}
	if w.metrics != nil {
		w.metrics.Observe(method, w.ID(), start, err)
	}

	return res, err
}
