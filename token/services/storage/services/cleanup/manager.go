/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cleanup

import (
	"context"
	"sync"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/google/uuid"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

//go:generate counterfeiter -test -o fake_storage_test.go -fake-name Storage . Storage

// DeletedToken represents a token that has been deleted and needs key cleanup
type DeletedToken struct {
	TxID          string
	Index         uint64
	OwnerIdentity []byte
	OwnerType     string
	DeletedAt     time.Time
}

// Storage defines the interface for querying deleted tokens
type Storage interface {
	// AcquireCleanupLeadership acquires an advisory lock for cleanup leadership
	AcquireCleanupLeadership(ctx context.Context) (Leadership, bool, error)
	// GetDeletedTokensPendingSKICleanup returns deleted tokens older than the specified duration that haven't had their SKI keys cleaned.
	// Only tokens owned by this node are returned, since this node only holds the secret keys for tokens it owns.
	GetDeletedTokensPendingSKICleanup(ctx context.Context, olderThan time.Duration, limit int) ([]DeletedToken, error)
	// MarkTokenCleaned marks a token as having its SKI keys cleaned up
	MarkTokenCleaned(ctx context.Context, txID string, index uint64, cleanedBy string) error
}

//go:generate counterfeiter -test -o fake_leadership_test.go -fake-name Leadership . Leadership

// Leadership represents an acquired advisory lock leadership session
type Leadership interface {
	// Close releases the leadership lock
	Close() error
}

//go:generate counterfeiter -test -o fake_identity_provider_test.go -fake-name IdentityProvider . SKIProvider

// SKIProvider provides methods to derive SKIs from identities
type SKIProvider interface {
	// GetSKIsFromIdentity derives one or more SKIs from an owner identity
	GetSKIsFromIdentity(ctx context.Context, identity []byte, identityType string) ([]string, error)
}

//go:generate counterfeiter -test -o fake_keystore_test.go -fake-name Keystore . Keystore

// Keystore provides key deletion operations
type Keystore interface {
	// Delete removes the key with the given identifier
	Delete(id string) error
	// Close closes the keystore
	Close() error
}

//go:generate counterfeiter -test -o fake_keystore_provider_test.go -fake-name KeystoreProvider . KeystoreProvider

// KeystoreProvider provides access to keystores
type KeystoreProvider interface {
	// Keystore returns the keystore for the given TMS
	Keystore(tmsID token.TMSID) (Keystore, error)
}

// Manager handles the cleanup of cryptographic keys for deleted tokens
type Manager struct {
	logger           logging.Logger
	storage          Storage
	skiProvider      SKIProvider
	keystoreProvider KeystoreProvider
	tmsID            token.TMSID
	config           Config
	//nolint:containedctx // long-running service lifecycle, not a per-request context
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	started bool
	mu      sync.Mutex
}

// NewManager creates a new keystore cleanup manager
func NewManager(
	logger logging.Logger,
	storage Storage,
	skiProvider SKIProvider,
	keystoreProvider KeystoreProvider,
	tmsID token.TMSID,
	config Config,
) *Manager {
	return &Manager{
		logger:           logger,
		storage:          storage,
		skiProvider:      skiProvider,
		keystoreProvider: keystoreProvider,
		tmsID:            tmsID,
		config:           config,
	}
}

// Start begins the cleanup process
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.config.Enabled {
		m.logger.Debugf("keystore cleanup is disabled")

		return nil
	}

	if m.started {
		return errors.Errorf("cleanup manager already started")
	}

	if err := m.validateConfig(); err != nil {
		return err
	}

	if m.config.InstanceID == "" {
		m.config.InstanceID = "cleanup-" + uuid.NewString()
	}

	// The context is deliberately held on the manager: it scopes the background cleanup loop
	// started below and is cancelled by Stop, so its lifetime is the manager's, not a caller's.
	//nolint:fatcontext // long-running service lifecycle, not a per-request context
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.started = true

	m.wg.Add(1)
	go m.cleanupLoop()

	m.logger.Infof("keystore cleanup manager started (TTL: %s, Scan Interval: %s, Batch Size: %d, Workers: %d, Instance ID: %s)",
		m.config.TTL, m.config.ScanInterval, m.config.BatchSize, m.config.WorkerCount, m.config.InstanceID)

	return nil
}

