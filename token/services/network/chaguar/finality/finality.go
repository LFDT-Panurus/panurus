/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Chaguar/common/api/applicationpb"
	"github.com/Chaguar/common/api/committerpb"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/finality/queue"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	ndriver "github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/finality"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	cdriver "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabricx/core/committer/queryservice"
	fscfinality "github.com/hyperledger-labs/fabric-smart-client/platform/fabricx/core/finality"
)

var logger = logging.MustGetLogger()

const (
	// defaultMaxRetries is the number of times a ListenerEvent will retry on transient errors.
	defaultMaxRetries = 3
	// defaultRetryInterval is the initial backoff delay; it doubles after each attempt.
	defaultRetryInterval = time.Second
)

// ConfigService models the configuration service needed by the NSListenerManager
//
//go:generate counterfeiter -o mock/cs.go -fake-name ConfigService . ConfigService
type ConfigService interface {
	// UnmarshalKey unmarshals the configuration value for the given key into rawVal
	UnmarshalKey(key string, rawVal any) error
}

// QueryService models the Chaguar query service needed by the NSListenerManager
//
//go:generate counterfeiter -o mock/qs.go -fake-name QueryService . QueryService
type QueryService interface {
	// GetState returns the value for the given namespace and key
	GetState(ctx context.Context, ns cdriver.Namespace, key cdriver.PKey) (*cdriver.VaultValue, error)
	// GetStates returns the values for the given namespaces and keys
	GetStates(ctx context.Context, m map[cdriver.Namespace][]cdriver.PKey) (map[cdriver.Namespace]map[cdriver.PKey]cdriver.VaultValue, error)
	// GetTransactionStatus returns the status of the given transaction
	GetTransactionStatus(ctx context.Context, txID string) (int32, error)
	GetTransactionStatuses(ctx context.Context, txIDs []string) (map[string]int32, error)
	GetConfigTransaction(ctx context.Context) (*queryservice.ConfigTransactionInfo, error)
	GetNamespacePolicies(ctx context.Context) (*applicationpb.NamespacePolicies, error)
}

// Listener is an alias for ndriver.FinalityListener
//
//go:generate counterfeiter -o mock/fl.go -fake-name Listener . Listener
type Listener = ndriver.FinalityListener

// Queue models an event processor
//
//go:generate counterfeiter -o mock/queue.go -fake-name Queue . Queue
type Queue interface {
	// EnqueueBlocking adds an event to the queue and blocks until it is accepted or the context is canceled
	EnqueueBlocking(ctx context.Context, event queue.Event) error
	// Enqueue adds an event to the queue and returns immediately
	Enqueue(event queue.Event) (err error)
}

// KeyTranslator is an alias for translator.KeyTranslator
//
//go:generate counterfeiter -o mock/kt.go -fake-name KeyTranslator . KeyTranslator
type KeyTranslator = translator.KeyTranslator

// QueryServiceProvider is an alias for queryservice.Provider
//
//go:generate counterfeiter -o mock/qps.go -fake-name QueryServiceProvider . QueryServiceProvider
type QueryServiceProvider = queryservice.Provider

// ListenerManager is an alias for fscfinality.ListenerManager
//
//go:generate counterfeiter -o mock/lm.go -fake-name ListenerManager . ListenerManager
type ListenerManager = fscfinality.ListenerManager

// ListenerManagerProvider gives access to instances of ListenerManager
//
//go:generate counterfeiter -o mock/fp.go -fake-name ListenerManagerProvider . ListenerManagerProvider
type ListenerManagerProvider interface {
	NewManager(network, channel string) (ListenerManager, error)
}

// ListenerEvent represents a finality event notification
type ListenerEvent struct {
	// QueryService is the service used to query the state of the network
	QueryService QueryService
	// KeyTranslator is the service used to translate keys
	KeyTranslator KeyTranslator

	// Listener is the listener to be notified
	Listener Listener
	// TxID is the transaction ID
	TxID string
	// Status is the status of the transaction
	Status fdriver.ValidationCode
	// StatusMessage is the status message
	StatusMessage string
	// Namespace is the namespace of the transaction
	Namespace string

	// MaxRetries is the number of retry attempts on transient errors (0 uses defaultMaxRetries).
	MaxRetries int
	// RetryInterval is the initial backoff delay between retries, doubling each attempt (0 uses defaultRetryInterval).
	RetryInterval time.Duration
}

