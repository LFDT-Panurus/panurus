/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric_test

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/qe"
	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/qe/mock"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/stretchr/testify/require"
)

// chaguarLedger is what the Chaguar ledger does for GetStates: it delegates to the query-state executor.
type chaguarLedger struct {
	driver.Ledger
	e *qe.Executor
}

func (l chaguarLedger) GetStates(ctx context.Context, ns string, keys ...string) ([][]byte, error) {
	data, err := l.e.QueryStates(ctx, ns, keys)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, len(data))
	copy(out, data)

	return out, nil
}

type recorder struct{ values [][]byte }

func (r *recorder) OnStatus(_ context.Context, _ string, v []byte) { r.values = append(r.values, v) }
func (r *recorder) OnError(context.Context, string, error)         {}

// GHSA-5v9q-94r4-qm8h: the committed-hash check works against the Chaguar query-state executor, with
// the setup key and the setup-hash key the Chaguar deployer writes (the raw value and its SHA-256).
func TestCommittedSetupListenerOnChaguarState(t *testing.T) {
	const ns = "tns"
	kt := &keys.Translator{}
	setupKey, err := kt.CreateSetupKey()
	require.NoError(t, err)
	hashKey, err := kt.CreateSetupHashKey()
	require.NoError(t, err)
	genuine := []byte("genuine public parameters")
	digest := sha256.Sum256(genuine)

	for _, tc := range []struct {
		name      string
		committed map[fdriver.PKey]fdriver.VaultValue
		value     []byte
		forwarded bool
	}{
		{name: "genuine value", committed: map[fdriver.PKey]fdriver.VaultValue{setupKey: {Raw: genuine}, hashKey: {Raw: digest[:]}}, value: genuine, forwarded: true},
		{name: "forged value", committed: map[fdriver.PKey]fdriver.VaultValue{setupKey: {Raw: genuine}, hashKey: {Raw: digest[:]}}, value: []byte("forged")},
		{name: "no committed hash", committed: map[fdriver.PKey]fdriver.VaultValue{setupKey: {Raw: genuine}}, value: genuine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			qsp := &mock.QueryServiceProvider{}
			qs := &mock.QueryService{}
			qsp.GetReturns(qs, nil)
			qs.GetStatesReturns(map[fdriver.Namespace]map[fdriver.PKey]fdriver.VaultValue{ns: tc.committed}, nil)

			inner := &recorder{}
			l, wait := fabric.NewCommittedSetupListenerForTest(inner, chaguarLedger{e: qe.NewExecutor("n", "c", qsp)}, ns, hashKey, 2, time.Millisecond)
			l.OnStatus(context.Background(), setupKey, tc.value)
			wait()

			if tc.forwarded {
				require.Equal(t, [][]byte{tc.value}, inner.values)
			} else {
				require.Empty(t, inner.values)
			}
		})
	}
}
