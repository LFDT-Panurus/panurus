/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality

import (
	"context"
	"sync"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
)

// logger reports transient finality-resolution problems that are retried rather than surfaced.
var logger = logging.MustGetLogger()

// StateReader is the slice of the TokenState the finality manager reads. It is defined here, on the
// consumer side, so this package does not import the driver package that constructs it.
type StateReader interface {
	// TokenRequestHash returns the token-request hash recorded for an anchor and whether the anchor
	// has been applied at all.
	TokenRequestHash(ctx context.Context, anchor [32]byte) (hash []byte, found bool, err error)
}

// Manager resolves the finality of EVM token transactions and notifies listeners.
//
// The chain is the only source of truth, which shapes what can be observed:
//
//   - By eth transaction hash, the full lifecycle is visible: a receipt with status 1 is Valid,
//     status 0 is Invalid, a known but unmined transaction is Busy, and one the node has never seen
//     is dropped.
//   - By anchor, only success is observable. applyStateDelta records the anchor as its last step, so
//     a recorded anchor proves the transaction succeeded; but a failure REVERTS, leaving no trace at
//     all, so a missing anchor is indistinguishable from one still pending. A missing anchor is
//     therefore never a verdict, however long it lasts: the transaction can still be mined, by its
//     sender or by any party holding the endorsed delta, since applyStateDelta does not check who
//     submits it.
//
// A restart needs no persisted state: both resolutions re-read from the chain.
type Manager struct {
	client       client.EVMClient
	state        StateReader
	tokenState   client.Address
	fromBlock    uint64
	blockTag     string
	pollInterval time.Duration
	timeout      time.Duration

	// mu guards pending, which holds the listeners waiting on each anchor. A transaction can be
	// waited on by more than one party at once - a node that both owns and audits a transaction
	// registers a listener from each path - so this is a list per anchor rather than a set of anchors,
	// matching what the Fabric driver's listener manager does.
	mu      sync.Mutex
	pending map[string][]driver.FinalityListener
}

// NewManager returns a finality manager. Non-positive intervals fall back to sane defaults so a
// partially filled configuration cannot produce a busy loop.
// The tokenState address, fromBlock and blockTag are only needed by the log-based lookup
// (TxHashByAnchor); the status paths work without them. An empty blockTag searches up to the chain
// head, matching client.LogFilter's own default.
func NewManager(
	evmClient client.EVMClient,
	state StateReader,
	tokenState client.Address,
	fromBlock uint64,
	blockTag string,
	pollInterval, timeout time.Duration,
) *Manager {
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}

	return &Manager{
		client:       evmClient,
		state:        state,
		tokenState:   tokenState,
		fromBlock:    fromBlock,
		blockTag:     blockTag,
		pollInterval: pollInterval,
		timeout:      timeout,
		pending:      map[string][]driver.FinalityListener{},
	}
}

// maxPendingWatchers caps the number of distinct anchors being watched concurrently so a flood of
// bogus or unsubmitted anchors cannot spawn unbounded goroutines and RPC polling load.
const maxPendingWatchers = 4096

// maxListenersPerAnchor caps how many listeners may attach to the same anchor so repeated
// registrations on a single anchor cannot grow the pending slice without bound.
const maxListenersPerAnchor = 64

