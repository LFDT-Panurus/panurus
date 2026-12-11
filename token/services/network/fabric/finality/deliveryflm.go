/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality

import (
	"context"
	"fmt"
	"strings"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/internal/endorsertx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	vault2 "github.com/hyperledger-labs/fabric-smart-client/platform/common/core/generic/vault"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/committer"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/events"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/fabricutils"
	fscFinality "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/finality"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/generic/vault"
	driver3 "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/tracing"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"go.opentelemetry.io/otel/trace"
)

type newTxInfoMapper = func(network, channel string) events.EventInfoMapper[TxInfo]

type EventsListenerManager interface {
	AddEventListener(txID string, e events.ListenerEntry[TxInfo]) error
	RemoveEventListener(txID string, e events.ListenerEntry[TxInfo]) error
}

type listenerEntry struct {
	namespace driver2.Namespace
	listener  driver.FinalityListener
}

func (e *listenerEntry) Namespace() driver2.Namespace {
	return e.namespace
}

func (e *listenerEntry) OnStatus(ctx context.Context, info TxInfo) {
	logger.DebugfContext(ctx, "notify listener for tx [%s] in namespace [%s]", info.TxId, info.Namespace)
	if len(e.namespace) == 0 || len(info.Namespace) == 0 || e.namespace == info.Namespace {
		logger.DebugfContext(ctx, "notify listener for tx [%s] in namespace [%s], selected", info.TxId, info.Namespace)
		e.listener.OnStatus(ctx, info.TxId, info.Status, info.Message, info.RequestHash)
	} else {
		logger.DebugfContext(ctx, "notify listener for tx [%s] in namespace [%s], discarded", info.TxId, info.Namespace)
	}
}

func (e *listenerEntry) Equals(other events.ListenerEntry[TxInfo]) bool {
	return other != nil && other.(*listenerEntry).listener == e.listener
}

// normalizedLedger wraps the FSC ledger and translates its string-based "not found"
// errors into the typed ErrTxNotFound sentinel so that DeliveryScanQueryByID can
// use errors.Is instead of fragile substring matching.
//
// This adapter lives in the wiring layer so that deliveryqs.go stays free of
// FSC error-format knowledge. Once FSC's Ledger.GetTransactionByID returns a
// typed TxNotFound error, this wrapper can be removed.
type normalizedLedger struct {
	inner txLedger
}

func newNormalizedLedger(l txLedger) *normalizedLedger {
	return &normalizedLedger{inner: l}
}

func (l *normalizedLedger) GetTransactionByID(ctx context.Context, txID string) (*fabric.ProcessedTransaction, error) {
	pt, err := l.inner.GetTransactionByID(ctx, txID)
	if err == nil {
		return pt, nil
	}
	if errors.HasCause(err, fscFinality.TxNotFound) ||
		strings.Contains(err.Error(), fmt.Sprintf("TXID [%s] not available", txID)) ||
		strings.Contains(err.Error(), fmt.Sprintf("no such transaction ID [%s]", txID)) {
		return nil, fmt.Errorf("%w: %w", ErrTxNotFound, err)
	}

	return nil, err
}

type TxInfo struct {
	TxId        driver2.TxID
	Namespace   driver2.Namespace
	Status      driver.TxStatus
	Message     string
	RequestHash []byte
}

func (i TxInfo) ID() driver2.TxID {
	return i.TxId
}

type deliveryBasedFLMProvider struct {
	fnsp            *fabric.NetworkServiceProvider
	tracerProvider  trace.TracerProvider
	config          events.DeliveryListenerManagerConfig
	newMapper       newTxInfoMapper
	ledgerInfoRetry LedgerInfoRetry
}

// FLMProviderOption customizes a delivery-based finality listener manager provider.
type FLMProviderOption func(*deliveryBasedFLMProvider)

// WithLedgerInfoRetry sets the retry budget each manager applies to the
// ledger-height read that decides where its block scan starts. Zero fields select
// the Delivery defaults.
func WithLedgerInfoRetry(retry LedgerInfoRetry) FLMProviderOption {
	return func(p *deliveryBasedFLMProvider) {
		p.ledgerInfoRetry = retry
	}
}

