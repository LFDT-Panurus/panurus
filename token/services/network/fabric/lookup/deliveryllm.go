/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/config"
	finality2 "github.com/LFDT-Panurus/panurus/token/services/network/fabric/finality"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	vault2 "github.com/hyperledger-labs/fabric-smart-client/platform/common/core/generic/vault"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/committer"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/events"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/fabricutils"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/vault"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/protoutil"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/tracing"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"go.opentelemetry.io/otel/trace"
)

type newTxInfoMapper = func(network, channel string) events.EventInfoMapper[KeyInfo]

type EventsListenerManager interface {
	AddPermanentEventListener(key driver2.PKey, e events.ListenerEntry[KeyInfo]) error
	AddEventListener(key driver2.PKey, e events.ListenerEntry[KeyInfo]) error
	RemoveEventListener(key driver2.PKey, e events.ListenerEntry[KeyInfo]) error
}

type Listener interface {
	// OnStatus is called when the key has been found
	OnStatus(ctx context.Context, key driver2.PKey, value []byte)
	// OnError is called when an error occurs during the search of the key
	OnError(ctx context.Context, key driver2.PKey, err error)
}

type listenerEntry struct {
	namespace driver2.Namespace
	listener  Listener

	// ordered entries forward only values newer, in ledger order, than the last one forwarded.
	// FSC maps blocks in parallel and replays cached events asynchronously, so values can arrive
	// out of ledger order.
	ordered bool
	mu      sync.Mutex
	last    *ledgerPosition
}

func (e *listenerEntry) Namespace() driver2.Namespace {
	return e.namespace
}