// StatusByTxHash resolves a transaction from its Ethereum hash, the path available to whoever
// submitted it. When a reorg-safe blockTag (such as "finalized" or "safe") is configured, the
// finality block number is read before the receipt so an orphaned receipt cannot race ahead of a
// newly finalized fork block; any mined receipt above that block is reported as Busy rather than
// Valid. When the receipt carries a BlockHash, it is also verified against the canonical block hash
// at receipt.BlockNumber so a lagging or minority-fork replica behind an RPC load balancer cannot
// spoof finality for an orphaned receipt.
func (m *Manager) StatusByTxHash(ctx context.Context, txHash client.Hash) (driver.ValidationCode, string, error) {
	checkFinality := m.blockTag != "" && m.blockTag != client.BlockTagLatest
	var finalBlock uint64
	if checkFinality {
		var blockErr error
		finalBlock, blockErr = m.client.BlockNumberAt(ctx, m.blockTag)
		if blockErr != nil {
			return driver.Unknown, "", errors.Wrapf(blockErr,
				"failed to read %s block number while checking finality of [%s]", m.blockTag, txHash)
		}
	}

	receipt, err := m.client.GetTransactionReceipt(ctx, txHash)
	if err != nil {
		return driver.Unknown, "", errors.Wrapf(err, "failed to read the receipt for [%s]", txHash)
	}
	if receipt != nil && receipt.BlockNumber != nil {
		if checkFinality && *receipt.BlockNumber > finalBlock {
			return driver.Busy, "", nil
		}
		if checkFinality && receipt.BlockHash != (client.Hash{}) {
			canonicalHash, hashErr := m.client.BlockHashAt(ctx, *receipt.BlockNumber)
			if hashErr != nil {
				return driver.Unknown, "", errors.Wrapf(hashErr,
					"failed to verify canonical block hash for block %d of [%s]", *receipt.BlockNumber, txHash)
			}
			if canonicalHash != receipt.BlockHash {
				return driver.Busy, "", nil
			}
		}
		if receipt.Status == 1 {
			return driver.Valid, "", nil
		}

		return driver.Invalid, "transaction reverted", nil
	}

	// No receipt yet: distinguish a transaction the node is holding from one it has never seen.
	pending, found, err := m.client.IsPending(ctx, txHash)
	if err != nil {
		return driver.Unknown, "", errors.Wrapf(err, "failed to check whether [%s] is pending", txHash)
	}
	switch {
	case found && pending:
		return driver.Busy, "", nil
	case found:
		// Known but not pending and without a receipt: it is being mined right now.
		return driver.Busy, "", nil
	default:
		return driver.Unknown, "transaction unknown to the node", nil
	}
}

// StatusByAnchor resolves a transaction from its token-request anchor, the only identifier a
// recipient has. A recorded anchor yields Valid together with the stored token-request hash; an
// absent one yields Unknown, because a reverted apply leaves nothing behind to observe.
func (m *Manager) StatusByAnchor(ctx context.Context, anchor [32]byte) (driver.ValidationCode, []byte, string, error) {
	hash, found, err := m.state.TokenRequestHash(ctx, anchor)
	if err != nil {
		return driver.Unknown, nil, "", err
	}
	if found {
		return driver.Valid, hash, "", nil
	}

	return driver.Unknown, nil, "", nil
}

// AddListener watches an anchor until it is applied or the timeout expires, then notifies listener
// exactly once. If the anchor is already final it notifies immediately, matching the driver contract.
//
// Because failure is not observable by anchor, an anchor that has not appeared by the timeout gets
// OnError, not Invalid: the transaction may still be mined, and an Invalid would have the token layer
// discard a transfer that can land later. The record stays Pending for the recovery sweep.
func (m *Manager) AddListener(ctx context.Context, anchor [32]byte, anchorID string, listener driver.FinalityListener) error {
	if listener == nil {
		return errors.New("finality: nil listener")
	}

	// Fast path: already final. A read failure here is not fatal, because the node may be briefly
	// unavailable and failing the registration would lose the notification altogether; the watcher
	// below retries and still resolves, at the timeout in the worst case.
	code, hash, message, err := m.StatusByAnchor(ctx, anchor)
	switch {
	case err != nil:
		logger.Debugf("finality: initial status check for [%s] failed, watching anyway: %v", anchorID, err)
	case code == driver.Valid:
		listener.OnStatus(ctx, anchorID, code, message, hash)

		return nil
	}

	// A second listener for the same anchor joins the watch already running rather than being refused.
	// Refusing it used to fail the caller outright, and both callers in the token layer treat that as
	// fatal: a node that owns a transaction registers one listener through the ttx store and, if it
	// also audits it, another through the audit store, so the second registration failed and took the
	// whole Append with it.
	m.mu.Lock()
	existing, watching := m.pending[anchorID]
	if !watching && len(m.pending) >= maxPendingWatchers {
		m.mu.Unlock()

		return errors.Errorf("finality: too many concurrent watchers (%d)", maxPendingWatchers)
	}
	if len(existing) >= maxListenersPerAnchor {
		m.mu.Unlock()

		return errors.Errorf("finality: too many listeners for anchor [%s] (%d)", anchorID, maxListenersPerAnchor)
	}
	m.pending[anchorID] = append(existing, once(listener))
	m.mu.Unlock()
	if watching {
		return nil
	}

	// The watcher deliberately outlives the caller's context: a listener registered during a
	// short-lived request must still be notified when the transaction settles, typically long after
	// that request returns. Its lifetime is bounded by the finality timeout instead.
	go m.watch(anchor, anchorID) // #nosec G118 -- detached by design, bounded by the timeout

	return nil
}

