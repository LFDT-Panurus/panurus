/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"context"
	"math"
	"math/big"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/abi"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/statedelta"
)

// Submitter turns an endorsed StateDelta into a signed Ethereum transaction and sends it. It owns the
// submitter key, the nonce sequence and the gas policy, which are the three things that make a
// transaction acceptable to the node.
//
// It is deliberately separate from endorsement: the endorsers authorize *what* is applied, the
// submitter only decides *how* it reaches the chain (nonce, gas, fees). Paying for a transaction
// grants no authority over its contents, which the contract verifies independently.
type Submitter struct {
	client                  client.EVMClient
	key                     *secp256k1.PrivateKey
	loadKey                 eip712.KeyLoader
	address                 client.Address
	tokenState              client.Address
	chainID                 *big.Int
	gas                     GasConfig
	maxFeePerGasCap         *big.Int
	maxPriorityFeePerGasCap *big.Int
	nonces                  *NonceManager
}

// NewSubmitter assembles a Submitter for one TMS, with a nonce sequence of its own.
func NewSubmitter(
	evmClient client.EVMClient,
	key *secp256k1.PrivateKey,
	tokenState client.Address,
	chainID *big.Int,
	gas GasConfig,
) (*Submitter, error) {
	return buildSubmitter(evmClient, key, tokenState, chainID, gas, nil)
}

// NewSubmitterWithKeyLoader assembles a Submitter that loads and zeroes its signing key on each
// broadcast rather than caching the private key in memory.
func NewSubmitterWithKeyLoader(
	evmClient client.EVMClient,
	address client.Address,
	loadKey eip712.KeyLoader,
	tokenState client.Address,
	chainID *big.Int,
	gas GasConfig,
) (*Submitter, error) {
	return buildSubmitterWithLoader(evmClient, address, loadKey, tokenState, chainID, gas, nil)
}

// buildSubmitter is NewSubmitter with the nonce sequence supplied by the caller, so several
// Submitters paying from one account can share one. A nil nonces gets the Submitter its own.
func buildSubmitter(
	evmClient client.EVMClient,
	key *secp256k1.PrivateKey,
	tokenState client.Address,
	chainID *big.Int,
	gas GasConfig,
	nonces *NonceManager,
) (*Submitter, error) {
	if key == nil {
		return nil, errors.New("submitter: nil signing key")
	}

	return assembleSubmitter(evmClient, key, nil, eip712.PubKeyToAddress(key.PubKey()), tokenState, chainID, gas, nonces)
}

// buildSubmitterWithLoader is buildSubmitter backed by a per-sign key loader so private key material
// is never cached in memory.
func buildSubmitterWithLoader(
	evmClient client.EVMClient,
	address client.Address,
	loadKey eip712.KeyLoader,
	tokenState client.Address,
	chainID *big.Int,
	gas GasConfig,
	nonces *NonceManager,
) (*Submitter, error) {
	if loadKey == nil {
		return nil, errors.New("submitter: nil key loader")
	}
	if address == (client.Address{}) {
		return nil, errors.New("submitter: zero submitter address")
	}

	return assembleSubmitter(evmClient, nil, loadKey, address, tokenState, chainID, gas, nonces)
}

func assembleSubmitter(
	evmClient client.EVMClient,
	key *secp256k1.PrivateKey,
	loadKey eip712.KeyLoader,
	address client.Address,
	tokenState client.Address,
	chainID *big.Int,
	gas GasConfig,
	nonces *NonceManager,
) (*Submitter, error) {
	if evmClient == nil {
		return nil, errors.New("submitter: nil evm client")
	}
	if chainID == nil || chainID.Sign() <= 0 {
		return nil, errors.New("submitter: chain id must be set and positive")
	}
	maxFeeCap, err := parseOptionalFeeCap("maxFeePerGasCap", gas.MaxFeePerGasCap)
	if err != nil {
		return nil, err
	}
	maxTipCap, err := parseOptionalFeeCap("maxPriorityFeePerGasCap", gas.MaxPriorityFeePerGasCap)
	if err != nil {
		return nil, err
	}
	if maxFeeCap != nil && maxTipCap != nil && maxTipCap.Cmp(maxFeeCap) > 0 {
		return nil, errors.Errorf("submitter: gas.maxPriorityFeePerGasCap [%s] exceeds gas.maxFeePerGasCap [%s]",
			gas.MaxPriorityFeePerGasCap, gas.MaxFeePerGasCap)
	}
	if nonces == nil {
		nonces = NewNonceManager(evmClient, address)
	}
	if gas.MaxGasLimit == 0 || maxFeeCap == nil || maxTipCap == nil {
		logger.Warnf("submitter [%s]: gas/fee safety caps are not all configured (maxGasLimit=%d, maxFeePerGasCap=%q, maxPriorityFeePerGasCap=%q); "+
			"configure all three in production so a misbehaving RPC node cannot drain submitter funds",
			address, gas.MaxGasLimit, gas.MaxFeePerGasCap, gas.MaxPriorityFeePerGasCap)
	}

	return &Submitter{
		client:                  evmClient,
		key:                     key,
		loadKey:                 loadKey,
		address:                 address,
		tokenState:              tokenState,
		chainID:                 chainID,
		gas:                     gas,
		maxFeePerGasCap:         maxFeeCap,
		maxPriorityFeePerGasCap: maxTipCap,
		nonces:                  nonces,
	}, nil
}

