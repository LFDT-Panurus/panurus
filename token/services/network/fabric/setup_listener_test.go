/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	token2 "github.com/LFDT-Panurus/panurus/token"
	drivermock "github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	"github.com/LFDT-Panurus/panurus/token/services/tokens"
	"github.com/LFDT-Panurus/panurus/token/services/tokens/mock"
	"github.com/stretchr/testify/require"
)

// GHSA-5v9q-94r4-qm8h: the setup listener stores public parameters only after the TMS accepted them.
func TestSetupListenerStoresOnlyAfterSuccessfulUpdate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		updateErr error
		stored    int
	}{
		{name: "update fails", updateErr: errors.New("driver rejected the public parameters"), stored: 0},
		{name: "update succeeds", updateErr: nil, stored: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmsID := token2.TMSID{Network: "n", Channel: "c", Namespace: "ns"}
			tmsProvider := &drivermock.TokenManagerServiceProvider{}
			tmsProvider.UpdateReturns(tc.updateErr)
			msp := token2.NewManagementServiceProvider(nil, tmsProvider, nil, nil, nil, nil)

			store := &mock.FakeTokenStore{}
			storage, err := tokens.NewDBStorage(&mock.FakePublisher{}, &tokendb.StoreService{TokenStore: store}, tmsID)
			require.NoError(t, err)
			svc := tokens.NewService(tmsID, nil, nil, storage, nil)

			l := &setupListener{
				GetTMSProvider: func() *token2.ManagementServiceProvider { return msp },
				GetTokens:      func() (*tokens.Service, error) { return svc, nil },
				TMSID:          tmsID,
			}
			l.OnStatus(context.Background(), "setup", []byte("pp"))

			require.Equal(t, 1, tmsProvider.UpdateCallCount())
			require.Equal(t, tc.stored, store.StorePublicParamsCallCount())
		})
	}
}

type fakeLedger struct {
	driver.Ledger
	results [][][]byte // one GetStates result per call; the last one repeats
	errs    []error
	calls   int
}

func (f *fakeLedger) GetStates(_ context.Context, _ string, _ ...string) ([][]byte, error) {
	i := min(f.calls, len(f.results)-1)
	f.calls++
	var err error
	if f.errs != nil {
		err = f.errs[min(i, len(f.errs)-1)]
	}

	return f.results[i], err
}

type recordingListener struct{ values [][]byte }

func (r *recordingListener) OnStatus(_ context.Context, _ string, v []byte) {
	r.values = append(r.values, v)
}
func (r *recordingListener) OnError(context.Context, string, error) {}

func hashOf(b []byte) []byte {
	d := sha256.Sum256(b)

	return d[:]
}

// GHSA-5v9q-94r4-qm8h: only a value matching the committed setup hash is adopted.
func TestCommittedSetupListener(t *testing.T) {
	genuine, hostile := []byte("genuine"), []byte("hostile")

	for _, tc := range []struct {
		name    string
		ledger  *fakeLedger
		value   []byte
		forward bool
		calls   int
	}{
		{name: "matching hash is forwarded", ledger: &fakeLedger{results: [][][]byte{{hashOf(genuine)}}}, value: genuine, forward: true, calls: 1},
		{name: "mismatching hash is dropped", ledger: &fakeLedger{results: [][][]byte{{hashOf(genuine)}}}, value: hostile, calls: 3},
		{name: "absent hash is dropped", ledger: &fakeLedger{results: [][][]byte{{nil}}}, value: hostile, calls: 3},
		{name: "empty answer is dropped", ledger: &fakeLedger{results: [][][]byte{{}}}, value: hostile, calls: 3},
		{name: "read error is dropped", ledger: &fakeLedger{results: [][][]byte{nil}, errs: []error{errors.New("peer down")}}, value: genuine, calls: 3},
		{name: "lagging peer is waited for", ledger: &fakeLedger{results: [][][]byte{{hashOf([]byte("old"))}, {hashOf(genuine)}}}, value: genuine, forward: true, calls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &recordingListener{}
			l := newCommittedSetupListener(inner, tc.ledger, "ns", "seh")
			l.attempts, l.delay = 3, time.Millisecond

			l.OnStatus(context.Background(), "se", tc.value)
			l.wg.Wait()

			if tc.forward {
				require.Equal(t, [][]byte{tc.value}, inner.values)
			} else {
				require.Empty(t, inner.values)
			}
			require.Equal(t, tc.calls, tc.ledger.calls)
		})
	}
}

type blockingLedger struct {
	driver.Ledger
	release chan struct{}
	hash    []byte
}

func (b *blockingLedger) GetStates(context.Context, string, ...string) ([][]byte, error) {
	<-b.release

	return [][]byte{b.hash}, nil
}

// The verification waits for peers; it must not block the delivery goroutine that calls OnStatus.
func TestCommittedSetupListenerDoesNotBlockDelivery(t *testing.T) {
	inner := &recordingListener{}
	ledger := &blockingLedger{release: make(chan struct{}), hash: hashOf([]byte("pp"))}
	l := newCommittedSetupListener(inner, ledger, "ns", "seh")

	returned := make(chan struct{})
	go func() {
		l.OnStatus(context.Background(), "se", []byte("pp"))
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("OnStatus blocked on the ledger read")
	}
	require.Empty(t, inner.values, "not forwarded before the hash is confirmed")

	close(ledger.release)
	l.wg.Wait()
	require.Equal(t, [][]byte{[]byte("pp")}, inner.values)
}
