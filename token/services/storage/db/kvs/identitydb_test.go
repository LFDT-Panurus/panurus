/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package kvs

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIdentityStoreGetConfigurationID asserts that GetConfigurationID reports a configuration's
// own conf_id, and reports none for a configuration that was never stored.
//
// The second case is not merely a miss. This store keys a configuration by
// mergeIDURL(id, url) = base64(id||url), with no separator between the two fields, so distinct
// (id, url) pairs whose concatenations agree land on the same key: {ID: "bob", URL: "/msp/alice"}
// and {ID: "bob/msp", URL: "/alice"} both key on base64("bob/msp/alice"), which is why a path
// prefix moving between the two fields is enough. The underlying Get then returns whichever
// record is stored there,
// whatever its own ID and URL are. Handing that record's conf_id back would make
// LocalMembership.confIDFor treat the second configuration as already stored and bind its
// identities under the first one's conf_id, and SignerRouter.Register would overwrite the first
// configuration's entry with the second one's KeyManager. Identities of the first would then be
// deserialized by the wrong KeyManager with the cryptographic probe skipped - the failure that
// deriving conf_id from an unambiguous encoding of (ID, Type, URL) exists to prevent.
func TestIdentityStoreGetConfigurationID(t *testing.T) {
	backend, err := NewInMemory()
	require.NoError(t, err)
	tmsID := token.TMSID{Network: "apple", Channel: "pears", Namespace: "strawberries"}
	db := NewIdentityStore(backend, tmsID)
	ctx := t.Context()

	// a separator inside two fields: the shape whose conf_id changed when field escaping was
	// introduced, so the shape that must survive a round-trip through the store unchanged
	stored := storage.IdentityConfiguration{
		ID:     "alice@org1",
		Type:   "Owner",
		URL:    "/msp/alice@org1",
		Config: []byte("config"),
		Raw:    []byte("raw"),
	}
	require.NoError(t, db.AddConfiguration(ctx, stored))

	confID, err := db.GetConfigurationID(ctx, stored.ID, stored.Type, stored.URL)
	require.NoError(t, err)
	assert.Equal(t, stored.UniqueID(), confID)

	// plain misses
	for _, missing := range []storage.IdentityConfiguration{
		{ID: "non-existent", Type: stored.Type, URL: stored.URL},
		{ID: stored.ID, Type: "non-existent", URL: stored.URL},
		{ID: stored.ID, Type: stored.Type, URL: "non-existent"},
	} {
		confID, err := db.GetConfigurationID(ctx, missing.ID, missing.Type, missing.URL)
		require.NoError(t, err)
		assert.Empty(t, confID, "an unstored configuration must report no conf_id, not an error")
	}

	// a configuration that collides with a stored one on base64(id||url) must still report no
	// conf_id, never the stored configuration's, and must not be returned by GetConfiguration
	// or reported as existing by ConfigurationExists
	first := storage.IdentityConfiguration{ID: "bob", Type: stored.Type, URL: "/msp/alice", Config: []byte("config")}
	colliding := storage.IdentityConfiguration{ID: "bob/msp", Type: stored.Type, URL: "/alice"}
	require.Equal(t, mergeIDURL(first.ID, first.URL), mergeIDURL(colliding.ID, colliding.URL),
		"precondition: the two configurations must share a row key, otherwise this test proves nothing")
	require.NoError(t, db.AddConfiguration(ctx, first))

	collidingCfg, err := db.GetConfiguration(ctx, colliding.ID, colliding.Type, colliding.URL)
	require.NoError(t, err)
	assert.Nil(t, collidingCfg, "GetConfiguration must not return a colliding configuration")

	collidingExists, err := db.ConfigurationExists(ctx, colliding.ID, colliding.Type, colliding.URL)
	require.NoError(t, err)
	assert.False(t, collidingExists, "ConfigurationExists must return false for a colliding configuration")

	firstExists, err := db.ConfigurationExists(ctx, first.ID, first.Type, first.URL)
	require.NoError(t, err)
	assert.True(t, firstExists, "ConfigurationExists must return true for the stored configuration")

	confID, err = db.GetConfigurationID(ctx, colliding.ID, colliding.Type, colliding.URL)
	require.NoError(t, err)
	assert.Empty(t, confID, "a configuration that shares a row key with a stored one must not report its conf_id")

	confID, err = db.GetConfigurationID(ctx, first.ID, first.Type, first.URL)
	require.NoError(t, err)
	assert.Equal(t, first.UniqueID(), confID, "the stored configuration must still report its own conf_id")
	assert.NotEqual(t, first.UniqueID(), colliding.UniqueID(), "the two configurations must have distinct conf_ids")

	// Reporting no conf_id makes commitLocalIdentity treat the colliding configuration as not
	// stored and go on to insert it. That insert must not resolve the collision by overwriting:
	// a Put on the shared key would replace the stored record, dropping its Config and Raw and
	// leaving it unable to reload from the store.
	require.Error(t, db.AddConfiguration(ctx, colliding),
		"storing a configuration that shares a row key with a stored one must be refused, not overwrite it")

	c, err := db.GetConfiguration(ctx, first.ID, first.Type, first.URL)
	require.NoError(t, err)
	require.NotNil(t, c, "the stored configuration must survive the refused insert")
	assert.Equal(t, first, *c)

	all, err := db.ConfigurationsByID(ctx, first.ID, first.Type)
	require.NoError(t, err)
	assert.Equal(t, []storage.IdentityConfiguration{first}, all)
}