// Process handles a finality event notification with exponential-backoff retries.
// If the status is Unknown or Busy, it triggers a manual transaction check.
// If the status is Valid, it retrieves the token request hash from the ledger.
// It notifies the wrapped listener on success, or calls OnError if all retries are exhausted.
func (l *ListenerEvent) Process(ctx context.Context) error {
	maxRetries := l.MaxRetries
	if maxRetries <= 0 {
		maxRetries = defaultMaxRetries
	}
	retryInterval := l.RetryInterval
	if retryInterval <= 0 {
		retryInterval = defaultRetryInterval
	}

	delay := retryInterval
	for attempt := 0; attempt <= maxRetries; attempt++ {
		err := l.process(ctx)
		if err == nil {
			return nil
		}
		if attempt == maxRetries {
			logger.Errorf("[ListenerEvent] tx [%s] failed after %d attempts: %v — notifying listener", l.TxID, maxRetries+1, err)
			l.Listener.OnError(ctx, l.TxID, err)

			return nil
		}
		logger.Warnf("[ListenerEvent] tx [%s] attempt %d/%d failed: %v, retrying in %v", l.TxID, attempt+1, maxRetries+1, err, delay)
		select {
		case <-time.After(delay):
			delay *= 2
		case <-ctx.Done():
			logger.Warnf("[ListenerEvent] tx [%s] context canceled during retry backoff", l.TxID)

			return nil
		}
	}

	return nil
}

// process executes a single attempt at handling the finality event.
func (l *ListenerEvent) process(ctx context.Context) error {
	logger.Debugf("[ListenerEvent] get notification for [%s], status [%d]", l.TxID, l.Status)

	if l.Status == fdriver.Unknown || l.Status == fdriver.Busy {
		txCheck := TxCheck{
			QueryService:  l.QueryService,
			KeyTranslator: l.KeyTranslator,
			Listener:      l.Listener,
			TxID:          l.TxID,
			Namespace:     l.Namespace,
		}
		if err := txCheck.Process(ctx); err == nil {
			return nil
		}
	}

	var tokenRequestHash []byte
	if l.Status == fdriver.Valid {
		key, err := l.KeyTranslator.CreateTokenRequestKey(l.TxID)
		if err != nil {
			return errors.Wrapf(err, "can't create for token request [%s]", l.TxID)
		}
		v, err := l.QueryService.GetState(ctx, l.Namespace, key)
		if err != nil {
			return errors.Wrapf(err, "can't get state for token request [%s]", l.TxID)
		}
		tokenRequestHash = v.Raw
	}
	l.Listener.OnStatus(ctx, l.TxID, l.Status, l.StatusMessage, tokenRequestHash)

	return nil
}

// String returns a string representation of the event.
func (l *ListenerEvent) String() string {
	return fmt.Sprintf("ListenerEvent[%s]", l.TxID)
}

// TxCheck represents a transaction check event
type TxCheck struct {
	// QueryService is the service used to query the state of the network
	QueryService QueryService
	// KeyTranslator is the service used to translate keys
	KeyTranslator KeyTranslator

	// Listener is the listener to be notified
	Listener Listener
	// TxID is the transaction ID
	TxID string
	// Namespace is the namespace of the transaction
	Namespace string
}

