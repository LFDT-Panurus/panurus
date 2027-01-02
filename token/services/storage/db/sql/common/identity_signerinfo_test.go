/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/integrity"
	cache2 "github.com/LFDT-Panurus/panurus/token/services/utils/cache"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/require"
)

type recordingCache struct {
	entries map[string]bool
	adds    []string
}

func newRecordingCache() *recordingCache {
	return &recordingCache{entries: map[string]bool{}}
}

func (c *recordingCache) Get(key string) (bool, bool) {
	v, ok := c.entries[key]

	return v, ok
}

func (c *recordingCache) GetOrLoad(key string, loader func() (bool, error)) (bool, bool, error) {
	if v, ok := c.entries[key]; ok {
		return v, true, nil
	}
	v, err := loader()
	if err != nil {
		return false, false, err
	}
	c.Add(key, v)

	return v, false, nil
}

func (c *recordingCache) Add(key string, value bool) {
	c.entries[key] = value
	c.adds = append(c.adds, key)
}

func (c *recordingCache) Delete(key string) {
	delete(c.entries, key)
}

const signersSelect = "SELECT identity_hash FROM SIGNERS WHERE \\(identity_hash\\) IN \\(\\(\\$1\\), \\(\\$2\\), \\(\\$3\\)\\)"

func newSignerInfoStore(t *testing.T, signerInfoCache cache[bool]) *sqlFixture[*IdentityStore] {
	t.Helper()

	return newSQLFixture(t, func(db *sql.DB, _ sqlmock.Sqlmock) *IdentityStore {
		return &IdentityStore{
			readDB:          db,
			writeDB:         db,
			table:           identityTables{IdentityInfo: "ID_INFO", Signers: "SIGNERS"},
			ci:              newTestInterpreter(),
			signerInfoCache: signerInfoCache,
			auditInfoCache:  cache2.NewNoCache[[]byte](),
			errorWrapper:    passthroughErrorWrapper{},
		}
	})
}

func threeSigners() ([]tdriver.Identity, []string) {
	ids := []tdriver.Identity{[]byte("alice"), []byte("bob"), []byte("carol")}
	hashes := make([]string, len(ids))
	for i, id := range ids {
		hashes[i] = id.UniqueID()
	}

	return ids, hashes
}

