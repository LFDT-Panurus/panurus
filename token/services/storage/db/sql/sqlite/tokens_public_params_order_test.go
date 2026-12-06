/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// GHSA-5v9q-94r4-qm8h: PublicParams returns the newest stored row, and re-storing bytes that
// are already held makes them current, so storage follows the ledger.
func TestPublicParamsRestoreMakesCurrent(t *testing.T) {
	const name = "ppord"
	store, err := NewDriver(sqliteCfg(t.TempDir(), name)).NewToken("", name)
	require.NoError(t, err)
	ctx := t.Context()

	genuine, hostile := []byte("genuine-pp"), []byte("hostile-pp")
	require.NoError(t, store.StorePublicParams(ctx, genuine))
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, store.StorePublicParams(ctx, hostile))

	got, err := store.PublicParams(ctx)
	require.NoError(t, err)
	require.Equal(t, hostile, got, "newest stored row wins")

	// The genuine parameters come back from the ledger and are stored again.
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, store.StorePublicParams(ctx, genuine))

	got, err = store.PublicParams(ctx)
	require.NoError(t, err)
	require.Equal(t, genuine, got, "re-storing known bytes makes them current")

	hashes, err := store.PublicParamsHashes(ctx)
	require.NoError(t, err)
	require.Len(t, hashes, 2, "no row is added")
}