// Process executes the transaction check by querying the current status of
// a transaction from the query service. If the transaction is in a known
// state (Valid or Invalid), it notifies the listener. If it's still
// processing (Unknown or Busy), it returns an error.
func (t *TxCheck) Process(ctx context.Context) error {
	logger.Debugf("[TxCheck] check for transaction [%s]", t.TxID)

	var err error
	s, err := t.QueryService.GetTransactionStatus(ctx, t.TxID)
	if err != nil {
		return errors.Wrapf(err, "can't get status for tx [%s]", t.TxID)
	}
	status := chaguarFSCStatus(s)

	logger.Debugf("check for transaction [%s], status [%d]", t.TxID, status)
	if status == fdriver.Unknown || status == fdriver.Busy {
		return errors.Errorf("transaction [%s] is not in a valid state", t.TxID)
	}

	var tokenRequestHash []byte
	if status == fdriver.Valid {
		// fetch token request hash key
		key, err := t.KeyTranslator.CreateTokenRequestKey(t.TxID)
		if err != nil {
			return errors.Wrapf(err, "can't create for token request [%s]", t.TxID)
		}
		v, err := t.QueryService.GetState(ctx, t.Namespace, key)
		if err != nil {
			return errors.Wrapf(err, "can't get state for token request [%s]", t.TxID)
		}
		tokenRequestHash = v.Raw
	}
	logger.Debugf("check for transaction [%s], notify validity", t.TxID)

	t.Listener.OnStatus(ctx, t.TxID, status, "", tokenRequestHash)

	return nil
}

// String returns a string representation of the event.
func (t *TxCheck) String() string {
	return fmt.Sprintf("TxCheck[%s]", t.TxID)
}

// NSFinalityListener is a finality listener that uses a queue to process events asynchronously.
type NSFinalityListener struct {
	namespace     string
	listener      Listener
	queue         Queue
	queryService  QueryService
	keyTranslator KeyTranslator
}

// NewNSFinalityListener creates a new NSFinalityListener for the given namespace
// and listener, using the specified queue for asynchronous processing.
func NewNSFinalityListener(
	namespace string,
	listener Listener,
	queue Queue,
	qs QueryService,
	kt KeyTranslator,
) *NSFinalityListener {
	return &NSFinalityListener{
		namespace:     namespace,
		listener:      listener,
		queue:         queue,
		queryService:  qs,
		keyTranslator: kt,
	}
}

// OnStatus enqueues a ListenerEvent for the transaction ID and status
// to be processed asynchronously by the worker pool.
func (l *NSFinalityListener) OnStatus(ctx context.Context, txID cdriver.TxID, status fdriver.ValidationCode, statusMessage string) {
	// processing the event must be fast
	// we enqueue an event to be processed asynchronously
	if err := l.queue.EnqueueBlocking(ctx, &ListenerEvent{
		QueryService:  l.queryService,
		KeyTranslator: l.keyTranslator,
		Namespace:     l.namespace,
		Listener:      l.listener,
		TxID:          txID,
		Status:        status,
		StatusMessage: statusMessage,
	}); err != nil {
		logger.Errorf("failed processing event: %s", err)
	}
}

// NSListenerManager resolves transaction finality with a single shared poller
// that batches committer status queries across all pending transactions.
type NSListenerManager struct {
	lm            fscfinality.ListenerManager // unused by the poller; retained for wiring
	queue         Queue
	queryService  QueryService
	keyTranslator KeyTranslator

	pollInterval time.Duration
	batchSize    int
	pendingTTL   time.Duration

	mu        sync.Mutex
	pending   map[string][]*pendingTx
	startOnce sync.Once
	// cancel and done belong to the poll loop. They are set, under mu, when the first listener
	// starts it. stopped is set by Stop, so that no listener starts the loop afterwards.
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool
}

// pollStopTimeout bounds how long Stop waits for the poll loop.
const pollStopTimeout = 10 * time.Second

// pendingTx is a finality waiter tracked by the shared poller; a tx can have
// several waiters.
type pendingTx struct {
	namespace    string
	listener     Listener
	registeredAt time.Time
}

// NewNSListenerManager creates a new NSListenerManager wrapping an underlying
// listener manager and utilizing an event queue.
func NewNSListenerManager(
	lm fscfinality.ListenerManager,
	queue Queue,
	qs QueryService,
	keyTranslator KeyTranslator,
	cfg ConfigGetter,
) *NSListenerManager {
	return &NSListenerManager{
		lm:            lm,
		queue:         queue,
		queryService:  qs,
		keyTranslator: keyTranslator,
		pollInterval:  cfg.PollInterval(),
		batchSize:     cfg.PollBatchSize(),
		pendingTTL:    cfg.PendingTTL(),
		pending:       make(map[string][]*pendingTx),
	}
}