// Regression test for #2562: the scan must fail, not the query.
func TestGetExistingSignerInfo_TruncatedScanIsAnError(t *testing.T) {
	signerInfoCache := newRecordingCache()
	f := newSignerInfoStore(t, signerInfoCache)
	ids, hashes := threeSigners()

	f.mock.ExpectQuery(signersSelect).
		WithArgs(hashes[0], hashes[1], hashes[2]).
		WillReturnRows(sqlmock.NewRows([]string{"identity_hash"}).
			AddRow(hashes[0]).
			AddRow(hashes[1]).
			AddRow(hashes[2]).
			RowError(1, errors.New("connection reset by peer"))).
		RowsWillBeClosed()

	existing, err := f.store.GetExistingSignerInfo(t.Context(), ids...)

	require.Error(t, err, "a scan truncated by a connection failure must be reported, not read as an empty tail")
	require.ErrorContains(t, err, "connection reset by peer")
	require.Nil(t, existing)
	require.Empty(t, signerInfoCache.adds,
		"nothing may be cached from a truncated scan: caching false for an unreached row makes a real signer permanently invisible")
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func TestGetExistingSignerInfo_CachesVerdictsOnCompleteScan(t *testing.T) {
	signerInfoCache := newRecordingCache()
	f := newSignerInfoStore(t, signerInfoCache)
	ids, hashes := threeSigners()

	f.mock.ExpectQuery(signersSelect).
		WithArgs(hashes[0], hashes[1], hashes[2]).
		WillReturnRows(sqlmock.NewRows([]string{"identity_hash"}).
			AddRow(hashes[0]).
			AddRow(hashes[2]))

	existing, err := f.store.GetExistingSignerInfo(t.Context(), ids...)

	require.NoError(t, err)
	require.ElementsMatch(t, []string{hashes[0], hashes[2]}, existing)
	require.Equal(t, map[string]bool{hashes[0]: true, hashes[1]: false, hashes[2]: true}, signerInfoCache.entries)

	// Served from the cache: ExpectationsWereMet fails if a second query is issued.
	existing, err = f.store.GetExistingSignerInfo(t.Context(), ids...)

	require.NoError(t, err)
	require.ElementsMatch(t, []string{hashes[0], hashes[2]}, existing)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

func TestGetExistingSignerInfo_QueryErrorIsReported(t *testing.T) {
	signerInfoCache := newRecordingCache()
	f := newSignerInfoStore(t, signerInfoCache)
	ids, hashes := threeSigners()

	f.mock.ExpectQuery(signersSelect).
		WithArgs(hashes[0], hashes[1], hashes[2]).
		WillReturnError(errors.New("statement timeout"))

	existing, err := f.store.GetExistingSignerInfo(t.Context(), ids...)

	require.ErrorContains(t, err, "statement timeout")
	require.Nil(t, existing)
	require.Empty(t, signerInfoCache.adds)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// hookCache runs onGet on every Get, before it answers.
type hookCache struct {
	*recordingCache
	onGet func(key string)
}

func (c *hookCache) Get(key string) (bool, bool) {
	if c.onGet != nil {
		c.onGet(key)
	}

	return c.recordingCache.Get(key)
}

// Regression test for #2586: a store that lands while a read is in flight must
// keep its cached positive, even if the read's query did not see the row.
func TestGetExistingSignerInfo_DoesNotOverwriteConcurrentStore(t *testing.T) {
	for name, evict := range map[string]bool{"cached true kept": false, "cached true evicted": true} {
		t.Run(name, func(t *testing.T) {
			c := &hookCache{recordingCache: newRecordingCache()}
			f := newSignerInfoStore(t, c)
			ids, hashes := threeSigners()

			stored := false
			c.onGet = func(key string) {
				// Fires once, after the read began: store bob (hashes[1]) while the read is in flight.
				if stored || key != hashes[2] {
					return
				}
				stored = true
				require.NoError(t, f.store.StoreSignerInfo(t.Context(), ids[1], []byte("info")))
				if evict {
					c.Delete(hashes[1])
				}
			}
			// The store runs first (from the hook), then the read's query, whose
			// snapshot predates the store: bob is missing from it.
			f.mock.ExpectExec(signerInfoInsert).WillReturnResult(sqlmock.NewResult(1, 1))
			f.mock.ExpectQuery(signersSelect).
				WithArgs(hashes[0], hashes[1], hashes[2]).
				WillReturnRows(sqlmock.NewRows([]string{"identity_hash"}).AddRow(hashes[0]))

			existing, err := f.store.GetExistingSignerInfo(t.Context(), ids...)
			require.NoError(t, err)
			require.ElementsMatch(t, []string{hashes[0]}, existing)

			if !evict {
				v, ok := c.recordingCache.Get(hashes[1])
				require.True(t, ok)
				require.True(t, v, "the read overwrote a concurrent store's positive with a stale negative")
			} else {
				_, ok := c.recordingCache.Get(hashes[1])
				require.False(t, ok, "the read cached a stale negative for a signer stored while it was in flight")
			}
			// Unaffected hashes keep their verdicts.
			v, ok := c.recordingCache.Get(hashes[0])
			require.True(t, ok)
			require.True(t, v)
			require.NoError(t, f.mock.ExpectationsWereMet())
		})
	}
}

// A store that lands before a read begins must not stop that read from caching negatives.
func TestGetExistingSignerInfo_CachesNegativesAfterEarlierStore(t *testing.T) {
	c := newRecordingCache()
	f := newSignerInfoStore(t, c)
	ids, hashes := threeSigners()

	f.mock.ExpectExec(signerInfoInsert).WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, f.store.StoreSignerInfo(t.Context(), ids[0], []byte("info")))

	// alice is cached true by the store; only bob and carol are looked up.
	f.mock.ExpectQuery("SELECT identity_hash FROM SIGNERS WHERE \\(identity_hash\\) IN \\(\\(\\$1\\), \\(\\$2\\)\\)").
		WithArgs(hashes[1], hashes[2]).
		WillReturnRows(sqlmock.NewRows([]string{"identity_hash"}))
	existing, err := f.store.GetExistingSignerInfo(t.Context(), ids...)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hashes[0]}, existing)
	for _, h := range hashes[1:] {
		v, ok := c.Get(h)
		require.True(t, ok, "negative must be cached")
		require.False(t, v)
	}
	require.NoError(t, f.mock.ExpectationsWereMet())
}

