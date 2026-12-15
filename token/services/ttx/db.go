/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"sync"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/LFDT-Panurus/panurus/token/services/ttx/finality"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/tracing"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"go.opentelemetry.io/otel/trace"
)

type (
	// TransactionRecord is a more finer-grained version of a movement record.
	// Given a Token Transaction, for each token action in the Token Request,
	// a transaction record is created for each unique enrollment ID found in the outputs.
	// The transaction record contains the total amount of the token type that was transferred to/from that enrollment ID
	// in that action.
	TransactionRecord = db.TransactionRecord
)

const txIdLabel tracing.LabelName = "tx_id"

// CheckService verifies consistency between the transaction database and the token vault.
type CheckService interface {
	Check(ctx context.Context) ([]string, error)
}

// cachedMetricsProvider memoizes counters and histograms by name so finality.NewListener
// does not re-register Prometheus metrics (and unwind call stacks) on every Service.Append.
type cachedMetricsProvider struct {
	mu         sync.Mutex
	base       metrics.Provider
	counters   map[string]metrics.Counter
	histograms map[string]metrics.Histogram
	gauges     map[string]metrics.Gauge
}

func newCachedMetricsProvider(base metrics.Provider) metrics.Provider {
	if base == nil {
		return nil
	}

	return &cachedMetricsProvider{
		base:       base,
		counters:   make(map[string]metrics.Counter),
		histograms: make(map[string]metrics.Histogram),
		gauges:     make(map[string]metrics.Gauge),
	}
}

func metricCacheKey(namespace, subsystem, name string) string {
	return namespace + "/" + subsystem + "/" + name
}

func (c *cachedMetricsProvider) NewCounter(opts metrics.CounterOpts) metrics.Counter {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := metricCacheKey(opts.Namespace, opts.Subsystem, opts.Name)
	if v, ok := c.counters[key]; ok {
		return v
	}
	v := c.base.NewCounter(opts)
	c.counters[key] = v

	return v
}

func (c *cachedMetricsProvider) NewHistogram(opts metrics.HistogramOpts) metrics.Histogram {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := metricCacheKey(opts.Namespace, opts.Subsystem, opts.Name)
	if v, ok := c.histograms[key]; ok {
		return v
	}
	v := c.base.NewHistogram(opts)
	c.histograms[key] = v

	return v
}

func (c *cachedMetricsProvider) NewGauge(opts metrics.GaugeOpts) metrics.Gauge {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := metricCacheKey(opts.Namespace, opts.Subsystem, opts.Name)
	if v, ok := c.gauges[key]; ok {
		return v
	}
	v := c.base.NewGauge(opts)
	c.gauges[key] = v

	return v
}

// Service is the interface for the owner service
type Service struct {
	networkProvider dep.NetworkProvider
	tmsID           token.TMSID
	ttxStoreService *ttxdb.StoreService
	tokensService   *tokens.Service
	tmsProvider     dep.TokenManagementServiceProvider
	finalityTracer  trace.Tracer
	metricsProvider metrics.Provider
	checkService    CheckService
}

// Append adds the passed transaction to the database
func (a *Service) Append(ctx context.Context, tx *Transaction) error {
	if tx == nil || tx.Payload == nil || tx.TokenRequest == nil {
		return errors.New("transaction is nil or uninitialized")
	}
	// Resolve network before persisting so a missing network does not leave an orphaned DB record
	net, err := a.networkProvider.GetNetwork(tx.Network(), tx.Channel())
	if err != nil {
		return errors.WithMessagef(err, "failed getting network instance for [%s:%s]", tx.Network(), tx.Channel())
	}

	// append request to the db
	if err := a.ttxStoreService.AppendTransactionRecord(ctx, tx.Request()); err != nil {
		return errors.WithMessagef(err, "failed appending request %s", tx.ID())
	}

	// listen to events
	logger.DebugfContext(ctx, "register tx status listener for tx [%s:%s] at network", tx.ID(), tx.Network())

	if err := net.AddFinalityListener(
		tx.Namespace(),
		tx.ID(),
		finality.NewListener(
			logger,
			net,
			tx.Namespace(),
			finality.NewTokenRequestHasher(a.tmsProvider, a.tmsID),
			a.ttxStoreService,
			a.tokensService,
			finality.NewSelectorManagerProvider(a.tmsProvider, a.tmsID),
			a.finalityTracer,
			a.metricsProvider,
		),
	); err != nil {
		return errors.WithMessagef(err, "failed listening to network [%s:%s]", tx.Network(), tx.Channel())
	}
	logger.DebugfContext(ctx, "append done for request %s", tx.ID())

	return nil
}

// SetStatus sets the status of the audit records with the passed transaction id to the passed status
func (a *Service) SetStatus(ctx context.Context, txID string, status storage.TxStatus, message string) error {
	return a.ttxStoreService.SetStatus(ctx, txID, status, message)
}

// GetStatus return the status of the given transaction id.
// It returns an error if no transaction with that id is found
func (a *Service) GetStatus(ctx context.Context, txID string) (TxStatus, string, error) {
	st, sm, err := a.ttxStoreService.GetStatus(ctx, txID)
	if err != nil {
		return Unknown, "", err
	}

	return st, sm, nil
}

// GetTokenRequest returns the token request bound to the passed transaction id, if available.
func (a *Service) GetTokenRequest(ctx context.Context, txID string) ([]byte, error) {
	return a.ttxStoreService.GetTokenRequest(ctx, txID)
}

// AppendTransactionEndorseAck records the endorsement acknowledgement signature
// produced by id over the transaction with the passed id.
//
// Verification: sigma is expected to have been verified against id before it
// reaches this method — the only production writer,
// CollectEndorsementsView.distributeTxToParty, verifies it against the exact
// payload it sent to that party before returning it. This layer therefore
// records the ack rather than re-establishing it, and the store refuses a
// record no later check could act on (empty transaction id, endorser or
// signature). See docs/security/store_integrity_verification.md.
func (a *Service) AppendTransactionEndorseAck(ctx context.Context, txID string, id view.Identity, sigma []byte) error {
	return a.ttxStoreService.AddTransactionEndorsementAck(ctx, txID, token.Identity(id), sigma)
}

// GetTransactionEndorsementAcks returns the endorsement acknowledgement
// signatures recorded for the passed transaction id, keyed by the unique id of
// the endorser.
//
// Verification: the signatures cannot be re-verified on read. The message each
// ack was produced over is the per-party transaction payload, which is filtered
// by the recipient's enrollment id and is not persisted, so the read side has
// no message to verify against — only the fact that a verified ack was recorded
// at dissemination time. Persisting a digest of the signed payload alongside
// each ack would make read-side re-verification possible and is left to a
// follow-up: it needs a schema change.
func (a *Service) GetTransactionEndorsementAcks(ctx context.Context, id string) (map[string][]byte, error) {
	return a.ttxStoreService.GetTransactionEndorsementAcks(ctx, id)
}

// Check runs consistency checks between the transaction store and the token vault.
func (a *Service) Check(ctx context.Context) ([]string, error) {
	if a.checkService == nil {
		return nil, errors.New("check service is not configured")
	}

	return a.checkService.Check(ctx)
}
