/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package auditdb

import (
	"context"
	"database/sql"
	"math/big"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	tokenconfig "github.com/LFDT-Panurus/panurus/token/services/config"
	configmocks "github.com/LFDT-Panurus/panurus/token/services/config/mocks"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker"
	dbcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/multiplexed"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	cdriver "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	fscdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActionTypeConstantsMatchDriver(t *testing.T) {
	assert.Equal(t, dbdriver.Issue, Issue)
	assert.Equal(t, dbdriver.Transfer, Transfer)
	assert.Equal(t, dbdriver.Redeem, Redeem)
}

type wrongServiceProvider struct{}

func (wrongServiceProvider) GetService(any) (any, error) { return "wrong-type", nil }

func TestGetByTMSID_WrongServiceType(t *testing.T) {
	_, err := GetByTMSID(wrongServiceProvider{}, token.TMSID{Network: "n", Channel: "c", Namespace: "ns"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected service type")
}

type stubConfigService struct {
	cfg tdriver.Configuration
}

func (s stubConfigService) ConfigurationFor(_, _, _ string) (tdriver.Configuration, error) {
	return s.cfg, nil
}

type stubDriver struct {
	dbdriver.Driver
	store dbdriver.AuditTransactionStore
}

func (d stubDriver) NewAuditTransaction(_ fscdriver.PersistenceName, _ ...string) (dbdriver.AuditTransactionStore, error) {
	return d.store, nil
}

func TestNewStoreServiceManager_FailsOnInvalidLockerConfig(t *testing.T) {
	cp := &configmocks.Provider{}
	cp.IsSetStub = func(key string) bool {
		return strings.HasSuffix(key, "auditor.locker") ||
			strings.HasSuffix(key, "auditdb.persistence") ||
			strings.HasPrefix(key, "fsc.persistences.default")
	}
	cp.GetStringStub = func(key string) string {
		switch {
		case strings.HasSuffix(key, "auditdb.persistence"):
			return "default"
		case strings.HasSuffix(key, "fsc.persistences.default.type"):
			return "stub"
		default:
			return ""
		}
	}
	cp.UnmarshalKeyStub = func(key string, rawVal any) error {
		switch {
		case strings.HasSuffix(key, "auditor.locker"):
			return errors.New("malformed locker yaml")
		case strings.HasSuffix(key, ".type"):
			if p, ok := rawVal.(*string); ok {
				*p = "stub"
			}
			if p, ok := rawVal.(*cdriver.PersistenceType); ok {
				*p = "stub"
			}
		}

		return nil
	}
	cfg := tokenconfig.NewConfiguration(cp, "tms1", tdriver.TMSID{Network: "n", Channel: "c", Namespace: "ns"})
	st := &stubAuditStore{}
	drv := multiplexed.NewDriver(cp, dbdriver.NamedDriver{Name: "stub", Driver: stubDriver{store: st}})

	mgr := NewStoreServiceManager(stubConfigService{cfg: cfg}, drv, nil)
	_, err := mgr.StoreServiceByTMSId(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to unmarshal auditor.locker config")
	assert.False(t, st.closed, "shared underlying store must not be closed on locker config error")
}

type fencingStubLocker struct {
	stubLocker
	inTxErr    error
	inTxCalled bool
	inTxAnchor string
}

func (f *fencingStubLocker) AssertLocksHeldInTx(_ context.Context, _ *sql.Tx, anchor string) error {
	f.inTxCalled = true
	f.inTxAnchor = anchor

	return f.inTxErr
}

type stubAuditTx struct {
	sqlTx      *sql.Tx
	committed  bool
	rolledBack bool
}

func (w *stubAuditTx) Commit() error {
	w.committed = true

	return nil
}
func (w *stubAuditTx) Rollback()                      { w.rolledBack = true }
func (w *stubAuditTx) Impl() dbdriver.TransactionImpl { return w.sqlTx }
func (w *stubAuditTx) AddTokenRequest(context.Context, string, []byte, map[string][]byte, map[string][]byte, tdriver.PPHash) error {
	return nil
}
func (w *stubAuditTx) AddMovement(context.Context, ...dbdriver.MovementRecord) error { return nil }
func (w *stubAuditTx) AddTransaction(context.Context, ...dbdriver.TransactionRecord) error {
	return nil
}
func (w *stubAuditTx) SetStatus(context.Context, string, dbdriver.TxStatus, string) error { return nil }

type stubAuditStore struct {
	dbdriver.AuditTransactionStore
	tx     *stubAuditTx
	closed bool
}

func (s *stubAuditStore) NewTransactionStoreTransaction() (dbdriver.TransactionStoreTransaction, error) {
	return s.tx, nil
}

func (s *stubAuditStore) Close() error {
	s.closed = true

	return nil
}

type stubTokenRequest struct {
	anchor string
	raw    []byte
	ppHash token.PPHash
}

func (r *stubTokenRequest) ID() token.RequestAnchor { return token.RequestAnchor(r.anchor) }
func (r *stubTokenRequest) AuditRecord(context.Context) (*token.AuditRecord, error) {
	return &token.AuditRecord{
		Anchor:  token.RequestAnchor(r.anchor),
		Inputs:  token.NewInputStream(nil, nil, 64),
		Outputs: token.NewOutputStream(nil, 64),
	}, nil
}
func (r *stubTokenRequest) Bytes() ([]byte, error)                    { return r.raw, nil }
func (r *stubTokenRequest) AllApplicationMetadata() map[string][]byte { return nil }
func (r *stubTokenRequest) PublicParamsHash() token.PPHash            { return r.ppHash }
func (r *stubTokenRequest) String() string                            { return r.anchor }

func TestAppend_FencesLocksInsideWriteTransaction(t *testing.T) {
	raw := []byte("raw-token-request")

	t.Run("rolls back when AssertLocksHeldInTx fails", func(t *testing.T) {
		tx := &stubAuditTx{sqlTx: &sql.Tx{}}
		fl := &fencingStubLocker{inTxErr: locker.ErrLockNotHeld}
		store, err := NewStoreService(&stubAuditStore{tx: tx}, WithLocker(fl))
		require.NoError(t, err)

		err = store.Append(t.Context(), &stubTokenRequest{
			anchor: "anchor-fence",
			raw:    raw,
			ppHash: token.PPHash("pp-hash"),
		})
		require.ErrorIs(t, err, locker.ErrLockNotHeld)
		assert.True(t, fl.inTxCalled)
		assert.Equal(t, "anchor-fence", fl.inTxAnchor)
		assert.True(t, tx.rolledBack, "tx must roll back when in-tx lock assertion fails")
		assert.False(t, tx.committed, "tx must not commit when in-tx lock assertion fails")
	})

	t.Run("commits when AssertLocksHeldInTx succeeds", func(t *testing.T) {
		tx := &stubAuditTx{sqlTx: &sql.Tx{}}
		fl := &fencingStubLocker{}
		store, err := NewStoreService(&stubAuditStore{tx: tx}, WithLocker(fl))
		require.NoError(t, err)

		err = store.Append(t.Context(), &stubTokenRequest{
			anchor: "anchor-fence",
			raw:    raw,
			ppHash: token.PPHash("pp-hash"),
		})
		require.NoError(t, err)
		assert.True(t, fl.inTxCalled)
		assert.False(t, tx.rolledBack)
		assert.True(t, tx.committed)
	})
}

type conditionalStatusAuditStore struct {
	stubAuditStore
	updated bool
	err     error
}

func (s *conditionalStatusAuditStore) SetStatusIfPending(_ context.Context, _ string, _ dbdriver.TxStatus, _ string) (bool, error) {
	return s.updated, s.err
}

func TestSetStatusIfPending_AtomicAndNotification(t *testing.T) {
	t.Run("notifies only when updated is true", func(t *testing.T) {
		raw := &conditionalStatusAuditStore{updated: true}
		svc, err := NewStoreService(raw)
		require.NoError(t, err)

		ch := make(chan dbcommon.StatusEvent, 1)
		svc.AddStatusListener("tx-1", ch)
		defer svc.DeleteStatusListener("tx-1", ch)

		updated, err := svc.SetStatusIfPending(t.Context(), "tx-1", dbdriver.Confirmed, "ok")
		require.NoError(t, err)
		assert.True(t, updated)

		ev := <-ch
		assert.Equal(t, "tx-1", ev.TxID)
		assert.Equal(t, dbdriver.Confirmed, ev.ValidationCode)
	})

	t.Run("does not notify when updated is false", func(t *testing.T) {
		raw := &conditionalStatusAuditStore{updated: false}
		svc, err := NewStoreService(raw)
		require.NoError(t, err)

		ch := make(chan dbcommon.StatusEvent, 1)
		svc.AddStatusListener("tx-2", ch)
		defer svc.DeleteStatusListener("tx-2", ch)

		updated, err := svc.SetStatusIfPending(t.Context(), "tx-2", dbdriver.Deleted, "already finalized")
		require.NoError(t, err)
		assert.False(t, updated)
		assert.Empty(t, ch)
	})
}

func TestCheckedTokenRequestIterator_RejectsCorruptRecord(t *testing.T) {
	it := &checkedTokenRequestIterator{
		it: iterators.Slice([]*dbdriver.TokenRequestRecord{
			{TxID: "tx-corrupt", TokenRequest: []byte("not-a-valid-proto")},
		}),
	}
	rec, err := it.Next()
	require.Error(t, err)
	assert.Nil(t, rec)
	assert.ErrorIs(t, err, integrity.ErrMalformedTokenRequest)
}

func TestFilters_SumIgnoresNilRecordsAndAmounts(t *testing.T) {
	pf := &PaymentsFilter{
		records: []*dbdriver.MovementRecord{
			nil,
			{EnrollmentID: "alice", Amount: nil},
			{EnrollmentID: "alice", Amount: big.NewInt(-10)},
		},
	}
	assert.Equal(t, big.NewInt(10), pf.Sum())

	hf := &HoldingsFilter{
		records: []*dbdriver.MovementRecord{
			nil,
			{EnrollmentID: "alice", Amount: nil},
			{EnrollmentID: "alice", Amount: big.NewInt(25)},
		},
	}
	assert.Equal(t, big.NewInt(25), hf.Sum())
	assert.Equal(t, map[string]*big.Int{"alice": big.NewInt(25)}, hf.SumByEnrollmentID())
}