// AddFinalityListener registers a listener for the given transaction. The tx
// joins a pending set that the shared poller sweeps in batches; the listener
// fires exactly once.
func (n *NSListenerManager) AddFinalityListener(namespace string, txID string, listener Listener) error {
	logger.Debugf("AddFinalityListener [%s]", txID)
	l := &OnlyOnceListener{listener: listener}

	n.mu.Lock()
	n.pending[txID] = append(n.pending[txID], &pendingTx{namespace: namespace, listener: l, registeredAt: time.Now()})
	n.mu.Unlock()

	n.startOnce.Do(n.startPollLoop)

	return nil
}

// startPollLoop starts the shared poller, unless Stop ran first.
func (n *NSListenerManager) startPollLoop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stopped {
		return
	}
	// The loop belongs to the manager, not to the caller of the first AddFinalityListener. Stop ends it.
	ctx, cancel := context.WithCancel(context.Background())
	n.cancel = cancel
	n.done = make(chan struct{})
	go func() {
		defer close(n.done)
		n.pollLoop(ctx)
	}()
}

// Stop ends the shared poller and waits for it, for at most pollStopTimeout. Listeners still
// pending are not notified, and a listener added afterwards never is. Stop is idempotent.
func (n *NSListenerManager) Stop() error {
	n.mu.Lock()
	if n.stopped {
		n.mu.Unlock()

		return nil
	}
	n.stopped = true
	cancel, done := n.cancel, n.done
	n.mu.Unlock()

	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-time.After(pollStopTimeout):
		return errors.Errorf("finality poller did not stop within %s", pollStopTimeout)
	}
}

// batchStatusQuerier is implemented by query services that resolve many
// transaction statuses in a single round-trip.
type batchStatusQuerier interface {
	GetTransactionStatuses(ctx context.Context, txIDs []string) (map[string]int32, error)
}

// pollLoop sweeps the pending set every pollInterval until ctx is canceled.
func (n *NSListenerManager) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(n.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n.pollOnce(ctx)
		}
	}
}

// pollOnce snapshots the pending txIDs (reclaiming stale slots), queries their
// status in batches, and resolves the terminal ones.
func (n *NSListenerManager) pollOnce(ctx context.Context) {
	now := time.Now()
	n.mu.Lock()
	ids := make([]string, 0, len(n.pending))
	for txID, waiters := range n.pending {
		kept := waiters[:0]
		for _, w := range waiters {
			if now.Sub(w.registeredAt) > n.pendingTTL {
				// reclaim the slot; the caller's own finality timeout settles the waiter
				continue
			}
			kept = append(kept, w)
		}
		if len(kept) == 0 {
			delete(n.pending, txID)

			continue
		}
		n.pending[txID] = kept
		ids = append(ids, txID)
	}
	n.mu.Unlock()
	if len(ids) == 0 {
		return
	}

	for _, chunk := range chunkTxIDs(ids, n.batchSize) {
		statuses, err := n.getStatuses(ctx, chunk)
		if err != nil {
			logger.Warnf("finality poller: status query for %d txs failed: %v", len(chunk), err)

			continue
		}
		n.resolveBatch(ctx, statuses)
	}
}

// getStatuses resolves many statuses in one round-trip when the query service
// supports it, otherwise one call per tx. In the per-tx path a failing query
// only skips that tx: a not-yet-committed tx returns an error, and it must not
// fail the whole chunk.
func (n *NSListenerManager) getStatuses(ctx context.Context, txIDs []string) (map[string]int32, error) {
	if bq, ok := n.queryService.(batchStatusQuerier); ok {
		return bq.GetTransactionStatuses(ctx, txIDs)
	}
	out := make(map[string]int32, len(txIDs))
	for _, txID := range txIDs {
		s, err := n.queryService.GetTransactionStatus(ctx, txID)
		if err != nil {
			logger.Debugf("finality poller: status for [%s]: %v", txID, err)

			continue
		}
		out[txID] = s
	}

	return out, nil
}

// terminalTx is a tx in a terminal status, with a snapshot of its waiters.
type terminalTx struct {
	txID    string
	status  fdriver.ValidationCode
	waiters []*pendingTx
}

