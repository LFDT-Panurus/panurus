/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"math/big"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/abi"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	mock "github.com/LFDT-Panurus/panurus/x/token/services/network/evm/internal/mock/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/statedelta"
)

// testKey returns the well-known secp256k1 test key with the given low byte.
func testKey(low byte) *secp256k1.PrivateKey {
	raw := make([]byte, 32)
	raw[31] = low

	return secp256k1.PrivKeyFromBytes(raw)
}

func testDelta() *statedelta.StateDelta {
	var anchor, hash [32]byte
	anchor[31] = 0xA1
	hash[31] = 0x0F

	return &statedelta.StateDelta{
		Anchor:              anchor,
		TokenRequestHash:    hash,
		PublicParamsHash:    hash,
		PublicParamsVersion: 1,
	}
}

// readySubmitterClient returns a mock node that answers everything a successful submit needs.
func readySubmitterClient() *mock.EVMClient {
	evm := &mock.EVMClient{}
	evm.PendingNonceAtReturns(3, nil)
	evm.EstimateGasReturns(100_000, nil)
	evm.SuggestGasFeesReturns(client.GasFees{
		MaxFeePerGas:         big.NewInt(20_000_000_000),
		MaxPriorityFeePerGas: big.NewInt(1_000_000_000),
	}, nil)
	evm.SendRawTransactionReturns(client.Hash{}, nil)

	return evm
}

func testSubmitter(t *testing.T, evm client.EVMClient, gas GasConfig) *Submitter {
	t.Helper()
	tokenState, err := client.HexToAddress(testTokenState)
	require.NoError(t, err)
	s, err := NewSubmitter(evm, testKey(1), tokenState, big.NewInt(testChainID), gas)
	require.NoError(t, err)

	return s
}

func estimateGas() GasConfig {
	return GasConfig{Strategy: gasStrategyEstimate, Multiplier: defaultGasMultiplier}
}

// TestSubmitSendsSignedApplyStateDelta checks the whole write path: the endorsed delta is encoded as
// an applyStateDelta call, signed, and sent to the TokenState.
func TestSubmitSendsSignedApplyStateDelta(t *testing.T) {
	evm := readySubmitterClient()
	s := testSubmitter(t, evm, estimateGas())
	endorsements := [][]byte{make([]byte, 65)}

	rawTx, _, err := s.Submit(t.Context(), testDelta(), endorsements)
	require.NoError(t, err)
	require.NotEmpty(t, rawTx)

	require.Equal(t, 1, evm.SendRawTransactionCallCount())
	_, sent := evm.SendRawTransactionArgsForCall(0)
	assert.Equal(t, rawTx, sent)
	assert.Equal(t, client.TxTypeDynamicFee, rawTx[0], "the driver sends type-2 transactions")

	// the gas estimation must have been for the same calldata that gets signed
	_, msg := evm.EstimateGasArgsForCall(0)
	assert.Equal(t, abi.EncodeApplyStateDelta(testDelta(), endorsements), msg.Data)
	require.NotNil(t, msg.To)
	assert.Equal(t, s.tokenState, *msg.To)
}

// TestSubmitAppliesGasMultiplier checks the safety margin: state can change between estimation and
// execution, so the bare estimate is not enough.
func TestSubmitAppliesGasMultiplier(t *testing.T) {
	evm := readySubmitterClient()
	evm.EstimateGasReturns(100_000, nil)
	s := testSubmitter(t, evm, GasConfig{Strategy: gasStrategyEstimate, Multiplier: 1.5})

	limit, err := s.gasLimit(t.Context(), []byte{0x01})
	require.NoError(t, err)
	assert.Equal(t, uint64(150_000), limit)
}

func TestSubmitFixedGasStrategy(t *testing.T) {
	evm := readySubmitterClient()
	s := testSubmitter(t, evm, GasConfig{Strategy: gasStrategyFixed, Limit: 250_000})

	limit, err := s.gasLimit(t.Context(), []byte{0x01})
	require.NoError(t, err)
	assert.Equal(t, uint64(250_000), limit)
	assert.Zero(t, evm.EstimateGasCallCount(), "a fixed limit must not consult the node")
}