// Address returns the submitter's Ethereum account, the one that pays for gas.
func (s *Submitter) Address() client.Address { return s.address }

// Submit encodes applyStateDelta(delta, endorsements), signs it and broadcasts it, returning the raw
// transaction and its hash. The whole nonce-relevant sequence runs under the nonce manager's lock, so
// a failure here (the delta reverts on estimation, the node rejects the broadcast) can never race a
// different transaction's allocation: the nonce this attempt held is simply not consumed, and the next
// caller, whether that is a retry of this same transaction or somebody else's, gets it instead.
func (s *Submitter) Submit(
	ctx context.Context,
	delta *statedelta.StateDelta,
	endorsements [][]byte,
) (rawTx []byte, txHash client.Hash, err error) {
	if delta == nil {
		return nil, client.Hash{}, errors.New("submitter: nil state delta")
	}
	if len(endorsements) == 0 {
		return nil, client.Hash{}, errors.New("submitter: no endorsements to submit")
	}

	data := abi.EncodeApplyStateDelta(delta, endorsements)

	err = s.nonces.WithNonce(ctx, func(nonce uint64) error {
		gasLimit, gasErr := s.gasLimit(ctx, data)
		if gasErr != nil {
			return gasErr
		}
		fees, feeErr := s.client.SuggestGasFees(ctx)
		if feeErr != nil {
			return errors.Wrapf(ErrNetworkUnavailable, "submitter: failed to get gas fees: %v", feeErr)
		}
		if capErr := s.checkFeeCaps(gasLimit, fees); capErr != nil {
			return capErr
		}

		tx := &client.DynamicFeeTx{
			ChainID:              s.chainID,
			Nonce:                nonce,
			MaxPriorityFeePerGas: fees.MaxPriorityFeePerGas,
			MaxFeePerGas:         fees.MaxFeePerGas,
			Gas:                  gasLimit,
			To:                   &s.tokenState,
			Value:                big.NewInt(0), // applyStateDelta is not payable
			Data:                 data,
		}

		signed, signErr := s.signTx(tx)
		if signErr != nil {
			return errors.Wrap(signErr, "submitter: failed to sign the transaction")
		}

		hash, sendErr := s.client.SendRawTransaction(ctx, signed)
		if errors.Is(sendErr, client.ErrTransactionRejected) {
			// The node refused to accept the transaction (e.g. insufficient submitter funds,
			// intrinsic gas too low, oversized data). This is NOT an on-chain contract revert
			// (ErrTransactionReverted), so keep the two classes distinct: the endorsed token delta
			// itself may still be completely valid once the submitter account is funded or config
			// is fixed.
			return errors.Wrap(ErrTransactionRejected,
				"submitter: the node refused the transaction: "+strings.TrimSuffix(sendErr.Error(), ": "+client.ErrTransactionRejected.Error()))
		}
		if sendErr != nil {
			// A transaction the node refused to accept was never judged by the chain, so this is the
			// transient class: the delta is still valid and the caller should retry rather than
			// re-derive it. A node that executed it and rejected it comes back through gasLimit instead.
			//
			// It also carries ErrNonceMayBeConsumed. This is the one step that can fail after the node
			// has the transaction, so "the broadcast failed" is not proof the chain never took it: a
			// timeout or a dropped connection looks identical to a node that accepted and mined it and
			// then lost the reply. The nonce manager re-reads the chain rather than reissuing a nonce
			// that may already be spent.
			return errors.Wrapf(
				errors.Join(ErrNetworkUnavailable, ErrNonceMayBeConsumed),
				"submitter: failed to broadcast the transaction: %v", sendErr)
		}

		rawTx, txHash = signed, hash

		return nil
	})
	if err != nil {
		return nil, client.Hash{}, err
	}

	return rawTx, txHash, nil
}

