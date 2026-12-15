/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	events "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/delivery"
	sdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

// gatedMapper holds the mapping of block gated until release is closed.
type gatedMapper struct {
	*endorserTxInfoMapper
	gated   uint64
	release chan struct{}
}

func (g *gatedMapper) MapTxData(ctx context.Context, tx []byte, md *common.BlockMetadata, blockNum fdriver.BlockNum, txNum fdriver.TxNum) (map[sdriver.Namespace]KeyInfo, error) {
	if blockNum == g.gated {
		<-g.release
	}

	return g.endorserTxInfoMapper.MapTxData(ctx, tx, md, blockNum, txNum)
}

// releasingRecorder records the values it receives and closes release on the first one.
type releasingRecorder struct {
	valueRecorder
	once    sync.Once
	release chan struct{}
}

func (r *releasingRecorder) OnStatus(ctx context.Context, key sdriver.PKey, value []byte) {
	r.valueRecorder.OnStatus(ctx, key, value)
	r.once.Do(func() { close(r.release) })
}

// GHSA-5v9q-94r4-qm8h: FSC processes blocks in parallel, so block N+1 can reach the listeners
// before block N. The setup listener must still end on the value of the newest block.
func TestPermanentListenerFollowsLedgerOrder(t *testing.T) {
	m, setupKey := newSetupMapper(t)
	prefix, err := (&keys.Translator{}).TransferActionMetadataKeyPrefix()
	require.NoError(t, err)
	markerKey := prefix + "marker"
	release := make(chan struct{})
	delivery := &scriptedDelivery{
		start: make(chan struct{}),
		done:  make(chan struct{}),
		blocks: []*common.Block{
			// tx 1 of block 5 writes a marker: FSC dispatches the transactions of a block in order,
			// so the marker reaches its listener after the setup value of tx 0 was dispatched.
			block(5, [][]byte{
				unendorsedEnvelope(t, "txA", "tns", setupKey, []byte("A")),
				unendorsedEnvelope(t, "txM", "tns", markerKey, []byte("M")),
			}, peer.TxValidationCode_VALID, peer.TxValidationCode_VALID),
			block(6, [][]byte{unendorsedEnvelope(t, "txB", "tns", setupKey, []byte("B"))}, peer.TxValidationCode_VALID),
		},
	}
	lm, err := events.NewListenerManager[KeyInfo](
		t.Context(),
		logging.MustGetLogger(),
		events.ListenerManagerConfig{MapperParallelism: 1, BlockProcessParallelism: 2},
		delivery,
		&DeliveryScanQueryByID{},
		noop.NewTracerProvider().Tracer("test"),
		&gatedMapper{endorserTxInfoMapper: m, gated: 5, release: release},
	)
	require.NoError(t, err)
	rec := &releasingRecorder{release: release}
	llm := &deliveryBasedLLM{lm}
	require.NoError(t, llm.AddPermanentLookupListener("tns", setupKey, rec))
	marker := &releasingRecorder{release: make(chan struct{})}
	require.NoError(t, llm.AddPermanentLookupListener("tns", markerKey, marker))
	close(delivery.start)
	<-delivery.done

	// Block 5 is mapped only after block 6 reached the listener. Its marker shows that its setup
	// value was dispatched too.
	select {
	case <-marker.release:
	case <-time.After(10 * time.Second):
		t.Fatal("block 5 was never dispatched")
	}
	require.Equal(t, []string{"B"}, rec.get(), "an older block must not reach the listener after a newer one")
}

func at(block, tx uint64, value string) KeyInfo {
	return KeyInfo{Namespace: "tns", Key: "k", Value: []byte(value), position: &ledgerPosition{block: block, tx: tx}}
}

// A permanent entry forwards a value only if it is newer in ledger order than the last one.
func TestOrderedListenerEntry(t *testing.T) {
	ctx := context.Background()
	rec := &valueRecorder{}
	e := &listenerEntry{namespace: "tns", listener: rec, ordered: true}

	e.OnStatus(ctx, at(5, 1, "first"))
	e.OnStatus(ctx, at(5, 1, "same position"))
	e.OnStatus(ctx, at(5, 0, "older tx"))
	e.OnStatus(ctx, at(4, 9, "older block"))
	e.OnStatus(ctx, at(5, 2, "newer tx"))
	e.OnStatus(ctx, at(6, 0, "newer block"))
	e.OnStatus(ctx, KeyInfo{Namespace: "tns", Key: "k", Value: []byte("no position")})
	e.OnStatus(ctx, KeyInfo{Namespace: "other", Key: "k", Value: []byte("other namespace"), position: &ledgerPosition{block: 9}})
	e.OnStatus(ctx, at(5, 3, "older than the last"))

	require.Equal(t, []string{"first", "newer tx", "newer block", "no position"}, rec.get())
}

// An entry that is not permanent forwards in arrival order, as before.
func TestUnorderedListenerEntry(t *testing.T) {
	rec := &valueRecorder{}
	e := &listenerEntry{namespace: "tns", listener: rec}

	e.OnStatus(context.Background(), at(6, 0, "B"))
	e.OnStatus(context.Background(), at(5, 0, "A"))

	require.Equal(t, []string{"B", "A"}, rec.get())
}

// MapTxData tags every value with the position of its transaction.
func TestMapTxDataSetsThePosition(t *testing.T) {
	m, setupKey := newSetupMapper(t)
	env := unendorsedEnvelope(t, "tx1", "tns", setupKey, []byte("pp"))
	md := &common.BlockMetadata{Metadata: [][]byte{{}, {}, {byte(peer.TxValidationCode_VALID), byte(peer.TxValidationCode_VALID)}}}

	infos, err := m.MapTxData(context.Background(), env, md, 7, 1)
	require.NoError(t, err)
	require.Len(t, infos, 1)
	for _, info := range infos {
		require.Equal(t, &ledgerPosition{block: 7, tx: 1}, info.position)
	}
}
