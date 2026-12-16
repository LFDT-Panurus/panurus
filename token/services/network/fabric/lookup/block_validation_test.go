/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	events "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/delivery"
	fscdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
)

// scriptedDelivery hands the scripted blocks to the block callback once start is closed, and
// records what the callback returned for each block.
type scriptedDelivery struct {
	start  chan struct{}
	blocks []*common.Block

	mu      sync.Mutex
	results []callbackResult
	done    chan struct{}
}

type callbackResult struct {
	stop bool
	err  error
}

func (d *scriptedDelivery) ScanBlock(ctx context.Context, callback fdriver.BlockCallback) error {
	defer close(d.done)
	<-d.start
	for _, b := range d.blocks {
		stop, err := callback(ctx, b)
		d.mu.Lock()
		d.results = append(d.results, callbackResult{stop: stop, err: err})
		d.mu.Unlock()
		// FSC's Delivery stops on a callback error or stop=true (delivery.go readBlocks).
		if stop || err != nil {
			return err
		}
	}

	return nil
}

type valueRecorder struct {
	mu     sync.Mutex
	values []string
}

func (r *valueRecorder) OnStatus(_ context.Context, _ fscdriver.PKey, value []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values = append(r.values, string(value))
}

func (r *valueRecorder) OnError(context.Context, fscdriver.PKey, error) {}

func (r *valueRecorder) get() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]string(nil), r.values...)
}

func block(num uint64, txs [][]byte, codes ...peer.TxValidationCode) *common.Block {
	filter := make([]byte, len(codes))
	for i, c := range codes {
		filter[i] = byte(c) //nolint:gosec // validation codes fit a byte
	}

	return &common.Block{
		Header:   &common.BlockHeader{Number: num},
		Data:     &common.BlockData{Data: txs},
		Metadata: &common.BlockMetadata{Metadata: [][]byte{{}, {}, filter}},
	}
}

// GHSA-5v9q-94r4-qm8h: an invalid transaction that does not parse must not cost the setup-key write
// of a VALID transaction in the same block, nor stop the delivery.
func TestUnparsableInvalidTxDoesNotDropTheBlock(t *testing.T) {
	m, setupKey := newSetupMapper(t)
	for _, parallelism := range []int{1, 10} {
		for name, junk := range junkTxs(t) {
			t.Run(name+"/parallelism "+strconv.Itoa(parallelism), func(t *testing.T) {
				delivery := &scriptedDelivery{
					start: make(chan struct{}),
					done:  make(chan struct{}),
					blocks: []*common.Block{
						block(1,
							[][]byte{junk, unendorsedEnvelope(t, "tx1", "tns", setupKey, []byte("pp1"))},
							peer.TxValidationCode_BAD_PAYLOAD, peer.TxValidationCode_VALID),
						block(2,
							[][]byte{unendorsedEnvelope(t, "tx2", "tns", setupKey, []byte("pp2"))},
							peer.TxValidationCode_VALID),
					},
				}
				lm, err := events.NewListenerManager[KeyInfo](
					t.Context(),
					logging.MustGetLogger(),
					events.ListenerManagerConfig{MapperParallelism: 1, BlockProcessParallelism: parallelism},
					delivery,
					&DeliveryScanQueryByID{},
					noop.NewTracerProvider().Tracer("test"),
					m,
				)
				require.NoError(t, err)
				rec := &valueRecorder{}
				require.NoError(t, lm.AddPermanentEventListener(setupKey, &listenerEntry{namespace: "tns", listener: rec}))
				close(delivery.start)
				<-delivery.done

				require.Eventually(t, func() bool { return len(rec.get()) == 2 }, 5*time.Second, 10*time.Millisecond,
					"parallelism %d: got %v", parallelism, rec.get())
				require.ElementsMatch(t, []string{"pp1", "pp2"}, rec.get())
				delivery.mu.Lock()
				defer delivery.mu.Unlock()
				require.Equal(t, []callbackResult{{}, {}}, delivery.results, "parallelism %d", parallelism)
			})
		}
	}
}