func (e *listenerEntry) OnStatus(ctx context.Context, info KeyInfo) {
	logger.DebugfContext(ctx, "notify info [%v] to namespace [%s]", info, e.namespace)
	if len(e.namespace) != 0 && len(info.Namespace) != 0 && e.namespace != info.Namespace {
		return
	}
	if !e.ordered || info.position == nil {
		e.listener.OnStatus(ctx, info.Key, info.Value)

		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.last != nil && !e.last.before(*info.position) {
		logger.WarnfContext(ctx, "ignoring key [%s] at [%d:%d]: [%d:%d] was already delivered", info.Key, info.position.block, info.position.tx, e.last.block, e.last.tx)

		return
	}
	e.last = info.position
	e.listener.OnStatus(ctx, info.Key, info.Value)
}

func (e *listenerEntry) Equals(other events.ListenerEntry[KeyInfo]) bool {
	return other != nil && other.(*listenerEntry).listener == e.listener
}

// ledgerPosition is the position in the ledger of the transaction that wrote a key.
type ledgerPosition struct {
	block driver2.BlockNum
	tx    driver2.TxNum
}

func (p ledgerPosition) before(o ledgerPosition) bool {
	return p.block < o.block || (p.block == o.block && p.tx < o.tx)
}

type KeyInfo struct {
	Namespace driver2.Namespace
	Key       driver2.PKey
	Value     []byte
	// position is nil when the value does not come from a block, as with a state query.
	position *ledgerPosition
}

func (i KeyInfo) ID() driver2.PKey {
	return i.Key
}

type deliveryBasedLLMProvider struct {
	fnsp              *fabric.NetworkServiceProvider
	tracerProvider    trace.TracerProvider
	config            events.DeliveryListenerManagerConfig
	newMapper         newTxInfoMapper
	ledgerInfoRetry   finality2.LedgerInfoRetry
	selectionProvider config.EndorserSelectionProvider
}

// LLMProviderOption customizes a delivery-based lookup listener manager provider.
type LLMProviderOption func(*deliveryBasedLLMProvider)

// WithLedgerInfoRetry sets the retry budget each manager applies to the
// ledger-height read that decides where its block scan starts. Zero fields select
// the finality.Delivery defaults.
func WithLedgerInfoRetry(retry finality2.LedgerInfoRetry) LLMProviderOption {
	return func(p *deliveryBasedLLMProvider) {
		p.ledgerInfoRetry = retry
	}
}

// WithEndorserSelection constrains which peers may serve the managers' state queries.
func WithEndorserSelection(selectionProvider config.EndorserSelectionProvider) LLMProviderOption {
	return func(p *deliveryBasedLLMProvider) {
		p.selectionProvider = selectionProvider
	}
}

func NewDeliveryBasedLLMProvider(fnsp *fabric.NetworkServiceProvider, tracerProvider trace.TracerProvider, config events.DeliveryListenerManagerConfig, newMapper newTxInfoMapper, opts ...LLMProviderOption) *deliveryBasedLLMProvider {
	p := &deliveryBasedLLMProvider{
		fnsp:           fnsp,
		tracerProvider: tracerProvider,
		config:         config,
		newMapper:      newMapper,
	}
	for _, opt := range opts {
		opt(p)
	}

	return p
}

func newEndorserDeliveryBasedLLMProvider(
	fnsp *fabric.NetworkServiceProvider,
	tracerProvider trace.TracerProvider,
	keyTranslator translator.KeyTranslator,
	config events.DeliveryListenerManagerConfig,
	opts ...LLMProviderOption,
) *deliveryBasedLLMProvider {
	prefix, err := keyTranslator.TransferActionMetadataKeyPrefix()
	if err != nil {
		panic(err)
	}
	setupKey, err := keyTranslator.CreateSetupKey()
	if err != nil {
		panic(err)
	}

	return NewDeliveryBasedLLMProvider(fnsp, tracerProvider, config, func(network, _ string) events.EventInfoMapper[KeyInfo] {
		return &endorserTxInfoMapper{
			network:  network,
			prefixes: []string{prefix, setupKey},
		}
	}, opts...)
}

func (p *deliveryBasedLLMProvider) NewManager(network, channel string) (ListenerManager, error) {
	net, err := p.fnsp.FabricNetworkService(network)
	if err != nil {
		return nil, err
	}
	ch, err := net.Channel(channel)
	if err != nil {
		return nil, err
	}
	logger := logging.MustGetLogger()
	// The manager has no higher-level context to derive from today, so its
	// lifetime is rooted at context.Background(), matching FSC's own
	// channelprovider.go for the same situation.
	flm, err := events.NewSequentialListenerManager[KeyInfo](
		context.Background(),
		logger,
		p.config,
		&finality2.Delivery{
			Delivery:             ch.Delivery(),
			Ledger:               ch.Ledger(),
			Logger:               logger,
			LedgerInfoAttempts:   p.ledgerInfoRetry.Attempts,
			LedgerInfoRetryDelay: p.ledgerInfoRetry.Delay,
		},
		&DeliveryScanQueryByID{
			Delivery: ch.Delivery(),
			Querier:  NewChannelStateQuerier(network, ch, p.selectionProvider),
			Vault:    ch.Vault(),
		},
		p.tracerProvider.Tracer("finality_listener_manager", tracing.WithMetricsOpts(tracing.MetricsOpts{})),
		p.newMapper(network, channel),
	)
	if err != nil {
		return nil, err
	}

	return &deliveryBasedLLM{flm}, nil
}

type deliveryBasedLLM struct {
	lm EventsListenerManager
}

func (c *deliveryBasedLLM) PermanentLookupListenerSupported() bool {
	return true
}

func (m *deliveryBasedLLM) AddPermanentLookupListener(namespace string, key string, listener Listener) error {
	return m.lm.AddPermanentEventListener(key, &listenerEntry{namespace: namespace, listener: listener, ordered: true})
}

func (m *deliveryBasedLLM) AddLookupListener(namespace string, key string, listener Listener) error {
	return m.lm.AddEventListener(key, &listenerEntry{namespace: namespace, listener: listener})
}

func (m *deliveryBasedLLM) RemoveLookupListener(key string, listener Listener) error {
	return m.lm.RemoveEventListener(key, &listenerEntry{listener: listener})
}

type endorserTxInfoMapper struct {
	network  string
	prefixes []string
}

func (m *endorserTxInfoMapper) MapTxData(ctx context.Context, tx []byte, block *common.BlockMetadata, blockNum driver2.BlockNum, txNum driver2.TxNum) (map[driver2.Namespace]KeyInfo, error) {
	if len(block.Metadata) <= int(common.BlockMetadataIndex_TRANSACTIONS_FILTER) {
		return nil, errors.Errorf("block metadata lacks transaction filter")
	}
	txFilter := committer.ValidationFlags(block.Metadata[common.BlockMetadataIndex_TRANSACTIONS_FILTER])
	if txNum >= uint64(len(txFilter)) {
		return nil, errors.Errorf("transaction filter too short: index [%d] out of range [%d]", txNum, len(txFilter))
	}
	// Fabric keeps transactions it found invalid in the block, and any channel writer can
	// order one. Only the writes of a VALID transaction are committed state. The check comes
	// before any parsing: an invalid transaction need not parse, and a parse error fails the block.
	if status, message := committer.MapValidationCode(int32(txFilter[txNum])); status != driver.Valid {
		logger.DebugfContext(ctx, "TX at [%d:%d] is not valid [%s], skipping it", blockNum, txNum, message)

		return nil, nil
	}

	_, payl, chdr, err := fabricutils.UnmarshalTx(tx)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshaling tx [%d:%d]", blockNum, txNum)
	}
	if common.HeaderType(chdr.Type) != common.HeaderType_ENDORSER_TRANSACTION {
		logger.DebugfContext(ctx, "Type of TX [%d:%d] is [%d]. Skipping...", blockNum, txNum, chdr.Type)

		return nil, nil
	}
	results, err := committedResults(payl)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed reading the results of tx [%s] at [%d:%d]", chdr.TxId, blockNum, txNum)
	}
	rwSet, err := vault.NewPopulator().Populate(results)
	if err != nil {
		return nil, errors.Wrapf(err, "failed extracting rwset")
	}

	infos, err := m.mapTxInfo(rwSet, chdr.TxId)
	if err != nil {
		return nil, err
	}
	position := &ledgerPosition{block: blockNum, tx: txNum}
	for k, info := range infos {
		info.position = position
		infos[k] = info
	}

	return infos, nil
}

