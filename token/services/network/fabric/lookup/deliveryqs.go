/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"encoding/json"
	"slices"

	netdriver "github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/blockscan"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/config"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc"
	slices2 "github.com/LFDT-Panurus/panurus/token/services/utils/slices"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/committer"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/events"
)

const (
	QueryStates = tcc.QueryStates
	// NumberPastBlocks is how far back the fallback block scan rewinds from the last known block.
	NumberPastBlocks = blockscan.NumberPastBlocks
	// FirstBlock is the earliest block the fallback scan may start from.
	FirstBlock = blockscan.FirstBlock
)

// stateQuerier is the subset of the Fabric channel used to ask the token chaincode for the
// current value of a set of state keys in a single namespace.
type stateQuerier interface {
	QueryStates(ns driver.Namespace, arg []byte) ([]byte, error)
}

// rwsetInspector is the subset of the Fabric vault used to read the writes of a scanned
// transaction.
type rwsetInspector interface {
	InspectRWSet(ctx context.Context, rwset []byte, namespaces ...driver.Namespace) (*fabric.RWSet, error)
}

// blockScanner is the subset of the Fabric delivery service used to scan blocks.
type blockScanner interface {
	ScanFromBlock(ctx context.Context, block uint64, callback fabric.DeliveryCallback) error
}

// ChannelStateQuerier queries the token chaincode of a namespace over a Fabric channel.
type ChannelStateQuerier struct {
	channel *fabric.Channel
	// network is what the selection is keyed by and the channel does not carry.
	network           string
	selectionProvider config.EndorserSelectionProvider
}

// NewChannelStateQuerier returns a querier for the token chaincode on channel. Its fields
// are unexported so network cannot be omitted, which would disable the selection.
func NewChannelStateQuerier(network string, channel *fabric.Channel, selectionProvider config.EndorserSelectionProvider) *ChannelStateQuerier {
	return &ChannelStateQuerier{channel: channel, network: network, selectionProvider: selectionProvider}
}

// QueryStates invokes QueryStates on the token chaincode deployed under ns.
func (c *ChannelStateQuerier) QueryStates(ns driver.Namespace, arg []byte) ([]byte, error) {
	selection, err := config.SelectionFor(c.selectionProvider, c.network, c.channel.Name(), ns)
	if err != nil {
		return nil, err
	}

	return config.RestrictedQuery(
		c.channel.Chaincode(ns).Query(QueryStates, arg), selection,
		(*fabric.ChaincodeQuery).Query,
		"query states in ["+c.network+":"+c.channel.Name()+":"+ns+"]",
		"failed to query states of ["+ns+"]")
}

type DeliveryScanQueryByID struct {
	Delivery blockScanner
	Querier  stateQuerier
	Vault    rwsetInspector
}

func (q *DeliveryScanQueryByID) QueryByID(ctx context.Context, startingBlock driver.BlockNum, evicted map[driver.PKey][]events.ListenerEntry[KeyInfo]) (<-chan []KeyInfo, error) {
	// we are abusing TxID to carry the name of the keys we are looking for.
	// Keys are supposed to be unique
	keys := collections.Keys(evicted) // These are the state keys we are looking for
	ch := make(chan []KeyInfo, len(keys))

	go q.queryByID(ctx, keys, ch, startingBlock, evicted)

	return ch, nil
}

func (q *DeliveryScanQueryByID) queryByID(ctx context.Context, keys []driver.PKey, ch chan []KeyInfo, lastBlock uint64, evicted map[driver.PKey][]events.ListenerEntry[KeyInfo]) {
	defer close(ch)

	keySet := collections.NewSet(keys...)

	// group keys by namespace
	keysByNS := groupKeysByNamespace(evicted)

	// for each namespace, have a call to the token chaincode
	startDelivery := false
	for ns, keys := range keysByNS {
		found, notFound, ok := q.queryNamespace(ctx, ns, keys, keySet)
		if !ok {
			// A failure concerns this namespace only. Leave its keys in keysByNS and keySet and
			// fall back to the block scan, rather than returning and dropping every other namespace
			// in the batch along with it (see #1990, and #1426 for the same fix on the finality path).
			startDelivery = true

			continue
		}
		if len(notFound) == 0 {
			delete(keysByNS, ns)
		} else {
			startDelivery = true
			keysByNS[ns] = notFound
		}
		ch <- found
	}

	if !startDelivery {
		return
	}

	q.scanForKeys(ctx, lastBlock, keysByNS, keySet, ch)
}

// groupKeysByNamespace groups the evicted keys by the namespace of their listeners.
func groupKeysByNamespace(evicted map[driver.PKey][]events.ListenerEntry[KeyInfo]) map[driver.Namespace][]driver.PKey {
	keysByNS := map[driver.Namespace][]driver.PKey{}
	for k, v := range evicted {
		ns := slices2.GetAny(v).Namespace()
		_, ok := keysByNS[ns]
		if !ok {
			keysByNS[ns] = []driver.PKey{}
		}
		keysByNS[ns] = append(keysByNS[ns], k)
	}

	return keysByNS
}