// Stop gracefully stops the cleanup process
func (m *Manager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.started {
		return nil
	}

	m.logger.Infof("stopping keystore cleanup manager")
	m.cancel()
	m.wg.Wait()
	m.started = false
	m.logger.Infof("keystore cleanup manager stopped")

	return nil
}

// cleanupLoop is the main loop that periodically scans for deleted tokens needing cleanup
func (m *Manager) cleanupLoop() {
	defer m.wg.Done()

	// Run initial sweep immediately
	if err := m.runSweep(m.ctx); err != nil && !errors.Is(err, context.Canceled) {
		m.logger.Warnf("initial keystore cleanup sweep failed: %v", err)
	}
	if m.ctx.Err() != nil {
		m.logger.Debugf("cleanup loop stopped")

		return
	}

	ticker := time.NewTicker(m.config.ScanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-m.ctx.Done():
			m.logger.Debugf("cleanup loop stopped")

			return
		case <-ticker.C:
			if err := m.runSweep(m.ctx); err != nil && !errors.Is(err, context.Canceled) {
				m.logger.Warnf("keystore cleanup sweep failed: %v", err)
			}
		}
	}
}

func (m *Manager) validateConfig() error {
	switch {
	case m.config.TTL <= 0:
		return errors.Errorf("invalid cleanup TTL [%s]", m.config.TTL)
	case m.config.ScanInterval <= 0:
		return errors.Errorf("invalid cleanup scan interval [%s]", m.config.ScanInterval)
	case m.config.BatchSize <= 0:
		return errors.Errorf("invalid cleanup batch size [%d]", m.config.BatchSize)
	case m.config.WorkerCount <= 0:
		return errors.Errorf("invalid cleanup worker count [%d]", m.config.WorkerCount)
	default:
		return nil
	}
}

func (m *Manager) runSweep(ctx context.Context) error {
	leadership, acquired, err := m.storage.AcquireCleanupLeadership(ctx)
	if err != nil {
		return errors.Wrapf(err, "failed to acquire cleanup leadership")
	}
	if !acquired {
		m.logger.Debugf("cleanup leadership not acquired")

		return nil
	}
	defer func() {
		if err := leadership.Close(); err != nil {
			m.logger.Warnf("failed to release cleanup leadership: %v", err)
		}
	}()

	m.logger.Debugf("scanning for deleted tokens older than %s (batch size: %d)",
		m.config.TTL, m.config.BatchSize)

	tokens, err := m.storage.GetDeletedTokensPendingSKICleanup(ctx, m.config.TTL, m.config.BatchSize)
	if err != nil {
		return errors.Wrapf(err, "failed to get deleted tokens")
	}

	if len(tokens) == 0 {
		m.logger.Debugf("no deleted tokens found needing cleanup")

		return nil
	}

	m.logger.Debugf("found %d deleted token(s) needing key cleanup", len(tokens))

	return m.cleanupTokens(ctx, tokens)
}

// cleanupTokens processes deleted tokens using local workers
func (m *Manager) cleanupTokens(ctx context.Context, tokens []DeletedToken) error {
	work := make(chan DeletedToken)
	errCh := make(chan error, len(tokens))
	var workerWG sync.WaitGroup

	// Start workers
	for range m.config.WorkerCount {
		workerWG.Add(1)
		go m.worker(ctx, &workerWG, work, errCh)
	}

	// Fan out work to workers
	var fanOutErr error
fanOutLoop:
	for _, token := range tokens {
		if ctx.Err() != nil {
			m.logger.Debugf("cleanup tokens cancelled")
			fanOutErr = errors.Wrapf(ctx.Err(), "cleanup tokens cancelled")

			break fanOutLoop
		}
		select {
		case work <- token:
			// continue
		case <-ctx.Done():
			m.logger.Debugf("cleanup tokens cancelled")
			fanOutErr = errors.Wrapf(ctx.Err(), "cleanup tokens cancelled")

			break fanOutLoop
		}
	}
	close(work)

	workerWG.Wait()
	close(errCh)

	// Collect errors
	failures := 0
	errs := make([]error, 0, len(tokens)+1)
	if fanOutErr != nil {
		errs = append(errs, fanOutErr)
	}
	for err := range errCh {
		if err == nil {
			continue
		}
		failures++
		m.logger.Warnf("cleanup failure: %v", err)
		errs = append(errs, err)
	}

	if failures > 0 || fanOutErr != nil {
		m.logger.Warnf("completed cleanup sweep: fetched=%d, failed=%d, interrupted=%v",
			len(tokens), failures, fanOutErr != nil)
	} else {
		m.logger.Debugf("completed cleanup sweep: processed=%d, all succeeded", len(tokens))
	}

	return errors.Join(errs...)
}