// take removes and returns the listeners waiting on an anchor. Removing them under the same lock that
// reads them is what makes each one fire exactly once: a listener registered after this point finds no
// entry and starts a fresh watch rather than joining one that has already decided.
func (m *Manager) take(anchorID string) []driver.FinalityListener {
	m.mu.Lock()
	defer m.mu.Unlock()
	listeners := m.pending[anchorID]
	delete(m.pending, anchorID)

	return listeners
}

// watch polls until the anchor is applied or the timeout expires. It runs detached from the caller's
// context so a listener registered during a short-lived request still gets its notification.
func (m *Manager) watch(anchor [32]byte, anchorID string) {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()
	// Anything still registered when this returns is dropped, so a watch that exits by a path which
	// did not notify cannot leave a listener waiting forever on an anchor nobody is watching.
	defer func() {
		for _, l := range m.take(anchorID) {
			l.OnError(context.Background(), anchorID,
				errors.New("finality: the watch ended without a verdict"))
		}
	}()

	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	// observed becomes true the moment any poll actually reaches the chain, whether or not the anchor
	// was found. Neither outcome at the timeout is a verdict, but the two errors say different things
	// to an operator: "absent" versus "never reached the chain".
	observed := false

	// Poll once before waiting for the first tick. Without this, a poll interval at or above the
	// timeout means ctx.Done() always wins the race against ticker.C, so the chain is never actually
	// read and a transaction that is already final gets reported as unreachable instead.
	if code, hash, message, err := m.StatusByAnchor(ctx, anchor); err == nil {
		observed = true
		if code == driver.Valid {
			m.notifyValid(anchorID, message, hash)

			return
		}
	}

	for {
		select {
		case <-ticker.C:
			code, hash, message, err := m.StatusByAnchor(ctx, anchor)
			if err != nil {
				continue // a transient read failure is not a verdict; keep polling until the timeout
			}
			observed = true
			if code == driver.Valid {
				m.notifyValid(anchorID, message, hash)

				return
			}
		case <-ctx.Done():
			if !observed {
				// Every read attempt in the window errored: the chain was never actually reached, so
				// there is no evidence the anchor is invalid, only that it could not be observed.
				for _, l := range m.take(anchorID) {
					l.OnError(context.Background(), anchorID,
						errors.New("finality: could not reach the chain before the timeout"))
				}

				return
			}
			// The anchor never appeared. That is not evidence of a revert: the transaction may still
			// be in a mempool, or be submitted later by another party holding the delta.
			for _, l := range m.take(anchorID) {
				l.OnError(context.Background(), anchorID,
					errors.New("finality: the anchor was not applied before the timeout; the transaction may still land"))
			}

			return
		}
	}
}

// notifyValid hands a Valid verdict to the anchor's listeners. They get a fresh context, not the
// watch's: that one expires at the finality timeout, and a listener commits the transaction (with its
// own retries) under the context it is given, so an anchor found late in the window would leave it
// almost no time.
func (m *Manager) notifyValid(anchorID string, message string, hash []byte) {
	for _, l := range m.take(anchorID) {
		l.OnStatus(context.Background(), anchorID, driver.Valid, message, hash)
	}
}

// once wraps a listener so it is notified at most one time, however the resolution is reached.
func once(listener driver.FinalityListener) driver.FinalityListener {
	return &onceListener{listener: listener}
}

type onceListener struct {
	listener driver.FinalityListener
	fired    sync.Once
}

func (o *onceListener) OnStatus(ctx context.Context, txID string, status int, message string, tokenRequestHash []byte) {
	o.fired.Do(func() { o.listener.OnStatus(ctx, txID, status, message, tokenRequestHash) })
}

func (o *onceListener) OnError(ctx context.Context, txID string, err error) {
	o.fired.Do(func() { o.listener.OnError(ctx, txID, err) })
}