// gasLimit resolves the gas limit for a call, either from configuration or by asking the node and
// applying the configured safety margin (state can change between estimation and execution, so the
// bare estimate is not enough).
func (s *Submitter) gasLimit(ctx context.Context, data []byte) (uint64, error) {
	if s.gas.Strategy == GasStrategyFixed {
		if s.gas.Limit == 0 {
			return 0, errors.New("submitter: fixed gas strategy with no limit configured")
		}

		return s.gas.Limit, nil
	}

	estimate, err := s.client.EstimateGas(ctx, client.CallMsg{
		From: &s.address,
		To:   &s.tokenState,
		Data: data,
	})
	if err != nil {
		// The node executed this transaction to estimate it and the transaction reverted. That is the
		// chain rejecting the delta - a double spend, a stale set of public parameters, a quorum it
		// will not accept - and not a problem with the estimate. Sending it anyway would mine it with
		// status 0 and reach the same verdict, having paid for the privilege, so it is reported here
		// as the permanent rejection it is rather than as a failure to estimate gas.
		if errors.Is(err, client.ErrExecutionReverted) {
			return 0, errors.Wrapf(ErrTransactionReverted, "submitter: %v", err)
		}

		// Everything else the estimate can fail with says nothing about the transaction: the node was
		// unreachable, timed out, or answered something we could not read. Transient, so retry.
		return 0, errors.Wrapf(ErrNetworkUnavailable, "submitter: failed to estimate gas: %v", err)
	}

	multiplier := s.gas.Multiplier
	if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier < 1 {
		multiplier = DefaultGasMultiplier
	}
	scaled := math.Ceil(float64(estimate) * multiplier)
	if math.IsNaN(scaled) || math.IsInf(scaled, 0) || scaled > math.MaxInt64 {
		return 0, errors.Errorf("submitter: gas estimate %v overflows", scaled)
	}

	return uint64(scaled), nil
}

// signTx signs tx using the on-demand key loader when configured (zeroing the key immediately after
// signing) or the in-memory key in test/harness setups.
func (s *Submitter) signTx(tx *client.DynamicFeeTx) ([]byte, error) {
	key := s.key
	if s.loadKey != nil {
		loaded, err := s.loadKey()
		if err != nil {
			return nil, errors.Wrap(err, "failed to load submitter signing key")
		}
		if loaded == nil {
			return nil, errors.New("submitter: key loader returned a nil key")
		}
		defer loaded.Zero()
		if got := eip712.PubKeyToAddress(loaded.PubKey()); got != s.address {
			return nil, errors.Errorf("submitter: loaded key derives address %s, expected %s", got, s.address)
		}
		key = loaded
	}
	if key == nil {
		return nil, errors.New("submitter: no signing key available")
	}

	return client.SignTx(tx, key)
}

// checkFeeCaps enforces configured gas-limit and fee safety ceilings so a malfunctioning or
// malicious RPC node cannot induce the submitter to drain its ETH balance.
//
// Exceeding maxGasLimit is classified as ErrTransactionRejected (permanent for this transaction and
// configuration), whereas exceeding fee caps is classified as ErrNetworkUnavailable (transient fee
// spike or misbehaving RPC node, worth retrying with backoff).
func (s *Submitter) checkFeeCaps(gasLimit uint64, fees client.GasFees) error {
	if s.gas.MaxGasLimit != 0 && gasLimit > s.gas.MaxGasLimit {
		return errors.Wrapf(ErrTransactionRejected,
			"submitter: gas limit %d exceeds configured maxGasLimit %d",
			gasLimit, s.gas.MaxGasLimit)
	}
	if fees.MaxFeePerGas == nil || fees.MaxFeePerGas.Sign() < 0 {
		return errors.Wrapf(ErrNetworkUnavailable,
			"submitter: node returned invalid maxFeePerGas %v", fees.MaxFeePerGas)
	}
	if fees.MaxPriorityFeePerGas == nil || fees.MaxPriorityFeePerGas.Sign() < 0 {
		return errors.Wrapf(ErrNetworkUnavailable,
			"submitter: node returned invalid maxPriorityFeePerGas %v", fees.MaxPriorityFeePerGas)
	}
	if fees.MaxPriorityFeePerGas.Cmp(fees.MaxFeePerGas) > 0 {
		return errors.Wrapf(ErrNetworkUnavailable,
			"submitter: suggested maxPriorityFeePerGas %s exceeds maxFeePerGas %s",
			fees.MaxPriorityFeePerGas, fees.MaxFeePerGas)
	}
	if s.maxFeePerGasCap != nil && fees.MaxFeePerGas.Cmp(s.maxFeePerGasCap) > 0 {
		return errors.Wrapf(ErrNetworkUnavailable,
			"submitter: suggested maxFeePerGas %s exceeds configured cap %s",
			fees.MaxFeePerGas, s.maxFeePerGasCap)
	}
	if s.maxPriorityFeePerGasCap != nil && fees.MaxPriorityFeePerGas.Cmp(s.maxPriorityFeePerGasCap) > 0 {
		return errors.Wrapf(ErrNetworkUnavailable,
			"submitter: suggested maxPriorityFeePerGas %s exceeds configured cap %s",
			fees.MaxPriorityFeePerGas, s.maxPriorityFeePerGasCap)
	}

	return nil
}