func (m *Manager) worker(ctx context.Context, wg *sync.WaitGroup, work <-chan DeletedToken, errCh chan<- error) {
	defer wg.Done()

	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case token, ok := <-work:
			if !ok {
				return
			}
			if err := m.cleanupToken(ctx, token); err != nil {
				errCh <- err
			}
		}
	}
}

// cleanupToken cleans up keys for a single deleted token
func (m *Manager) cleanupToken(ctx context.Context, token DeletedToken) error {
	m.logger.Debugf("cleaning up keys for deleted token [%s:%d]", token.TxID, token.Index)

	// Get keystore
	keystore, err := m.keystoreProvider.Keystore(m.tmsID)
	if err != nil {
		return errors.Wrapf(err, "failed to get keystore for token [%s:%d]", token.TxID, token.Index)
	}

	// Derive SKIs from owner identity
	skis, err := m.skiProvider.GetSKIsFromIdentity(ctx, token.OwnerIdentity, token.OwnerType)
	if err != nil {
		return errors.Wrapf(err, "failed to derive SKIs for token [%s:%d]", token.TxID, token.Index)
	}

	if len(skis) == 0 {
		m.logger.Warnf("no SKIs derived for token [%s:%d], skipping", token.TxID, token.Index)
		// No SKIs means this owner type has no per-token key material to remove (for example
		// X.509 or composite owners, see NoopSKIProvider). Mark the token as cleaned to avoid rescanning it on
		// every sweep: "cleaned" here records "nothing to delete", not "keys were deleted".
		if err := m.storage.MarkTokenCleaned(ctx, token.TxID, token.Index, m.config.InstanceID); err != nil {
			return errors.Wrapf(err, "failed to mark token [%s:%d] as cleaned", token.TxID, token.Index)
		}

		return nil
	}

	if keystore == nil {
		return errors.Errorf("keystore is nil for token [%s:%d]", token.TxID, token.Index)
	}

	m.logger.Debugf("deleting %d key(s) for token [%s:%d]", len(skis), token.TxID, token.Index)

	// Delete each key
	var deleteErrors []error
	for _, ski := range skis {
		if err := keystore.Delete(ski); err != nil {
			m.logger.Warnf("failed to delete key [%s] for token [%s:%d]: %v", ski, token.TxID, token.Index, err)
			deleteErrors = append(deleteErrors, err)
		} else {
			m.logger.Debugf("deleted key [%s] for token [%s:%d]", ski, token.TxID, token.Index)
		}
	}

	// All-or-nothing: if *any* deletion failed, return an error without marking the token as
	// cleaned, so the next sweep retries it. Marking a token cleaned while some of its key
	// material is still in the keystore would turn a transient error into a permanent,
	// un-retriable key-retention hole. Re-deleting the keys that did succeed is harmless,
	// because Keystore.Delete is idempotent.
	if len(deleteErrors) > 0 {
		return errors.Wrapf(
			errors.Join(deleteErrors...),
			"failed to delete %d of %d key(s) for token [%s:%d]",
			len(deleteErrors), len(skis), token.TxID, token.Index,
		)
	}

	// Every key was deleted: record the token as cleaned so it is not reprocessed.
	if err := m.storage.MarkTokenCleaned(ctx, token.TxID, token.Index, m.config.InstanceID); err != nil {
		return errors.Wrapf(err, "failed to mark token [%s:%d] as cleaned", token.TxID, token.Index)
	}

	m.logger.Infof("successfully cleaned up keys for token [%s:%d]", token.TxID, token.Index)

	return nil
}