// resolveBatch batch-fetches the token-request hash for the valid terminal txs
// and hands each off to the worker pool for notification. Non-terminal txs stay
// pending for the next sweep.
func (n *NSListenerManager) resolveBatch(ctx context.Context, statuses map[string]int32) {
	terminals := n.collectTerminals(statuses)
	if len(terminals) == 0 {
		return
	}

	hashes, ok := n.fetchTokenRequestHashes(ctx, terminals)
	if !ok {
		// Keep terminals pending and retry next sweep rather than notify without a hash.
		return
	}

	for _, t := range terminals {
		var hash []byte
		if t.status == fdriver.Valid {
			hash = hashes[t.txID]
		}
		if !n.enqueueResolve(t, hash) {
			// Queue full: leave pending so the next sweep retries.
			continue
		}
		n.removeResolvedWaiters(t.txID, t.waiters)
	}
}

// collectTerminals snapshots the pending txs whose status is terminal (not Unknown or Busy).
func (n *NSListenerManager) collectTerminals(statuses map[string]int32) []terminalTx {
	var terminals []terminalTx
	n.mu.Lock()
	defer n.mu.Unlock()
	for txID, raw := range statuses {
		waiters, ok := n.pending[txID]
		if !ok {
			continue
		}
		status := chaguarFSCStatus(raw)
		if status == fdriver.Unknown || status == fdriver.Busy {
			continue
		}
		terminals = append(terminals, terminalTx{txID: txID, status: status, waiters: slices.Clone(waiters)})
	}

	return terminals
}

// fetchTokenRequestHashes batch-queries the token-request hashes of the valid terminals, by tx ID.
// ok is false if the query failed.
func (n *NSListenerManager) fetchTokenRequestHashes(ctx context.Context, terminals []terminalTx) (hashes map[string][]byte, ok bool) {
	hashQuery, keyToTx := n.tokenRequestHashQuery(terminals)
	hashes = make(map[string][]byte, len(keyToTx))
	if len(hashQuery) == 0 {
		return hashes, true
	}
	states, err := n.queryService.GetStates(ctx, hashQuery)
	if err != nil {
		logger.Warnf("finality poller: token-request-hash batch query failed: %v", err)

		return nil, false
	}
	for _, byKey := range states {
		for key, v := range byKey {
			if txID, found := keyToTx[key]; found {
				hashes[txID] = v.Raw
			}
		}
	}

	return hashes, true
}

// tokenRequestHashQuery returns the token-request keys to query per namespace and a key-to-txID map.
func (n *NSListenerManager) tokenRequestHashQuery(terminals []terminalTx) (map[cdriver.Namespace][]cdriver.PKey, map[string]string) {
	hashQuery := map[cdriver.Namespace][]cdriver.PKey{}
	keyToTx := make(map[string]string, len(terminals))
	for _, t := range terminals {
		if t.status != fdriver.Valid {
			continue
		}
		key, err := n.keyTranslator.CreateTokenRequestKey(t.txID)
		if err != nil {
			logger.Warnf("finality poller: token request key for [%s]: %v", t.txID, err)

			continue
		}
		hashQuery[t.waiters[0].namespace] = append(hashQuery[t.waiters[0].namespace], key)
		keyToTx[key] = t.txID
	}

	return hashQuery, keyToTx
}

// enqueueResolve queues the notification of t's waiters; it returns false if the queue rejects it.
func (n *NSListenerManager) enqueueResolve(t terminalTx, hash []byte) bool {
	listeners := make([]Listener, len(t.waiters))
	for i, w := range t.waiters {
		listeners[i] = w.listener
	}
	ev := &resolveEvent{listeners: listeners, txID: t.txID, status: t.status, tokenRequestHash: hash}
	if err := n.queue.Enqueue(ev); err != nil {
		logger.Warnf("finality poller: enqueue resolve for [%s] failed: %v", t.txID, err)

		return false
	}

	return true
}

