/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/storage"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"go.opentelemetry.io/otel/trace"
)

// networkService defines the subset of function of the network service needed by the recovery handler.
//
//go:generate counterfeiter -o fake_network_test.go -fake-name FakeNetwork . networkService
type networkService interface {
	GetTransactionStatus(ctx context.Context, namespace, txID string) (status int, tokenRequestHash []byte, message string, err error)
}

// TTXRecoveryHandler implements transaction recovery by directly querying transaction status
// and applying finality logic synchronously
type TTXRecoveryHandler struct {
	logger                  logging.Logger
	network                 networkService
	namespace               string
	hasher                  tokenRequestHasher
	tmsID                   token.TMSID
	transactionDB           transactionDB
	tokens                  tokensService
	selectorManagerProvider selectorManagerProvider
	tracer                  trace.Tracer
	metrics                 *Metrics
}

// NewTTXRecoveryHandler creates a new recovery handler with all dependencies needed
// to perform synchronous transaction recovery
func NewTTXRecoveryHandler(
	logger logging.Logger,
	network networkService,
	namespace string,
	hasher tokenRequestHasher,
	tmsID token.TMSID,
	transactionDB transactionDB,
	tokens tokensService,
	selectorManagerProvider selectorManagerProvider,
	tracer trace.Tracer,
	metricsProvider metrics.Provider,
) *TTXRecoveryHandler {
	return &TTXRecoveryHandler{
		logger:                  logger,
		network:                 network,
		namespace:               namespace,
		hasher:                  hasher,
		tmsID:                   tmsID,
		transactionDB:           transactionDB,
		tokens:                  tokens,
		selectorManagerProvider: selectorManagerProvider,
		tracer:                  tracer,
		metrics:                 NewMetrics(metricsProvider),
	}
}

// Recover attempts to recover a transaction by querying its status and applying finality logic.
// This is a synchronous operation that does not use listeners or retries.
func (h *TTXRecoveryHandler) Recover(ctx context.Context, txID string) error {
	if h.tracer != nil {
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "recover")
		defer span.End()
	}
	h.logger.Debugf("recovering transaction [%s] in namespace [%s]", txID, h.namespace)

	// Get transaction status from the network
	status, tokenRequestHash, message, err := h.network.GetTransactionStatus(ctx, h.namespace, txID)
	if err != nil {
		// Map the ledger's not-found answer to the recovery contract.
		if errors.Is(err, network.ErrTxNotFound) {
			err = errors.Join(storage.ErrTxNotFound, err)
		}

		return errors.Wrapf(err, "failed to get transaction status for [%s]", txID)
	}

	h.logger.Debugf("transaction [%s] has status [%d] with message [%s]", txID, status, message)

	// Apply finality logic based on status
	return h.applyFinalityLogic(ctx, txID, status, message, tokenRequestHash)
}

// applyFinalityLogic implements the same logic as the finality listener's runOnStatus method
func (h *TTXRecoveryHandler) applyFinalityLogic(ctx context.Context, txID string, status int, message string, tokenRequestHash []byte) error {
	h.logger.DebugfContext(ctx, "applying finality logic for tx [%s] with status [%d]", txID, status)

	var txStatus storage.TxStatus
	hashMismatch := false
	switch status {
	case network.Valid:
		var err error
		txStatus, message, hashMismatch, err = handleValidStatus(ctx, h.logger, h.tokens, h.transactionDB, h.hasher, h.metrics, txID, message, tokenRequestHash)
		if err != nil {
			return err
		}

	case network.Invalid:
		txStatus = storage.Deleted
		h.logger.DebugfContext(ctx, "transaction [%s] is invalid", txID)

	case network.Busy, network.Unknown:
		// Transaction is not yet finalized (Busy or Unknown status)
		// This is a normal transient state - don't treat as error to avoid unnecessary claim churn
		h.logger.Debugf("transaction [%s] has status [%d], not yet finalized - will retry on next scan", txID, status)

		// Return nil to release claim gracefully without error
		// The transaction will be picked up again on the next scan after TTL expires
		return nil

	default:
		return errors.Wrapf(ErrUnrecognizedStatus, "recovery handler invoked on [%s] with status [%d], cannot proceed", txID, status)
	}

	// Update transaction status in database
	if txStatus != storage.Confirmed {
		if err := h.transactionDB.SetStatus(ctx, txID, txStatus, message); err != nil {
			h.logger.ErrorfContext(ctx, "failed to set status for [%s]: [%s]", txID, err)

			return errors.Wrapf(err, "failed to set status for [%s]", txID)
		}
	}

	// Update metrics
	if txStatus == storage.Confirmed {
		h.metrics.ConfirmedTransactions.Add(1)
	} else {
		h.metrics.DeletedTransactions.Add(1)
	}
	if !hashMismatch {
		releaseLocks(ctx, h.logger, h.selectorManagerProvider, txID)
	}

	h.logger.DebugfContext(ctx, "successfully recovered transaction [%s] with status [%s]", txID, txStatus)

	return nil
}

func (h *TTXRecoveryHandler) checkTokenRequest(txID string, trToSign []byte, reference []byte) error {
	return checkTokenRequest(h.logger, txID, trToSign, reference)
}
