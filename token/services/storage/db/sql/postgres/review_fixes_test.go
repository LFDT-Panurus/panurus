/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"context"
	"testing"
	"time"

	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/require"
)

func TestBuildCleanupExpiredQueryUsesSQLNowNotBoundParam(t *testing.T) {
	query, args := buildCleanupExpiredQuery("my_requests")
	require.Equal(t, "UPDATE my_requests SET recovery_claimed_by = $1, recovery_claim_expires_at = $2 WHERE recovery_claim_expires_at < NOW()", query)
	require.Equal(t, []any{nil, nil}, args)
}

func TestClaimCandidatesRejectsNilTokenID(t *testing.T) {
	store := &TokenLockStore{}
	_, err := store.claimCandidates(context.Background(), []*token.ID{{TxId: "tx1", Index: 0}, nil}, "consumer1", time.Now().UTC(), false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "must not be nil")
}

type skipPrefixConfig struct{}

func (skipPrefixConfig) IsSet(key string) bool {
	return key == common3.ConfigKeySkipPrefix
}

func (skipPrefixConfig) UnmarshalKey(key string, rawVal any) error {
	if key == common3.ConfigKeySkipPrefix {
		*rawVal.(*bool) = true
	}

	return nil
}

func TestPostgresDriverStoresSkipPrefixConfig(t *testing.T) {
	d := NewDriver(skipPrefixConfig{})
	require.True(t, d.storageConfig.SkipPrefix)

	namesWithSkip, err := common3.GetTableNamesWithConfig("myprefix", d.storageConfig, "net", "ch", "ns")
	require.NoError(t, err)
	namesWithoutSkip, err := common3.GetTableNamesWithConfig("myprefix", common3.StorageConfig{}, "net", "ch", "ns")
	require.NoError(t, err)

	require.NotContains(t, namesWithSkip.Tokens, "myprefix")
	require.Contains(t, namesWithoutSkip.Tokens, "myprefix")
}
