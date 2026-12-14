/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package finality_test

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/finality"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/ledger/rwset"
	"github.com/hyperledger/fabric-protos-go-apiv2/ledger/rwset/kvrwset"
	"github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
)

// requestTx builds an endorser transaction that writes the token request key of txID with value
// hash in namespace tns, proposed with spec.
func requestTx(t *testing.T, txID string, hash []byte, spec *peer.ChaincodeSpec) []byte {
	t.Helper()
	key, err := (&keys.Translator{}).CreateTokenRequestKey(txID)
	require.NoError(t, err)
	results := mustMarshal(t, &rwset.TxReadWriteSet{
		DataModel: rwset.TxReadWriteSet_KV,
		NsRwset: []*rwset.NsReadWriteSet{{
			Namespace: "tns",
			Rwset:     mustMarshal(t, &kvrwset.KVRWSet{Writes: []*kvrwset.KVWrite{{Key: key, Value: hash}}}),
		}},
	})

	return txWithResults(t, txID, results, spec)
}

func txWithResults(t *testing.T, txID string, results []byte, spec *peer.ChaincodeSpec) []byte {
	t.Helper()
	sigHdr := mustMarshal(t, &common.SignatureHeader{
		Creator: mustMarshal(t, &msp.SerializedIdentity{Mspid: "Org1MSP", IdBytes: []byte("cert")}),
		Nonce:   []byte("nonce"),
	})
	resp := mustMarshal(t, &peer.ProposalResponsePayload{Extension: mustMarshal(t, &peer.ChaincodeAction{Results: results})})
	capBytes := mustMarshal(t, &peer.ChaincodeActionPayload{
		ChaincodeProposalPayload: mustMarshal(t, &peer.ChaincodeProposalPayload{Input: mustMarshal(t, &peer.ChaincodeInvocationSpec{ChaincodeSpec: spec})}),
		Action:                   &peer.ChaincodeEndorsedAction{ProposalResponsePayload: resp},
	})

	return txWithData(t, txID, mustMarshal(t, &peer.Transaction{Actions: []*peer.TransactionAction{{Header: sigHdr, Payload: capBytes}}}))
}

func txWithData(t *testing.T, txID string, data []byte) []byte {
	t.Helper()
	payload := &common.Payload{
		Header: &common.Header{
			ChannelHeader:   mustMarshal(t, &common.ChannelHeader{Type: int32(common.HeaderType_ENDORSER_TRANSACTION), ChannelId: "ch", TxId: txID}),
			SignatureHeader: mustMarshal(t, &common.SignatureHeader{Nonce: []byte("nonce")}),
		},
		Data: data,
	}

	return mustMarshal(t, &common.Envelope{Payload: mustMarshal(t, payload)})
}

func filterOf(code peer.TxValidationCode) *common.BlockMetadata {
	return &common.BlockMetadata{Metadata: [][]byte{{}, {}, {byte(code)}}} //nolint:gosec // validation codes fit a byte
}

var tccSpec = &peer.ChaincodeSpec{
	ChaincodeId: &peer.ChaincodeID{Name: "tns"},
	Input:       &peer.ChaincodeInput{Args: [][]byte{[]byte("invoke")}},
}

func junkFinalityTxs(t *testing.T) map[string][]byte {
	t.Helper()

	return map[string][]byte{
		"junk envelope": []byte("not an envelope"),
		"junk data":     txWithData(t, "tx0", []byte("not a transaction")),
		"junk results":  txWithResults(t, "tx0", []byte("not an rwset"), tccSpec),
	}
}

func newFinalityMapper() *finality.EndorserTxInfoMapper {
	return &finality.EndorserTxInfoMapper{Network: "n", KeyTranslator: &keys.Translator{}}
}

// GHSA-5v9q-94r4-qm8h: an invalid transaction that does not parse is skipped, so it cannot fail
// the block and cost the finality events of the other transactions in it.
func TestFinalityMapTxDataSkipsUnparsableInvalidTransactions(t *testing.T) {
	m := newFinalityMapper()
	for name, tx := range junkFinalityTxs(t) {
		t.Run(name, func(t *testing.T) {
			infos, err := m.MapTxData(context.Background(), tx, filterOf(peer.TxValidationCode_BAD_PAYLOAD), 1, 0)
			require.NoError(t, err)
			require.Empty(t, infos)
		})
	}
}

// A VALID transaction that does not parse is a fault, not something to skip.
func TestFinalityMapTxDataFailsOnUnparsableValidTransaction(t *testing.T) {
	m := newFinalityMapper()
	for name, tx := range junkFinalityTxs(t) {
		t.Run(name, func(t *testing.T) {
			_, err := m.MapTxData(context.Background(), tx, filterOf(peer.TxValidationCode_VALID), 1, 0)
			require.Error(t, err)
		})
	}
	t.Run("nil block metadata", func(t *testing.T) {
		_, err := m.MapTxData(context.Background(), nil, nil, 1, 0)
		require.Error(t, err)
	})
}

// An invalid token transaction that parses is still reported as invalid.
func TestFinalityMapTxDataReportsInvalidTokenTransactions(t *testing.T) {
	infos, err := newFinalityMapper().MapTxData(context.Background(), requestTx(t, "tx1", []byte("hash"), tccSpec), filterOf(peer.TxValidationCode_MVCC_READ_CONFLICT), 1, 0)
	require.NoError(t, err)
	require.Len(t, infos, 1)
	require.Equal(t, "tx1", infos["tns"].TxId)
	require.Equal(t, driver.Invalid, infos["tns"].Status)
}

// GHSA-5v9q-94r4-qm8h: Fabric does not read the chaincode id of the invocation spec, nor require
// arguments, so a VALID transaction with such a spec must be mapped.
func TestFinalityMapTxDataReadsFabricValidSpecs(t *testing.T) {
	for name, spec := range map[string]*peer.ChaincodeSpec{
		"no chaincode id": {Input: &peer.ChaincodeInput{Args: [][]byte{[]byte("invoke")}}},
		"no arguments":    {ChaincodeId: &peer.ChaincodeID{Name: "tns"}, Input: &peer.ChaincodeInput{}},
	} {
		t.Run(name, func(t *testing.T) {
			infos, err := newFinalityMapper().MapTxData(context.Background(), requestTx(t, "tx1", []byte("hash"), spec), filterOf(peer.TxValidationCode_VALID), 1, 0)
			require.NoError(t, err)
			require.Len(t, infos, 1)
			require.Equal(t, driver.Valid, infos["tns"].Status)
			require.Equal(t, []byte("hash"), infos["tns"].RequestHash)
		})
	}
}

// FuzzFinalityMapTxData feeds attacker-ordered transaction bytes to MapTxData. It must never
// panic, and a transaction that is not VALID never fails the block.
func FuzzFinalityMapTxData(f *testing.F) {
	m := newFinalityMapper()
	valid := buildEndorserTx(f)
	for _, tx := range [][]byte{valid, {}, valid[:len(valid)/2]} {
		f.Add(tx, byte(peer.TxValidationCode_VALID))
		f.Add(tx, byte(peer.TxValidationCode_BAD_PAYLOAD))
	}

	f.Fuzz(func(t *testing.T, tx []byte, code byte) {
		_, err := m.MapTxData(context.Background(), tx, filterOf(peer.TxValidationCode(code)), 1, 0)
		if peer.TxValidationCode(code) != peer.TxValidationCode_VALID {
			require.NoError(t, err)
		}
	})
}
