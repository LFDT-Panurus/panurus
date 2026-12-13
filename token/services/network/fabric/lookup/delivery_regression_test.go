/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	cdriver "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/events"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type stubListenerEntry struct{ ns cdriver.Namespace }

func (s *stubListenerEntry) Namespace() cdriver.Namespace                    { return s.ns }
func (s *stubListenerEntry) OnStatus(context.Context, KeyInfo)               {}
func (s *stubListenerEntry) OnError(context.Context, string, error)          {}
func (s *stubListenerEntry) Equals(other events.ListenerEntry[KeyInfo]) bool { return s == other }

func TestGroupKeysByNamespace_PreservesAllNamespaces(t *testing.T) {
	t.Parallel()
	evicted := map[cdriver.PKey][]events.ListenerEntry[KeyInfo]{
		"setupKey": {
			&stubListenerEntry{ns: "ns1"},
			&stubListenerEntry{ns: "ns2"},
			&stubListenerEntry{ns: "ns1"}, // duplicate should be deduplicated
		},
	}

	got := groupKeysByNamespace(evicted)
	assert.Equal(t, []cdriver.PKey{"setupKey"}, got["ns1"])
	assert.Equal(t, []cdriver.PKey{"setupKey"}, got["ns2"])
}

func TestEndorserTxInfoMapper_MapTxDataSkipsInvalidTxAndChecksMetadata(t *testing.T) {
	t.Parallel()
	mapper := &endorserTxInfoMapper{network: "net", prefixes: []string{"\x00se\x00"}}

	// Build a minimal valid-proto ENDORSER_TRANSACTION envelope
	chdr, err := proto.Marshal(&common.ChannelHeader{
		Type: int32(common.HeaderType_ENDORSER_TRANSACTION),
		TxId: "tx1",
	})
	require.NoError(t, err)
	txBytes, err := proto.Marshal(&peer.Transaction{
		Actions: []*peer.TransactionAction{},
	})
	require.NoError(t, err)
	payl, err := proto.Marshal(&common.Payload{
		Header: &common.Header{ChannelHeader: chdr},
		Data:   txBytes,
	})
	require.NoError(t, err)
	env, err := proto.Marshal(&common.Envelope{Payload: payl})
	require.NoError(t, err)

	// nil block metadata must return error instead of panicking
	_, err = mapper.MapTxData(context.Background(), env, nil, 1, 0)
	require.Error(t, err)

	// Block metadata with exactly 2 entries (missing TRANSACTIONS_FILTER index 2) must error
	_, err = mapper.MapTxData(context.Background(), env, &common.BlockMetadata{
		Metadata: [][]byte{{}, {}},
	}, 1, 0)
	require.Error(t, err)

	// Invalid transaction in txFilter must be skipped (nil, nil)
	meta := &common.BlockMetadata{
		Metadata: make([][]byte, common.BlockMetadataIndex_TRANSACTIONS_FILTER+1),
	}
	meta.Metadata[common.BlockMetadataIndex_TRANSACTIONS_FILTER] = []byte{byte(peer.TxValidationCode_MVCC_READ_CONFLICT)}
	res, err := mapper.MapTxData(context.Background(), env, meta, 1, 0)
	require.NoError(t, err)
	assert.Nil(t, res)
}

type stubDriverRWSet struct {
	fdriver.RWSet
	writes map[cdriver.Namespace][]struct {
		k string
		v []byte
	}
}

func (s *stubDriverRWSet) Namespaces() []string {
	out := make([]string, 0, len(s.writes))
	for ns := range s.writes {
		out = append(out, ns)
	}

	return out
}

func (s *stubDriverRWSet) NumWrites(ns string) int {
	return len(s.writes[ns])
}

func (s *stubDriverRWSet) GetWriteAt(ns string, i int) (string, []byte, error) {
	w := s.writes[ns][i]

	return w.k, w.v, nil
}

func (s *stubDriverRWSet) Done() {}

type multiNSQuerier struct {
	vals map[cdriver.Namespace][][]byte
	errs map[cdriver.Namespace]error
}

func (m *multiNSQuerier) QueryStates(ns cdriver.Namespace, _ []byte) ([]byte, error) {
	if err := m.errs[ns]; err != nil {
		return nil, err
	}

	return json.Marshal(m.vals[ns])
}

type recordingScanner struct {
	called bool
}

func (r *recordingScanner) ScanFromBlock(_ context.Context, _ uint64, _ fabric.DeliveryCallback) error {
	r.called = true

	return nil
}