// TestSubmitDoesNotSkipTheNonceOnAFailedBroadcast is the production trap: a nonce allocated for a
// transaction the chain never took must not be lost, or every later transaction sits unmineable
// behind the gap.
//
// The assertion is on the nonce the next attempt actually gets, not on how the submitter arrived at
// it. A failed broadcast is the one step that may have reached the chain, so the manager re-reads the
// node rather than trusting its own count; when the chain never took the transaction, as here, that
// read returns the same nonce and no gap appears. The recovery direction, where the chain did take it,
// is TestNonceReReadsAfterAnAmbiguousBroadcast.
func TestSubmitDoesNotSkipTheNonceOnAFailedBroadcast(t *testing.T) {
	evm := readySubmitterClient()
	evm.SendRawTransactionReturns(client.Hash{}, errors.New("broadcast rejected"))
	s := testSubmitter(t, evm, estimateGas())

	_, _, err := s.Submit(t.Context(), testDelta(), [][]byte{make([]byte, 65)})
	require.Error(t, err)

	// The chain never took it, so its pending nonce has not moved.
	var reused uint64
	evm.SendRawTransactionReturns(client.Hash{}, nil)
	_, _, err = s.Submit(t.Context(), testDelta(), [][]byte{make([]byte, 65)})
	require.NoError(t, err)
	reused, _ = s.nonces.Cached()

	assert.Equal(t, uint64(4), reused, "the retry must consume the nonce the failed attempt held, leaving no gap")
}

// TestSubmitClassifiesARevertedEstimate covers the verdict the shared fungible bodies actually read.
//
// When the node estimates gas it executes the transaction, so an estimate that reverts is the chain
// rejecting the delta - a double spend, stale public parameters, a quorum it will not accept. Sending
// it anyway mines it with status 0 and reaches the same answer, having paid for it. The submitter has
// to report that as the permanent rejection it is, and it must not report the same way when the node
// merely failed to answer: those callers retry.
func TestSubmitClassifiesARevertedEstimate(t *testing.T) {
	reverted := errors.Wrapf(client.ErrExecutionReverted, "eth_estimateGas failed: execution reverted")

	t.Run("a reverted estimate is a permanent rejection", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.EstimateGasReturns(0, reverted)
		s := testSubmitter(t, evm, estimateGas())

		_, _, err := s.Submit(t.Context(), testDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		require.ErrorIs(t, err, ErrTransactionReverted)
		assert.Zero(t, evm.SendRawTransactionCallCount(),
			"a transaction the node has already rejected must not be paid for")
	})

	// The fungible bodies assert on this wording when they broadcast the second of two conflicting
	// transfers, so it is part of the driver's contract with them and not just a log line.
	t.Run("the message says the transaction is not valid", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.EstimateGasReturns(0, reverted)
		s := testSubmitter(t, evm, estimateGas())

		_, _, err := s.Submit(t.Context(), testDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is not valid")
	})

	t.Run("an unreachable node is not a rejection", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.EstimateGasReturns(0, errors.New("connection refused"))
		s := testSubmitter(t, evm, estimateGas())

		_, _, err := s.Submit(t.Context(), testDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrTransactionReverted,
			"a node that never judged the transaction says nothing about its validity")
		require.ErrorIs(t, err, ErrNetworkUnavailable, "the caller should retry this one")
	})

	// A node that refuses the transaction has not executed it either, so it belongs in the same
	// transient class as an unreachable one, not with the reverts.
	t.Run("a refused broadcast is transient", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.SendRawTransactionReturns(client.Hash{}, errors.New("connection reset"))
		s := testSubmitter(t, evm, estimateGas())

		_, _, err := s.Submit(t.Context(), testDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		require.ErrorIs(t, err, ErrNetworkUnavailable)
		require.NotErrorIs(t, err, ErrTransactionReverted)
	})

	// Not consuming the nonce is what makes the retry advice usable: a rejected transaction that
	// consumed a nonce locally would leave every later one stuck behind a gap.
	t.Run("a rejected transaction leaves its nonce ready to reuse", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.EstimateGasReturns(0, reverted)
		s := testSubmitter(t, evm, estimateGas())

		_, _, err := s.Submit(t.Context(), testDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		next, initialized := s.nonces.Cached()
		assert.True(t, initialized)
		assert.Equal(t, uint64(3), next, "the rejected attempt's nonce must still be next in line")
	})
}