const (
	signerInfoUpsert = "INSERT INTO SIGNERS \\(identity_hash, identity, info\\) VALUES \\(\\$1, \\$2, \\$3\\) ON CONFLICT \\(identity_hash\\) DO UPDATE SET info=excluded\\.info WHERE SIGNERS\\.identity = excluded\\.identity"
	signerInfoDelete = "DELETE FROM SIGNERS WHERE \\(identity_hash = \\$1\\) AND \\(identity = \\$2\\)"
)

func TestUpsertSignerInfo_IdentityMismatchReturnsError(t *testing.T) {
	c := newRecordingCache()
	f := newSignerInfoStore(t, c)
	id := tdriver.Identity("alice")
	h := id.UniqueID()

	// RowsAffected == 0 means the row exists under identity_hash with a different identity.
	f.mock.ExpectExec(signerInfoUpsert).
		WithArgs(h, id, []byte("new-info")).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err := f.store.UpsertSignerInfo(t.Context(), id, []byte("new-info"))
	require.Error(t, err)
	require.ErrorIs(t, err, integrity.ErrIdentityMismatch)
	require.Empty(t, c.adds, "failed upsert must not populate signerInfoCache")
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// Regression test for #3115: a delete that lands while GetExistingSignerInfo is in flight
// must not have its evicted entry re-cached as true by the stale read.
func TestGetExistingSignerInfo_DoesNotOverwriteConcurrentDelete(t *testing.T) {
	c := &hookCache{recordingCache: newRecordingCache()}
	f := newSignerInfoStore(t, c)
	ids, hashes := threeSigners()

	deleted := false
	c.onGet = func(key string) {
		if deleted || key != hashes[2] {
			return
		}
		deleted = true
		require.NoError(t, f.store.DeleteSignerInfo(t.Context(), ids[0]))
	}
	f.mock.ExpectExec(signerInfoDelete).
		WithArgs(hashes[0], ids[0]).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// The read's snapshot predates the delete, so alice (hashes[0]) is still returned.
	f.mock.ExpectQuery(signersSelect).
		WithArgs(hashes[0], hashes[1], hashes[2]).
		WillReturnRows(sqlmock.NewRows([]string{"identity_hash"}).AddRow(hashes[0]))

	existing, err := f.store.GetExistingSignerInfo(t.Context(), ids...)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hashes[0]}, existing)

	// Positives must NOT be cached when a delete ran concurrently.
	_, ok := c.recordingCache.Get(hashes[0])
	require.False(t, ok, "stale read must not re-cache a positive after a concurrent delete")
	// Negatives remain valid because no store ran concurrently.
	v, ok := c.recordingCache.Get(hashes[1])
	require.True(t, ok)
	require.False(t, v)
	require.NoError(t, f.mock.ExpectationsWereMet())
}

// Regression test for #3115: if a delete lands between sampling deletesBefore and
// cacheStoredSigner, the store must evict rather than cache true.
func TestCacheStoredSigner_EvictsAfterConcurrentDelete(t *testing.T) {
	c := newRecordingCache()
	f := newSignerInfoStore(t, c)
	id := tdriver.Identity("alice")
	h := id.UniqueID()

	deletesBefore := f.store.currentSignerDeletes()
	f.mock.ExpectExec(signerInfoDelete).
		WithArgs(h, id).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, f.store.DeleteSignerInfo(t.Context(), id))

	// Simulate an in-flight store finishing after the delete.
	f.store.cacheStoredSigner(h, deletesBefore)

	_, ok := c.Get(h)
	require.False(t, ok, "stale store finishing after a delete must not cache true")
	require.NoError(t, f.mock.ExpectationsWereMet())
}