// committedResults returns the rwset results of an endorser transaction. It reads only what
// Fabric's committer reads to validate and commit one: the single action, its proposal response
// payload and its chaincode action (Fabric core/common/validation/msgvalidation.go
// validateEndorserTransaction, protoutil.GetActionFromEnvelopeMsg). The invocation spec is not
// read: Fabric does not check it, so a VALID transaction need not carry a chaincode id or
// arguments there.
func committedResults(payl *common.Payload) ([]byte, error) {
	tx, err := protoutil.UnmarshalTransaction(payl.Data)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the transaction")
	}
	if len(tx.Actions) != 1 {
		return nil, errors.Errorf("expected one transaction action, got [%d]", len(tx.Actions))
	}
	ccPayload, err := protoutil.UnmarshalChaincodeActionPayload(tx.Actions[0].Payload)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the chaincode action payload")
	}
	if ccPayload.Action == nil {
		return nil, errors.New("chaincode action payload has no action")
	}
	prp, err := protoutil.UnmarshalProposalResponsePayload(ccPayload.Action.ProposalResponsePayload)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the proposal response payload")
	}
	if prp.Extension == nil {
		return nil, errors.New("proposal response payload has no extension")
	}
	action, err := protoutil.UnmarshalChaincodeAction(prp.Extension)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the chaincode action")
	}

	return action.Results, nil
}

func (m *endorserTxInfoMapper) MapProcessedTx(tx *fabric.ProcessedTransaction) ([]KeyInfo, error) {
	logger.Debugf("Map processed tx [%s] with results of status [%v] and length [%d]", tx.TxID(), tx.ValidationCode(), len(tx.Results()))
	status, message := committer.MapValidationCode(tx.ValidationCode())
	if status != driver.Valid {
		logger.Debugf("tx [%s] is not valid [%s], skipping its writes", tx.TxID(), message)

		return []KeyInfo{}, nil
	}
	rwSet, err := vault.NewPopulator().Populate(tx.Results())
	if err != nil {
		return nil, err
	}
	infos, err := m.mapTxInfo(rwSet, tx.TxID())
	if err != nil {
		return nil, err
	}

	return collections.Values(infos), nil
}

// mapTxInfo returns one KeyInfo for every write of the transaction whose key matches one of
// the prefixes. A transaction can write several such keys in one namespace (an htlc
// transaction that claims two tokens writes two claim keys), and each one may have its own
// listener, so none can be dropped.
//
// The returned map is keyed by namespace and state key together rather than by namespace
// alone: the events listener manager only uses the map key to range over the events,
// dispatching each one by its ID (the state key), and keying by namespace would leave room
// for a single key per namespace. The namespace itself is carried by KeyInfo.Namespace.
func (m *endorserTxInfoMapper) mapTxInfo(rwSet vault2.ReadWriteSet, txID string) (map[driver2.Namespace]KeyInfo, error) {
	txInfos := make(map[driver2.Namespace]KeyInfo)
	logger.Debugf("TX [%s] has %d namespaces", txID, len(rwSet.Writes))
	for ns, writes := range rwSet.Writes {
		logger.Debugf("TX [%s:%s] has [%d] writes: %v", txID, ns, len(writes), logging.Keys(writes))
		for key, value := range writes {
			if slices.ContainsFunc(m.prefixes, func(prefix string) bool { return strings.HasPrefix(key, prefix) }) {
				logger.Debugf("TX [%s:%s] does have key [%s].", txID, ns, key)
				txInfos[ns+"/"+key] = KeyInfo{
					Namespace: ns,
					Key:       key,
					Value:     value,
				}
			}
		}
	}

	return txInfos, nil
}