func TestSubmitRejectsIncompleteInput(t *testing.T) {
	s := testSubmitter(t, readySubmitterClient(), estimateGas())

	t.Run("nil delta", func(t *testing.T) {
		_, _, err := s.Submit(t.Context(), nil, [][]byte{make([]byte, 65)})
		require.Error(t, err)
	})

	t.Run("no endorsements", func(t *testing.T) {
		_, _, err := s.Submit(t.Context(), testDelta(), nil)
		require.Error(t, err, "an unendorsed delta must never be broadcast")
	})
}

func TestNewSubmitterValidates(t *testing.T) {
	tokenState, err := client.HexToAddress(testTokenState)
	require.NoError(t, err)

	t.Run("nil client", func(t *testing.T) {
		_, err := NewSubmitter(nil, testKey(1), tokenState, big.NewInt(1), estimateGas())
		require.Error(t, err)
	})

	t.Run("nil key", func(t *testing.T) {
		_, err := NewSubmitter(&mock.EVMClient{}, nil, tokenState, big.NewInt(1), estimateGas())
		require.Error(t, err)
	})

	t.Run("missing chain id", func(t *testing.T) {
		_, err := NewSubmitter(&mock.EVMClient{}, testKey(1), tokenState, nil, estimateGas())
		require.Error(t, err, "an unset chain id would allow cross-chain replay")
	})
}

// TestSubmitterAddressMatchesKey checks the submitter reports the account that actually pays, derived
// from its own key.
func TestSubmitterAddressMatchesKey(t *testing.T) {
	s := testSubmitter(t, readySubmitterClient(), estimateGas())
	assert.Equal(t, "0x7e5f4552091a69125d5dfcb7b8c2659029395bdf", s.Address().Hex())
}

// TestSubmitterEnforcesFeeAndGasCaps checks that configured gas-limit and fee caps reject an
// inflated suggestion from the RPC node before signing or broadcasting.
func TestSubmitterEnforcesFeeAndGasCaps(t *testing.T) {
	t.Run("maxGasLimit", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.EstimateGasReturns(500_000, nil)
		gas := estimateGas()
		gas.MaxGasLimit = 300_000
		s := testSubmitter(t, evm, gas)

		_, _, err := s.Submit(t.Context(), sampleDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		require.ErrorIs(t, err, ErrTransactionRejected)
		assert.Contains(t, err.Error(), "maxGasLimit")
		assert.Zero(t, evm.SendRawTransactionCallCount())
	})

	t.Run("maxFeePerGasCap", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.SuggestGasFeesReturns(client.GasFees{
			MaxFeePerGas:         big.NewInt(1_000_000_000_000),
			MaxPriorityFeePerGas: big.NewInt(1),
		}, nil)
		gas := estimateGas()
		gas.MaxFeePerGasCap = "1000"
		s := testSubmitter(t, evm, gas)

		_, _, err := s.Submit(t.Context(), sampleDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		require.ErrorIs(t, err, ErrNetworkUnavailable)
		assert.Contains(t, err.Error(), "maxFeePerGas")
		assert.Zero(t, evm.SendRawTransactionCallCount())
	})

	t.Run("maxPriorityFeePerGasCap", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.SuggestGasFeesReturns(client.GasFees{
			MaxFeePerGas:         big.NewInt(500),
			MaxPriorityFeePerGas: big.NewInt(200),
		}, nil)
		gas := estimateGas()
		gas.MaxPriorityFeePerGasCap = "100"
		s := testSubmitter(t, evm, gas)

		_, _, err := s.Submit(t.Context(), sampleDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		require.ErrorIs(t, err, ErrNetworkUnavailable)
		assert.Contains(t, err.Error(), "maxPriorityFeePerGas")
		assert.Zero(t, evm.SendRawTransactionCallCount())
	})

	t.Run("negative or inverted fees rejected", func(t *testing.T) {
		evm := readySubmitterClient()
		evm.SuggestGasFeesReturns(client.GasFees{
			MaxFeePerGas:         big.NewInt(100),
			MaxPriorityFeePerGas: big.NewInt(200),
		}, nil)
		s := testSubmitter(t, evm, estimateGas())

		_, _, err := s.Submit(t.Context(), sampleDelta(), [][]byte{make([]byte, 65)})
		require.ErrorIs(t, err, ErrNetworkUnavailable)
		assert.Zero(t, evm.SendRawTransactionCallCount())
	})
}

