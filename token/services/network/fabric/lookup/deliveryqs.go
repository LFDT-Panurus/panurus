/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/blockscan"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/config"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/committer"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/events"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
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
	QueryStates(ns driver2.Namespace, arg []byte) ([]byte, error)
}

// rwsetInspector is the subset of the Fabric vault used to read the writes of a scanned
// transaction.
type rwsetInspector interface {
	InspectRWSet(ctx context.Context, rwset []byte, namespaces ...driver2.Namespace) (*fabric.RWSet, error)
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
func (c *ChannelStateQuerier) QueryStates(ns driver2.Namespace, arg []byte) ([]byte, error) {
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

func (q *DeliveryScanQueryByID) QueryByID(ctx context.Context, startingBlock driver2.BlockNum, evicted map[driver2.PKey][]events.ListenerEntry[KeyInfo]) (<-chan []KeyInfo, error) {
	// we are abusing TxID to carry the name of the keys we are looking for.
	// Keys are supposed to be unique
	keys := collections.Keys(evicted) // These are the state keys we are looking for
	ch := make(chan []KeyInfo, len(keys))

	go q.queryByID(ctx, ch, startingBlock, evicted)

	return ch, nil
}

func (q *DeliveryScanQueryByID) queryByID(ctx context.Context, ch chan []KeyInfo, lastBlock uint64, evicted map[driver2.PKey][]events.ListenerEntry[KeyInfo]) {
	defer close(ch)

	// group keys by namespace
	keysByNS := groupKeysByNamespace(evicted)
	remainingByNS := make(map[driver2.Namespace]collections.Set[driver2.PKey], len(keysByNS))

	// for each namespace, have a call to the token chaincode
	startDelivery := false
	for ns, keys := range keysByNS {
		found, notFound, ok := q.queryNamespace(ctx, ns, keys)
		if !ok {
			// A failure concerns this namespace only. Leave its keys in remainingByNS and
			// fall back to the block scan, rather than returning and dropping every other namespace
			// in the batch along with it (see #1990, and #1426 for the same fix on the finality path).
			remainingByNS[ns] = collections.NewSet(keys...)
			startDelivery = true

			continue
		}
		if len(notFound) > 0 {
			remainingByNS[ns] = collections.NewSet(notFound...)
			startDelivery = true
		}
		if len(found) > 0 {
			select {
			case ch <- found:
			case <-ctx.Done():
				return
			}
		}
	}

	if !startDelivery || len(remainingByNS) == 0 {
		return
	}

	q.scanForKeys(ctx, lastBlock, remainingByNS, ch)
}

// groupKeysByNamespace groups the evicted keys by every namespace of their listeners.
func groupKeysByNamespace(evicted map[driver2.PKey][]events.ListenerEntry[KeyInfo]) map[driver2.Namespace][]driver2.PKey {
	keysByNS := map[driver2.Namespace][]driver2.PKey{}
	for k, entries := range evicted {
		seen := make(map[driver2.Namespace]struct{}, len(entries))
		for _, entry := range entries {
			ns := entry.Namespace()
			if _, ok := seen[ns]; ok {
				continue
			}
			seen[ns] = struct{}{}
			keysByNS[ns] = append(keysByNS[ns], k)
		}
	}

	return keysByNS
}

// queryNamespace asks the token chaincode deployed under ns for the current values of keys.
// Keys that have a value are returned in found; keys that have none are returned in notFound.
// ok is false when the query as a whole failed, in which case the caller falls back to the
// block scan for all of this namespace's keys.
func (q *DeliveryScanQueryByID) queryNamespace(ctx context.Context, ns driver2.Namespace, keys []driver2.PKey) (found []KeyInfo, notFound []driver2.PKey, ok bool) {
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
	}

	return found, notFound, true
}

// scanForKeys scans the blocks starting shortly before lastBlock for writes to the keys still
// left in remainingByNS, sending the matches of each transaction to ch, until every (namespace, key)
// pair in remainingByNS has been found.
func (q *DeliveryScanQueryByID) scanForKeys(ctx context.Context, lastBlock uint64, remainingByNS map[driver2.Namespace]collections.Set[driver2.PKey], ch chan []KeyInfo) {
	startingBlock := blockscan.StartingBlock(lastBlock)
	logger.DebugfContext(ctx, "start scanning blocks starting from [%d], looking for remaining keys across [%d] namespaces", startingBlock, len(remainingByNS))

	// start delivery for the future
	v := q.Vault
	err := q.Delivery.ScanFromBlock(
		ctx,
		startingBlock,
		func(tx *fabric.ProcessedTransaction) (bool, error) {
			return scanTx(ctx, v, tx, remainingByNS, ch)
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

// scanTx sends the writes of tx to the keys still left in remainingByNS to ch and reports whether
// every key has been found. The scan also delivers the transactions Fabric found invalid:
// their writes never became state, so they are skipped.
func scanTx(ctx context.Context, v rwsetInspector, tx scannedTx, remainingByNS map[driver2.Namespace]collections.Set[driver2.PKey], ch chan<- []KeyInfo) (bool, error) {
	if status, _ := committer.MapValidationCode(tx.ValidationCode()); status != fdriver.Valid {
		logger.DebugfContext(ctx, "scanning [%s]: non-valid tx (status=%d), skipping", tx.TxID(), status)

		return false, nil
	}
	rws, err := v.InspectRWSet(ctx, tx.Results())
	if err != nil {
		logger.Errorf("scanning [%s]: failed inspecting rwset: %v, skipping", tx.TxID(), err)

		return false, nil
	}
	defer rws.Done()

	txInfos, err := collectKeysFromTx(ctx, rws, tx.TxID(), remainingByNS)
	if err != nil {
		return false, err
	}
	if len(txInfos) != 0 {
		select {
		case ch <- txInfos:
		case <-ctx.Done():
			return true, ctx.Err()
		}
	}

	return len(remainingByNS) == 0, nil
}

// collectKeysFromTx returns the writes of a scanned transaction to any of the keys still being
// looked for in remainingByNS, removing each found key from its namespace's set.
func collectKeysFromTx(ctx context.Context, rws *fabric.RWSet, txID driver2.TxID, remainingByNS map[driver2.Namespace]collections.Set[driver2.PKey]) ([]KeyInfo, error) {
	var txInfos []KeyInfo
	for namespace, nsKeys := range remainingByNS {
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
			if nsKeys.Contains(k) {
				logger.DebugfContext(ctx, "scanning [%s]: found key [%s] in namespace [%s]", txID, k, namespace)
				txInfos = append(txInfos, KeyInfo{
					Namespace: namespace,
					Key:       k,
					Value:     v,
				})
				nsKeys.Remove(k)
				logger.DebugfContext(ctx, "removing [%s] from searching list for [%s], remaining keys [%d]", k, namespace, nsKeys.Length())
				if nsKeys.Length() == 0 {
					delete(remainingByNS, namespace)

					break
				}
			}
		}
	}

	return txInfos, nil
}