// removeResolvedWaiters drops the snapshotted waiters of txID, keeping any registered since.
func (n *NSListenerManager) removeResolvedWaiters(txID string, waiters []*pendingTx) {
	resolved := make(map[*pendingTx]struct{}, len(waiters))
	for _, w := range waiters {
		resolved[w] = struct{}{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	cur, ok := n.pending[txID]
	if !ok {
		return
	}
	kept := cur[:0]
	for _, w := range cur {
		if _, done := resolved[w]; !done {
			kept = append(kept, w)
		}
	}
	if len(kept) == 0 {
		delete(n.pending, txID)
	} else {
		n.pending[txID] = kept
	}
}

// resolveEvent notifies listeners of a pre-resolved terminal status; it does
// no network I/O.
type resolveEvent struct {
	listeners        []Listener
	txID             string
	status           fdriver.ValidationCode
	tokenRequestHash []byte
}

func (e *resolveEvent) Process(ctx context.Context) error {
	for _, l := range e.listeners {
		l.OnStatus(ctx, e.txID, e.status, "", e.tokenRequestHash)
	}

	return nil
}

func (e *resolveEvent) String() string {
	return fmt.Sprintf("resolveEvent[%s]", e.txID)
}

// chunkTxIDs splits ids into slices of at most size elements.
func chunkTxIDs(ids []string, size int) [][]string {
	if size <= 0 {
		return [][]string{ids}
	}
	chunks := make([][]string, 0, (len(ids)+size-1)/size)
	for i := 0; i < len(ids); i += size {
		end := min(i+size, len(ids))
		chunks = append(chunks, ids[i:end])
	}

	return chunks
}

// NSListenerManagerProvider is a provider for creating NSListenerManager instances.
type NSListenerManagerProvider struct {
	QueryServiceProvider    QueryServiceProvider
	ListenerManagerProvider ListenerManagerProvider
	queue                   Queue
	cfg                     ConfigGetter
}

// NewNotificationServiceBased creates a provider for NSListenerManager
// that relies on a query service and an event queue.
func NewNotificationServiceBased(
	queryServiceProvider QueryServiceProvider,
	listenerManagerProvider ListenerManagerProvider,
	queue Queue,
	cfg ConfigGetter,
) finality.ListenerManagerProvider {
	return &NSListenerManagerProvider{
		QueryServiceProvider:    queryServiceProvider,
		ListenerManagerProvider: listenerManagerProvider,
		queue:                   queue,
		cfg:                     cfg,
	}
}

// NewManager returns a new NSListenerManager for the specified network and channel.
// It initializes the underlying listener manager and retrieves the query service.
func (n *NSListenerManagerProvider) NewManager(network, channel string) (finality.ListenerManager, error) {
	finalityManager, err := n.ListenerManagerProvider.NewManager(network, channel)
	if err != nil {
		return nil, errors.Wrapf(err, "failed creating finality manager")
	}

	qs, err := n.QueryServiceProvider.Get(network, channel)
	if err != nil {
		return nil, errors.Wrapf(err, "failed getting query service")
	}

	return NewNSListenerManager(finalityManager, n.queue, qs, &keys.Translator{}, n.cfg), nil
}

// OnlyOnceListener ensures that the wrapped finality listener is notified
// exactly once, regardless of how many times its OnStatus method is called.
type OnlyOnceListener struct {
	listener Listener
	once     sync.Once
}

// OnStatus notifies the wrapped listener only if it hasn't been notified before.
func (o *OnlyOnceListener) OnStatus(ctx context.Context, txID string, status int, message string, tokenRequestHash []byte) {
	o.once.Do(func() {
		o.listener.OnStatus(ctx, txID, status, message, tokenRequestHash)
	})
}

// OnError forwards the error to the wrapped listener only if it hasn't been notified before.
func (o *OnlyOnceListener) OnError(ctx context.Context, txID string, err error) {
	o.once.Do(func() {
		o.listener.OnError(ctx, txID, err)
	})
}

// chaguarFSCStatus maps Chaguar transaction status codes to FSC validation codes.
func chaguarFSCStatus(c int32) fdriver.ValidationCode {
	switch committerpb.Status(c) {
	case committerpb.Status_STATUS_UNSPECIFIED:
		return fdriver.Unknown
	case committerpb.Status_COMMITTED:
		return fdriver.Valid
	default:
		return fdriver.Invalid
	}
}
