/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package qe_test

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/qe"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecutorProvider_NoMultiNetworkCacheCollision(t *testing.T) {
	t.Parallel()
	qsp := &QueryServiceProvider{}
	provider := qe.NewExecutorProvider(qsp)

	e1, err := provider.GetExecutor("net1", "shared-ch")
	require.NoError(t, err)
	e2, err := provider.GetExecutor("net2", "shared-ch")
	require.NoError(t, err)
	assert.NotSame(t, e1, e2)

	e3, err := provider.GetExecutor("ab", "c")
	require.NoError(t, err)
	e4, err := provider.GetExecutor("a", "bc")
	require.NoError(t, err)
	assert.NotSame(t, e3, e4)
}

func TestExecutor_PropagatesCallerContext(t *testing.T) {
	t.Parallel()

	type ctxKey struct{}
	callerCtx := context.WithValue(context.Background(), ctxKey{}, "trace-val")

	var seen []context.Context
	qs := &QueryService{}
	qs.GetStatesStub = func(ctx context.Context, _ map[driver.Namespace][]driver.PKey) (map[driver.Namespace]map[driver.PKey]driver.VaultValue, error) {
		seen = append(seen, ctx)

		return map[driver.Namespace]map[driver.PKey]driver.VaultValue{}, nil
	}
	qsp := &QueryServiceProvider{}
	qsp.GetReturns(qs, nil)

	exec := qe.NewExecutor("net1", "ch1", qsp)

	_, err := exec.QueryTokens(callerCtx, "ns", []*token.ID{{TxId: "tx1", Index: 0}})
	require.NoError(t, err)

	_, err = exec.QuerySpentTokens(callerCtx, "ns", []*token.ID{{TxId: "tx1", Index: 0}}, nil)
	require.NoError(t, err)

	_, err = exec.QueryStates(callerCtx, "ns", []string{"k1"})
	require.NoError(t, err)

	require.Len(t, seen, 3)
	for i, got := range seen {
		assert.Equal(t, "trace-val", got.Value(ctxKey{}), "call %d did not propagate caller context", i)
	}
}

func TestExecutor_QueryTokensPreservesPositionalAlignmentWithNilIDs(t *testing.T) {
	t.Parallel()

	qs := &QueryService{}
	qs.GetStatesStub = func(_ context.Context, query map[driver.Namespace][]driver.PKey) (map[driver.Namespace]map[driver.PKey]driver.VaultValue, error) {
		out := make(map[driver.Namespace]map[driver.PKey]driver.VaultValue, len(query))
		for ns, ks := range query {
			out[ns] = make(map[driver.PKey]driver.VaultValue, len(ks))
			for _, k := range ks {
				out[ns][k] = driver.VaultValue{Raw: []byte("tok:" + k)}
			}
		}

		return out, nil
	}
	qsp := &QueryServiceProvider{}
	qsp.GetReturns(qs, nil)

	exec := qe.NewExecutor("net1", "ch1", qsp)
	ids := []*token.ID{nil, {TxId: "tx1", Index: 1}, nil}
	got, err := exec.QueryTokens(context.Background(), "ns", ids)
	require.NoError(t, err)
	require.Len(t, got, len(ids))
	assert.Nil(t, got[0])
	assert.NotEmpty(t, got[1])
	assert.Nil(t, got[2])

	allNil, err := exec.QueryTokens(context.Background(), "ns", []*token.ID{nil, nil})
	require.NoError(t, err)
	require.Len(t, allNil, 2)
	assert.Nil(t, allNil[0])
	assert.Nil(t, allNil[1])
}