// TestSubmitterWithKeyLoaderRejectsNilAndMismatchedKey verifies that a loader returning nil does
// not panic and a loader returning a key for a different address is rejected and zeroed.
func TestSubmitterWithKeyLoaderRejectsNilAndMismatchedKey(t *testing.T) {
	addr, err := client.HexToAddress("0x7e5f4552091a69125d5dfcb7b8c2659029395bdf")
	require.NoError(t, err)
	tokenState, err := client.HexToAddress("0x5FbDB2315678afecb367f032d93F642f64180aa3")
	require.NoError(t, err)

	t.Run("nil key returns error without panicking", func(t *testing.T) {
		evm := readySubmitterClient()
		s, err := buildSubmitterWithLoader(evm, addr, func() (*secp256k1.PrivateKey, error) {
			return nil, nil
		}, tokenState, big.NewInt(1337), estimateGas(), nil)
		require.NoError(t, err)

		_, _, err = s.Submit(t.Context(), sampleDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "nil key")
		assert.Zero(t, evm.SendRawTransactionCallCount())
	})

	t.Run("mismatched key address is rejected and zeroed", func(t *testing.T) {
		evm := readySubmitterClient()
		var wrongKey *secp256k1.PrivateKey
		s, err := buildSubmitterWithLoader(evm, addr, func() (*secp256k1.PrivateKey, error) {
			wrongKey = secp256k1.PrivKeyFromBytes([]byte{2})

			return wrongKey, nil
		}, tokenState, big.NewInt(1337), estimateGas(), nil)
		require.NoError(t, err)

		_, _, err = s.Submit(t.Context(), sampleDelta(), [][]byte{make([]byte, 65)})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected")
		assert.Zero(t, evm.SendRawTransactionCallCount())
		require.NotNil(t, wrongKey)
		assert.Equal(t, make([]byte, 32), wrongKey.Serialize(), "mismatched key must still be zeroed")
	})
}

// TestSubmitterWithKeyLoaderLoadsAndZeroesPerSign verifies that a loader-backed submitter loads a
// fresh key for each broadcast and zeroes it immediately after signing.
func TestSubmitterWithKeyLoaderLoadsAndZeroesPerSign(t *testing.T) {
	evm := readySubmitterClient()
	var loadedKeys []*secp256k1.PrivateKey
	addr, err := client.HexToAddress("0x7e5f4552091a69125d5dfcb7b8c2659029395bdf")
	require.NoError(t, err)
	tokenState, err := client.HexToAddress("0x5FbDB2315678afecb367f032d93F642f64180aa3")
	require.NoError(t, err)

	s, err := buildSubmitterWithLoader(evm, addr, func() (*secp256k1.PrivateKey, error) {
		k := secp256k1.PrivKeyFromBytes([]byte{1})
		loadedKeys = append(loadedKeys, k)

		return k, nil
	}, tokenState, big.NewInt(1337), estimateGas(), nil)
	require.NoError(t, err)

	_, _, err = s.Submit(t.Context(), sampleDelta(), [][]byte{make([]byte, 65)})
	require.NoError(t, err)
	require.Len(t, loadedKeys, 1)
	assert.Equal(t, make([]byte, 32), loadedKeys[0].Serialize(), "loaded private key must be zeroed after signing")
}