// queryNamespace asks the token chaincode deployed under ns for the current values of keys.
// Keys that have a value are returned in found and removed from keySet; keys that have none are
// returned in notFound. ok is false when the query as a whole failed, in which case the caller
// falls back to the block scan for all of this namespace's keys.
func (q *DeliveryScanQueryByID) queryNamespace(ctx context.Context, ns driver.Namespace, keys []driver.PKey, keySet collections.Set[driver.PKey]) (found []KeyInfo, notFound []driver.PKey, ok bool) {
	// A failure here only affects this namespace.
	arg, err := json.Marshal(keys)
	if err != nil {
		logger.Errorf("failed marshalling args for query by ids [%v]: [%s], falling back to block scan", keys, err)

		return nil, nil, false
	}

	logger.DebugfContext(ctx, "querying chaincode [%s] for the states of ids [%v]", ns, keys)
	res, err := q.Querier.QueryStates(ns, arg)
	if err != nil {
		logger.Errorf("failed querying by ids [%v]: [%s], falling back to block scan", keys, err)

		return nil, nil, false
	}
	values := make([][]byte, 0, len(keys))
	err = json.Unmarshal(res, &values)
	if err != nil {
		logger.Errorf("failed unmarshalling results for query by ids [%v]: [%s], falling back to block scan", keys, err)

		return nil, nil, false
	}
	if len(values) != len(keys) {
		logger.Errorf("peer returned %d values for %d keys in ns [%s]; falling back to block scan",
			len(values), len(keys), ns)

		return nil, nil, false // treat as a per-namespace failure (=> fall back to the slow block scan)
	}
	found = make([]KeyInfo, 0, len(values))
	for i, value := range values {
		if len(value) == 0 {
			notFound = append(notFound, keys[i])

			continue
		}
		found = append(found, KeyInfo{
			Namespace: ns,
			Key:       keys[i],
			Value:     value,
		})
		keySet.Remove(keys[i])
	}

	return found, notFound, true
}

// scanForKeys scans the blocks starting shortly before lastBlock for writes to the keys still
// left in keysByNS, sending the matches of each transaction to ch, until every key in keySet has
// been found.
func (q *DeliveryScanQueryByID) scanForKeys(ctx context.Context, lastBlock uint64, keysByNS map[driver.Namespace][]driver.PKey, keySet collections.Set[driver.PKey], ch chan []KeyInfo) {
	startingBlock := blockscan.StartingBlock(lastBlock)
	logger.DebugfContext(ctx, "start scanning blocks starting from [%d], looking for remaining keys [%s]", startingBlock, keySet)

	// start delivery for the future
	v := q.Vault
	err := q.Delivery.ScanFromBlock(
		ctx,
		startingBlock,
		func(tx *fabric.ProcessedTransaction) (bool, error) {
			return scanTx(ctx, v, tx, keysByNS, keySet, ch)
		},
	)
	if err != nil {
		logger.Errorf("failed scanning blocks [%s], started from [%d]", err, startingBlock)

		return
	}
	logger.DebugfContext(ctx, "finished scanning blocks starting from [%d]", startingBlock)
}

// scannedTx is the subset of a Fabric processed transaction that scanTx reads.
type scannedTx interface {
	TxID() string
	Results() []byte
	ValidationCode() int32
}

// scanTx sends the writes of tx to the keys still left in keySet to ch and reports whether
// every key has been found. The scan also delivers the transactions Fabric found invalid:
// their writes never became state, so they are skipped.
func scanTx(ctx context.Context, v rwsetInspector, tx scannedTx, keysByNS map[driver.Namespace][]driver.PKey, keySet collections.Set[driver.PKey], ch chan<- []KeyInfo) (bool, error) {
	if status, _ := committer.MapValidationCode(tx.ValidationCode()); status != netdriver.Valid {
		logger.DebugfContext(ctx, "scanning [%s]: transaction is not valid, skipping", tx.TxID())

		return false, nil
	}
	rws, err := v.InspectRWSet(ctx, tx.Results())
	if err != nil {
		return false, err
	}

	txInfos, err := collectKeysFromTx(ctx, rws, tx.TxID(), keysByNS, keySet)
	if err != nil {
		return false, err
	}
	if len(txInfos) != 0 {
		ch <- txInfos
	}

	return keySet.Length() == 0, nil
}

// collectKeysFromTx returns the writes of a scanned transaction to any of the keys still being
// looked for in keysByNS, removing each key it finds from keySet.
func collectKeysFromTx(ctx context.Context, rws *fabric.RWSet, txID driver.TxID, keysByNS map[driver.Namespace][]driver.PKey, keySet collections.Set[driver.PKey]) ([]KeyInfo, error) {
	var txInfos []KeyInfo
	for namespace, keys := range keysByNS {
		if !slices.Contains(rws.Namespaces(), namespace) {
			logger.DebugfContext(ctx, "scanning [%s] does not contain namespace [%s]", txID, namespace)

			continue
		}

		//nolint:intrange
		for i := 0; i < rws.NumWrites(namespace); i++ {
			k, v, err := rws.GetWriteAt(namespace, i)
			if err != nil {
				logger.DebugfContext(ctx, "scanning [%s]: failed to get key [%s]", txID, err)

				return nil, err
			}
			if slices.Contains(keys, k) {
				logger.DebugfContext(ctx, "scanning [%s]: found key [%s]", txID, k)
				txInfos = append(txInfos, KeyInfo{
					Namespace: namespace,
					Key:       k,
					Value:     v,
				})
				logger.DebugfContext(ctx, "removing [%s] from searching list, remaining keys [%d]", k, keySet.Length())
				keySet.Remove(k)
			}
		}
	}

	return txInfos, nil
}