func NewDeliveryBasedFLMProvider(fnsp *fabric.NetworkServiceProvider, tracerProvider trace.TracerProvider, config events.DeliveryListenerManagerConfig, newMapper newTxInfoMapper, opts ...FLMProviderOption) *deliveryBasedFLMProvider {
	p := &deliveryBasedFLMProvider{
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

func newEndorserDeliveryBasedFLMProvider(
	fnsp *fabric.NetworkServiceProvider,
	tracerProvider trace.TracerProvider,
	keyTranslator translator.KeyTranslator,
	config events.DeliveryListenerManagerConfig,
	opts ...FLMProviderOption,
) *deliveryBasedFLMProvider {
	return NewDeliveryBasedFLMProvider(fnsp, tracerProvider, config, func(network, _ string) events.EventInfoMapper[TxInfo] {
		return &EndorserTxInfoMapper{
			Network:       network,
			KeyTranslator: keyTranslator,
		}
	}, opts...)
}

func (p *deliveryBasedFLMProvider) NewManager(network, channel string) (ListenerManager, error) {
	net, err := p.fnsp.FabricNetworkService(network)
	if err != nil {
		return nil, err
	}
	ch, err := net.Channel(channel)
	if err != nil {
		return nil, err
	}
	mapper := p.newMapper(network, channel)
	logger := logging.MustGetLogger()
	// The manager has no higher-level context to derive from today, so its
	// lifetime is rooted at context.Background(), matching FSC's own
	// channelprovider.go for the same situation.
	flm, err := events.NewListenerManager[TxInfo](
		context.Background(),
		logger,
		p.config,
		&Delivery{
			Delivery:             ch.Delivery(),
			Ledger:               ch.Ledger(),
			Logger:               logger,
			LedgerInfoAttempts:   p.ledgerInfoRetry.Attempts,
			LedgerInfoRetryDelay: p.ledgerInfoRetry.Delay,
		},
		&DeliveryScanQueryByID{
			Delivery: ch.Delivery(),
			Ledger:   newNormalizedLedger(ch.Ledger()),
			Mapper:   mapper,
		},
		p.tracerProvider.Tracer("finality_listener_manager", tracing.WithMetricsOpts(tracing.MetricsOpts{})),
		mapper,
	)
	if err != nil {
		return nil, err
	}

	return &deliveryBasedFLM{lm: flm}, nil
}

type deliveryBasedFLM struct {
	lm EventsListenerManager
}

func (m *deliveryBasedFLM) AddFinalityListener(namespace string, txID string, listener driver.FinalityListener) error {
	return m.lm.AddEventListener(txID, &listenerEntry{namespace, listener})
}

// EndorserTxInfoMapper maps transaction data to TxInfo structures
type EndorserTxInfoMapper struct {
	Network       string
	KeyTranslator translator.KeyTranslator
}

func (m *EndorserTxInfoMapper) MapTxData(ctx context.Context, tx []byte, block *common.BlockMetadata, blockNum driver2.BlockNum, txNum driver2.TxNum) (map[driver2.Namespace]TxInfo, error) {
	md := block.GetMetadata()
	if len(md) <= int(common.BlockMetadataIndex_TRANSACTIONS_FILTER) {
		return nil, errors.Errorf("block metadata lacks transaction filter")
	}
	txFilter := committer.ValidationFlags(md[common.BlockMetadataIndex_TRANSACTIONS_FILTER])
	if txNum >= uint64(len(txFilter)) {
		return nil, errors.Errorf("transaction filter too short: index [%d] out of range [%d]", txNum, len(txFilter))
	}
	code, message := committer.MapValidationCode(int32(txFilter[txNum]))
	// Fabric keeps transactions it found invalid in the block, and any channel writer can order
	// one that does not parse. A parse error fails the whole block, so an invalid transaction
	// that does not parse is skipped: nothing it claims can be trusted, its txID included.
	invalid := code != driver.Valid

	_, payl, chdr, err := fabricutils.UnmarshalTx(tx)
	if err != nil {
		if invalid {
			logger.DebugfContext(ctx, "TX at [%d:%d] is not valid [%s] and does not parse, skipping it: [%v]", blockNum, txNum, message, err)

			return nil, nil
		}

		return nil, errors.Wrapf(err, "failed unmarshaling tx [%d:%d]", blockNum, txNum)
	}
	if common.HeaderType(chdr.Type) != common.HeaderType_ENDORSER_TRANSACTION {
		logger.DebugfContext(ctx, "Type of TX [%d:%d] is [%d]. Skipping...", blockNum, txNum, chdr.Type)

		return nil, nil
	}
	results, err := endorsertx.Results(payl)
	if err == nil {
		var rwSet vault2.ReadWriteSet
		if rwSet, err = vault.NewPopulator().Populate(results); err == nil {
			return m.mapTxInfo(rwSet, chdr.TxId, code, message)
		}
	}
	if invalid {
		logger.DebugfContext(ctx, "TX [%s] at [%d:%d] is not valid [%s] and its rwset does not parse, skipping it: [%v]", chdr.TxId, blockNum, txNum, message, err)

		return nil, nil
	}

	return nil, errors.Wrapf(err, "failed extracting rwset of tx [%s]", chdr.TxId)
}

func (m *EndorserTxInfoMapper) MapProcessedTx(tx *fabric.ProcessedTransaction) ([]TxInfo, error) {
	logger.Debugf("Map processed tx [%s] with results of status [%v] and length [%d]", tx.TxID(), tx.ValidationCode(), len(tx.Results()))
	status, message := committer.MapValidationCode(tx.ValidationCode())
	if status == driver.Invalid {
		return []TxInfo{{TxId: tx.TxID(), Status: status, Message: message}}, nil
	}
	rwSet, err := vault.NewPopulator().Populate(tx.Results())
	if err != nil {
		return nil, err
	}
	infos, err := m.mapTxInfo(rwSet, tx.TxID(), status, message)
	if err != nil {
		return nil, err
	}

	return collections.Values(infos), nil
}

func (m *EndorserTxInfoMapper) mapTxInfo(rwSet vault2.ReadWriteSet, txID string, code driver3.ValidationCode, message string) (map[driver2.Namespace]TxInfo, error) {
	key, err := m.KeyTranslator.CreateTokenRequestKey(txID)
	if err != nil {
		return nil, errors.Wrapf(err, "can't create for token request [%s]", txID)
	}
	txInfos := make(map[driver2.Namespace]TxInfo, len(rwSet.Writes))
	logger.Debugf("TX [%s] has %d namespaces", txID, len(rwSet.Writes))
	for ns, write := range rwSet.Writes {
		logger.Debugf("TX [%s:%s] has %d writes", txID, ns, len(write))
		if requestHash, ok := write[key]; ok {
			logger.Debugf("TX [%s:%s] did have key [%s]. Found: %v", txID, ns, key, write.Keys())
			txInfos[ns] = TxInfo{
				TxId:        txID,
				Namespace:   ns,
				Status:      code,
				Message:     message,
				RequestHash: requestHash,
			}
		} else {
			logger.Debugf("TX [%s:%s] did not have key [%s]. Found: %v", txID, ns, key, write.Keys())
		}
	}
	logger.Debugf("TX [%s] has [%d] infos", txID, len(txInfos))

	return txInfos, nil
}