// TestIdentityStoreInvalidCompositeKeyReturnsError verifies StoreIdentityData, GetAuditInfo,
// and GetTokenInfo return an error instead of panicking when composite key creation fails.
func TestIdentityStoreInvalidCompositeKeyReturnsError(t *testing.T) {
	backend, err := NewInMemory()
	require.NoError(t, err)
	// A null byte in an attribute causes kvs.CreateCompositeKey to fail.
	badTMS := token.TMSID{Network: "net\x00bad", Channel: "ch", Namespace: "ns"}
	db := NewIdentityStore(backend, badTMS)
	ctx := t.Context()

	require.Error(t, db.StoreIdentityData(ctx, []byte("alice"), []byte("audit"), nil, nil))
	_, err = db.GetAuditInfo(ctx, []byte("alice"))
	require.Error(t, err)
	_, _, err = db.GetTokenInfo(ctx, []byte("alice"))
	require.Error(t, err)
}

type countingKVS struct {
	KVS
	gets atomic.Int64
}

func (c *countingKVS) Get(ctx context.Context, id string, state any) error {
	c.gets.Add(1)

	return c.KVS.Get(ctx, id, state)
}

// TestIdentityStoreSignerInfoCache verifies that IdentityStore caches confirmed signer-info
// existence to avoid repeat KVS reads on warm entries, does not cache negative lookups, and
// preserves deduplication and first-occurrence ordering in GetExistingSignerInfo.
func TestIdentityStoreSignerInfoCache(t *testing.T) {
	backend, err := NewInMemory()
	require.NoError(t, err)
	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "signer-cache-" + uniqueSuffix()}
	counted := &countingKVS{KVS: backend}
	db := NewIdentityStore(counted, tmsID)
	ctx := t.Context()

	alice := tdriver.Identity("alice-signer")
	bob := tdriver.Identity("bob-signer")
	carol := tdriver.Identity("carol-missing")

	// Missing identity must not be negatively cached.
	exists, err := db.SignerInfoExists(ctx, alice)
	require.NoError(t, err)
	assert.False(t, exists)
	assert.Equal(t, int64(1), counted.gets.Load())

	// StoreSignerInfo warms the cache for alice.
	require.NoError(t, db.StoreSignerInfo(ctx, alice, []byte("alice-info")))
	getsAfterStore := counted.gets.Load()

	// Warm SignerInfoExists and GetExistingSignerInfo must not hit KVS.
	exists, err = db.SignerInfoExists(ctx, alice)
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, getsAfterStore, counted.gets.Load())

	existing, err := db.GetExistingSignerInfo(ctx, alice, alice)
	require.NoError(t, err)
	assert.Equal(t, []string{alice.UniqueID()}, existing)
	assert.Equal(t, getsAfterStore, counted.gets.Load())

	// Store bob via a separate IdentityStore instance (simulating cold cache / pre-existing entry).
	otherDB := NewIdentityStore(backend, tmsID)
	require.NoError(t, otherDB.StoreSignerInfo(ctx, bob, []byte("bob-info")))

	// Interleaved hit (alice), miss-then-found (bob), duplicate (alice), and absent (carol):
	// order of first occurrence must be preserved, and only bob and carol should touch KVS.
	existing, err = db.GetExistingSignerInfo(ctx, alice, bob, alice, carol, bob)
	require.NoError(t, err)
	assert.Equal(t, []string{alice.UniqueID(), bob.UniqueID()}, existing)
	assert.Equal(t, getsAfterStore+2, counted.gets.Load())

	// Subsequent lookup for bob is now warm and hits 0 KVS reads.
	getsBeforeBob := counted.gets.Load()
	exists, err = db.SignerInfoExists(ctx, bob)
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, getsBeforeBob, counted.gets.Load())

	// Carol was not negatively cached: once stored via another instance, db sees it immediately.
	require.NoError(t, otherDB.StoreSignerInfo(ctx, carol, []byte("carol-info")))
	exists, err = db.SignerInfoExists(ctx, carol)
	require.NoError(t, err)
	assert.True(t, exists)

	// Concurrent reads and writes remain race-free.
	expectedAll := []string{alice.UniqueID(), bob.UniqueID(), carol.UniqueID()}
	const workers = 8
	const iters = 20
	errCh := make(chan error, workers*iters*2)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range iters {
				got, err := db.GetExistingSignerInfo(ctx, alice, bob, carol)
				if err != nil {
					errCh <- err
				} else {
					assert.Equal(t, expectedAll, got)
				}
				if err := db.StoreSignerInfo(ctx, alice, []byte("alice-info")); err != nil {
					errCh <- err
				}
			}
		})
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
}
