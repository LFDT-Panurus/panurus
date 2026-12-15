/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorserdb

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errQueryFailed is a sentinel standing in for a driver-level cause a caller may want to match,
// such as sql.ErrNoRows or a driver sentinel error.
var errQueryFailed = errors.New("driver query failed")

// failingEndorserStore is an EndorserStore whose QueryValidations always fails with
// errQueryFailed.
type failingEndorserStore struct{}

func (failingEndorserStore) Close() error { return nil }

func (failingEndorserStore) NewEndorserStoreTransaction() (dbdriver.EndorserStoreTransaction, error) {
	return nil, errQueryFailed
}

func (failingEndorserStore) QueryValidations(context.Context, dbdriver.QueryValidationRecordsParams) (dbdriver.ValidationRecordsIterator, error) {
	return nil, errQueryFailed
}

func (failingEndorserStore) GetStatus(context.Context, string) (dbdriver.TxStatus, string, error) {
	return dbdriver.Unknown, "", errQueryFailed
}

func (failingEndorserStore) RecordValidationFailure(context.Context, string, []byte, tdriver.PPHash, string) error {
	return errQueryFailed
}

func (failingEndorserStore) QueryValidationFailures(context.Context, dbdriver.QueryValidationFailureRecordsParams) (dbdriver.ValidationFailureRecordsIterator, error) {
	return nil, errQueryFailed
}

// TestValidationRecordsPreservesErrorChain checks that a driver failure surfaced by
// ValidationRecords stays matchable with errors.Is. Building the error by interpolating the cause
// into a new message (errors.Errorf with %s) would break every caller that switches on the
// underlying cause.
func TestValidationRecordsPreservesErrorChain(t *testing.T) {
	store := &StoreService{
		StatusSupport: common.NewStatusSupport(),
		db:            failingEndorserStore{},
	}

	it, err := store.ValidationRecords(t.Context(), QueryValidationRecordsParams{})
	require.Error(t, err)
	assert.Nil(t, it)
	require.ErrorIs(t, err, errQueryFailed, "the driver cause must remain unwrappable")
	assert.Contains(t, err.Error(), "failed to query validation records")
}

type statusTxStub struct{}

func (statusTxStub) Commit() error                  { return nil }
func (statusTxStub) Rollback()                      {}
func (statusTxStub) Impl() dbdriver.TransactionImpl { return nil }
func (statusTxStub) AddValidationRecord(context.Context, string, []byte, map[string][]byte, tdriver.PPHash) error {
	return nil
}
func (statusTxStub) DeleteValidationRecord(context.Context, string) error { return nil }
func (statusTxStub) SetStatus(context.Context, string, dbdriver.TxStatus, string) error {
	return nil
}

type statusEndorserStore struct{ failingEndorserStore }

func (statusEndorserStore) NewEndorserStoreTransaction() (dbdriver.EndorserStoreTransaction, error) {
	return statusTxStub{}, nil
}

func TestSetStatus_NotifiesValidationMessage(t *testing.T) {
	store := &StoreService{
		StatusSupport: common.NewStatusSupport(),
		db:            statusEndorserStore{},
	}

	ch := make(chan common.StatusEvent, 1)
	store.AddStatusListener("tx-1", ch)
	defer store.DeleteStatusListener("tx-1", ch)

	require.NoError(t, store.SetStatus(t.Context(), "tx-1", dbdriver.Deleted, "invalid endorsement"))

	ev := <-ch
	assert.Equal(t, "tx-1", ev.TxID)
	assert.Equal(t, dbdriver.Deleted, ev.ValidationCode)
	assert.Equal(t, "invalid endorsement", ev.ValidationMessage)
}

type wrongTypeProvider struct{}

func (wrongTypeProvider) GetService(any) (any, error) { return "not-a-manager", nil }

func TestGetByTMSId_WrongServiceType(t *testing.T) {
	_, err := GetByTMSId(wrongTypeProvider{}, token.TMSID{Network: "n", Channel: "c", Namespace: "ns"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected service type")
}

func TestValidationRecordsIterator_RejectsCorruptRecord(t *testing.T) {
	it := &ValidationRecordsIterator{
		it: iterators.Slice([]*dbdriver.ValidationRecord{
			{TxID: "tx-corrupt", TokenRequest: []byte("not-a-valid-request")},
		}),
	}
	rec, err := it.Next()
	require.Error(t, err)
	assert.Nil(t, rec)
	assert.ErrorIs(t, err, integrity.ErrMalformedTokenRequest)
}
