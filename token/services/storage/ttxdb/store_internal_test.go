/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttxdb

import (
	"context"
	"maps"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	dbcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/common"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type reviewFakeOwnerTxStore struct {
	dbdriver.TokenTransactionStore
	updated bool
	acks    map[string][]byte
	reqs    []*dbdriver.TokenRequestRecord
}

func (f *reviewFakeOwnerTxStore) SetStatusIfPending(context.Context, string, dbdriver.TxStatus, string) (bool, error) {
	return f.updated, nil
}

func (f *reviewFakeOwnerTxStore) GetTransactionEndorsementAcks(context.Context, string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(f.acks))
	maps.Copy(out, f.acks)

	return out, nil
}

func (f *reviewFakeOwnerTxStore) QueryTokenRequests(context.Context, dbdriver.QueryTokenRequestsParams) (dbdriver.TokenRequestIterator, error) {
	return iterators.Slice(f.reqs), nil
}

func TestTTXDBReviewFixes(t *testing.T) {
	t.Run("SetStatusIfPending notifies only when updated", func(t *testing.T) {
		raw := &reviewFakeOwnerTxStore{updated: true}
		svc, err := newStoreService(raw)
		require.NoError(t, err)

		ch := make(chan dbcommon.StatusEvent, 1)
		svc.AddStatusListener("tx-1", ch)
		defer svc.DeleteStatusListener("tx-1", ch)

		updated, err := svc.SetStatusIfPending(t.Context(), "tx-1", dbdriver.Confirmed, "ok")
		require.NoError(t, err)
		assert.True(t, updated)
		assert.Equal(t, dbdriver.Confirmed, (<-ch).ValidationCode)

		raw.updated = false
		updated, err = svc.SetStatusIfPending(t.Context(), "tx-1", dbdriver.Orphan, "stale")
		require.NoError(t, err)
		assert.False(t, updated)
		assert.Empty(t, ch)
	})

	t.Run("TokenRequests rejects corrupt stored token request", func(t *testing.T) {
		raw := &reviewFakeOwnerTxStore{
			reqs: []*dbdriver.TokenRequestRecord{{TxID: "tx-bad", TokenRequest: []byte("corrupt")}},
		}
		svc, err := newStoreService(raw)
		require.NoError(t, err)

		it, err := svc.TokenRequests(t.Context(), QueryTokenRequestsParams{})
		require.NoError(t, err)
		defer it.Close()

		rec, err := it.Next()
		require.Error(t, err)
		assert.Nil(t, rec)
		assert.ErrorIs(t, err, integrity.ErrMalformedTokenRequest)
	})

	t.Run("GetTransactionEndorsementAcks drops empty endorser key", func(t *testing.T) {
		raw := &reviewFakeOwnerTxStore{
			acks: map[string][]byte{
				"":                             []byte("bad-empty"),
				token.Identity(nil).UniqueID(): []byte("bad-nil-hash"),
				"valid-endorser":               []byte("sig"),
			},
		}
		svc, err := newStoreService(raw)
		require.NoError(t, err)

		acks, err := svc.GetTransactionEndorsementAcks(t.Context(), "tx-1")
		require.NoError(t, err)
		assert.Equal(t, map[string][]byte{"valid-endorser": []byte("sig")}, acks)
	})
}