func TestCollectKeysFromTx_MultiNamespaceSharedKeyTrackedIndependently(t *testing.T) {
	t.Parallel()

	remainingByNS := map[cdriver.Namespace]collections.Set[cdriver.PKey]{
		"ns1": collections.NewSet("setupKey"),
		"ns2": collections.NewSet("setupKey"),
	}

	// Block 1 writes setupKey only in ns1
	rws1 := fabric.NewRWSet(&stubDriverRWSet{
		writes: map[cdriver.Namespace][]struct {
			k string
			v []byte
		}{
			"ns1": {{k: "setupKey", v: []byte("pp-ns1")}},
		},
	})
	infos1, err := collectKeysFromTx(context.Background(), rws1, "tx1", remainingByNS)
	require.NoError(t, err)
	require.Len(t, infos1, 1)
	assert.Equal(t, KeyInfo{Namespace: "ns1", Key: "setupKey", Value: []byte("pp-ns1")}, infos1[0])
	// ns2 must still remain in remainingByNS so the scan does NOT stop early
	assert.Len(t, remainingByNS, 1)
	assert.True(t, remainingByNS["ns2"].Contains("setupKey"))

	// Block 2 writes setupKey in ns2
	rws2 := fabric.NewRWSet(&stubDriverRWSet{
		writes: map[cdriver.Namespace][]struct {
			k string
			v []byte
		}{
			"ns2": {{k: "setupKey", v: []byte("pp-ns2")}},
		},
	})
	infos2, err := collectKeysFromTx(context.Background(), rws2, "tx2", remainingByNS)
	require.NoError(t, err)
	require.Len(t, infos2, 1)
	assert.Equal(t, KeyInfo{Namespace: "ns2", Key: "setupKey", Value: []byte("pp-ns2")}, infos2[0])
	assert.Empty(t, remainingByNS)
}

func TestQueryByID_MultiNamespaceSharedKeyFallsBackForFailingNamespace(t *testing.T) {
	t.Parallel()

	scanner := &recordingScanner{}
	q := &DeliveryScanQueryByID{
		Delivery: scanner,
		Querier: &multiNSQuerier{
			vals: map[cdriver.Namespace][][]byte{
				"ns1": {[]byte("pp-ns1")},
			},
			errs: map[cdriver.Namespace]error{
				"ns2": errors.New("peer unavailable"),
			},
		},
	}

	evicted := map[cdriver.PKey][]events.ListenerEntry[KeyInfo]{
		"setupKey": {
			&stubListenerEntry{ns: "ns1"},
			&stubListenerEntry{ns: "ns2"},
		},
	}

	ch, err := q.QueryByID(context.Background(), 10, evicted)
	require.NoError(t, err)
	var got []KeyInfo
	for batch := range ch {
		got = append(got, batch...)
	}
	assert.Equal(t, []KeyInfo{{Namespace: "ns1", Key: "setupKey", Value: []byte("pp-ns1")}}, got)
	assert.True(t, scanner.called, "block scan must run for ns2 even though ns1 already resolved setupKey")
}

func FuzzMapTxDataNoPanic(f *testing.F) {
	mapper := &endorserTxInfoMapper{network: "net", prefixes: []string{"\x00se\x00"}}

	chdr, _ := proto.Marshal(&common.ChannelHeader{
		Type: int32(common.HeaderType_ENDORSER_TRANSACTION),
		TxId: "tx1",
	})
	txBytes, _ := proto.Marshal(&peer.Transaction{})
	payl, _ := proto.Marshal(&common.Payload{
		Header: &common.Header{ChannelHeader: chdr},
		Data:   txBytes,
	})
	env, _ := proto.Marshal(&common.Envelope{Payload: payl})

	f.Add(env, []byte{byte(peer.TxValidationCode_VALID)}, uint64(0))
	f.Add(env, []byte{byte(peer.TxValidationCode_MVCC_READ_CONFLICT)}, uint64(0))
	f.Add(env, []byte{}, uint64(0))
	f.Add([]byte{}, []byte{}, uint64(0))
	f.Add([]byte{0xff, 0x00, 0x01}, []byte{0x00}, uint64(5))

	f.Fuzz(func(_ *testing.T, tx []byte, txFilter []byte, txNum uint64) {
		meta := &common.BlockMetadata{
			Metadata: [][]byte{{}, {}, txFilter},
		}
		_, _ = mapper.MapTxData(context.Background(), tx, meta, 1, txNum)
		_, _ = mapper.MapTxData(context.Background(), tx, nil, 1, txNum)
	})
}
