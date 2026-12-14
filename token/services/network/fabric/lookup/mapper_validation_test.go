/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package lookup

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/ledger/rwset"
	"github.com/hyperledger/fabric-protos-go-apiv2/ledger/rwset/kvrwset"
	"github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
)

func marshalMsg(tb testing.TB, m proto.Message) []byte {
	tb.Helper()
	b, err := proto.Marshal(m)
	require.NoError(tb, err)

	return b
}

// unendorsedEnvelope builds an endorser transaction with no endorsements that writes key=value in ns.
func unendorsedEnvelope(tb testing.TB, txID, ns, key string, value []byte) []byte {
	tb.Helper()

	return envelopeWithResults(tb, txID, ns, writeResults(tb, ns, key, value))
}

// writeResults returns the serialized rwset of a transaction that writes key=value in ns.
func writeResults(tb testing.TB, ns, key string, value []byte) []byte {
	tb.Helper()
	nsRWSet := marshalMsg(tb, &kvrwset.KVRWSet{Writes: []*kvrwset.KVWrite{{Key: key, Value: value}}})

	return marshalMsg(tb, &rwset.TxReadWriteSet{
		DataModel: rwset.TxReadWriteSet_KV,
		NsRwset:   []*rwset.NsReadWriteSet{{Namespace: ns, Rwset: nsRWSet}},
	})
}

// envelopeWithResults builds an endorser transaction with no endorsements whose chaincode action
// carries the passed results.
func envelopeWithResults(tb testing.TB, txID, ns string, rwsetBytes []byte) []byte {
	tb.Helper()

	return envelopeWithSpec(tb, txID, rwsetBytes, &peer.ChaincodeSpec{
		ChaincodeId: &peer.ChaincodeID{Name: ns, Version: "1.0"},
		Input:       &peer.ChaincodeInput{Args: [][]byte{[]byte("invoke")}},
	})
}

// envelopeWithSpec builds an endorser transaction with no endorsements whose proposal carries
// the passed chaincode spec and whose chaincode action carries the passed results.
func envelopeWithSpec(tb testing.TB, txID string, rwsetBytes []byte, chaincodeSpec *peer.ChaincodeSpec) []byte {
	tb.Helper()
	resp := marshalMsg(tb, &peer.ProposalResponsePayload{Extension: marshalMsg(tb, &peer.ChaincodeAction{Results: rwsetBytes})})
	spec := marshalMsg(tb, &peer.ChaincodeInvocationSpec{ChaincodeSpec: chaincodeSpec})
	capBytes := marshalMsg(tb, &peer.ChaincodeActionPayload{
		ChaincodeProposalPayload: marshalMsg(tb, &peer.ChaincodeProposalPayload{Input: spec}),
		Action:                   &peer.ChaincodeEndorsedAction{ProposalResponsePayload: resp, Endorsements: []*peer.Endorsement{}},
	})
	sigHdr := marshalMsg(tb, &common.SignatureHeader{
		Creator: marshalMsg(tb, &msp.SerializedIdentity{Mspid: "Org2MSP", IdBytes: []byte("writer")}),
		Nonce:   []byte("nonce"),
	})
	txBytes := marshalMsg(tb, &peer.Transaction{Actions: []*peer.TransactionAction{{Header: sigHdr, Payload: capBytes}}})

	return envelopeWithData(tb, txID, txBytes)
}

// envelopeWithData builds an endorser transaction envelope whose payload data is data.
func envelopeWithData(tb testing.TB, txID string, txBytes []byte) []byte {
	tb.Helper()
	sigHdr := marshalMsg(tb, &common.SignatureHeader{
		Creator: marshalMsg(tb, &msp.SerializedIdentity{Mspid: "Org2MSP", IdBytes: []byte("writer")}),
		Nonce:   []byte("nonce"),
	})
	payload := &common.Payload{
		Header: &common.Header{
			ChannelHeader:   marshalMsg(tb, &common.ChannelHeader{Type: int32(common.HeaderType_ENDORSER_TRANSACTION), ChannelId: "ch", TxId: txID}),
			SignatureHeader: sigHdr,
		},
		Data: txBytes,
	}

	return marshalMsg(tb, &common.Envelope{Payload: marshalMsg(tb, payload)})
}

func filterMD(code peer.TxValidationCode) *common.BlockMetadata {
	return &common.BlockMetadata{Metadata: [][]byte{{}, {}, {byte(code)}}} //nolint:gosec // validation codes fit a byte
}

func newSetupMapper(tb testing.TB) (*endorserTxInfoMapper, string) {
	tb.Helper()
	kt := &keys.Translator{}
	setupKey, err := kt.CreateSetupKey()
	require.NoError(tb, err)
	prefix, err := kt.TransferActionMetadataKeyPrefix()
	require.NoError(tb, err)

	return &endorserTxInfoMapper{prefixes: []string{prefix, setupKey}}, setupKey
}

// GHSA-5v9q-94r4-qm8h: only the writes of a VALID transaction are emitted.
func TestMapTxDataDropsInvalidTransactions(t *testing.T) {
	m, setupKey := newSetupMapper(t)
	env := unendorsedEnvelope(t, "tx1", "tns", setupKey, []byte("pp"))

	t.Run("VALID is emitted", func(t *testing.T) {
		infos, err := m.MapTxData(context.Background(), env, filterMD(peer.TxValidationCode_VALID), 1, 0)
		require.NoError(t, err)
		require.Contains(t, infos, "tns/"+setupKey)
	})

	for code := range peer.TxValidationCode_name {
		if peer.TxValidationCode(code) == peer.TxValidationCode_VALID {
			continue
		}
		t.Run(peer.TxValidationCode(code).String(), func(t *testing.T) {
			infos, err := m.MapTxData(context.Background(), env, filterMD(peer.TxValidationCode(code)), 1, 0)
			require.NoError(t, err)
			require.Empty(t, infos)
		})
	}
}

// The verdict of the right transaction is read: a VALID neighbour must not vouch for an invalid one.
func TestMapTxDataReadsTheVerdictAtTxNum(t *testing.T) {
	m, setupKey := newSetupMapper(t)
	env := unendorsedEnvelope(t, "tx1", "tns", setupKey, []byte("pp"))
	md := &common.BlockMetadata{Metadata: [][]byte{{}, {}, {byte(peer.TxValidationCode_VALID), byte(peer.TxValidationCode_ENDORSEMENT_POLICY_FAILURE)}}}

	infos, err := m.MapTxData(context.Background(), env, md, 1, 0)
	require.NoError(t, err)
	require.Len(t, infos, 1)

	infos, err = m.MapTxData(context.Background(), env, md, 1, 1)
	require.NoError(t, err)
	require.Empty(t, infos)
}

// A missing verdict is an error, never an implicit VALID.
func TestMapTxDataFailsWithoutVerdict(t *testing.T) {
	m, setupKey := newSetupMapper(t)
	env := unendorsedEnvelope(t, "tx1", "tns", setupKey, []byte("pp"))

	_, err := m.MapTxData(context.Background(), env, filterMD(peer.TxValidationCode_VALID), 1, 7)
	require.Error(t, err, "txNum beyond the filter")

	_, err = m.MapTxData(context.Background(), env, &common.BlockMetadata{Metadata: [][]byte{{}, {}}}, 1, 0)
	require.Error(t, err, "no TRANSACTIONS_FILTER entry")
}

// junkTxs are transactions a channel writer can order and a peer marks invalid, but that do not
// parse: the envelope, the transaction data, or the rwset results are not what they claim to be.
func junkTxs(t *testing.T) map[string][]byte {
	t.Helper()

	return map[string][]byte{
		"junk envelope": []byte("not an envelope"),
		"junk data":     envelopeWithData(t, "tx0", []byte("not a transaction")),
		"junk results":  envelopeWithResults(t, "tx0", "tns", []byte("not an rwset")),
	}
}

// GHSA-5v9q-94r4-qm8h: an invalid transaction is skipped before it is parsed, so one that does not
// parse cannot fail the block it is in.
func TestMapTxDataSkipsUnparsableInvalidTransactions(t *testing.T) {
	m, _ := newSetupMapper(t)
	for name, tx := range junkTxs(t) {
		for _, code := range []peer.TxValidationCode{peer.TxValidationCode_BAD_PAYLOAD, peer.TxValidationCode_INVALID_OTHER_REASON, peer.TxValidationCode_MVCC_READ_CONFLICT} {
			t.Run(name+"/"+code.String(), func(t *testing.T) {
				infos, err := m.MapTxData(context.Background(), tx, filterMD(code), 1, 0)
				require.NoError(t, err)
				require.Empty(t, infos)
			})
		}
	}
}

// A VALID transaction that does not parse is a fault, not something to skip.
func TestMapTxDataFailsOnUnparsableValidTransaction(t *testing.T) {
	m, _ := newSetupMapper(t)
	for name, tx := range junkTxs(t) {
		t.Run(name, func(t *testing.T) {
			_, err := m.MapTxData(context.Background(), tx, filterMD(peer.TxValidationCode_VALID), 1, 0)
			require.Error(t, err)
		})
	}
	t.Run("nil block metadata", func(t *testing.T) {
		_, err := m.MapTxData(context.Background(), nil, nil, 1, 0)
		require.Error(t, err)
	})
}

// GHSA-5v9q-94r4-qm8h: Fabric's endorser and committer do not read the chaincode id of the
// invocation spec, nor require arguments (core/endorser/msgvalidation.go UnpackProposal,
// core/common/validation/msgvalidation.go validateEndorserTransaction). A VALID transaction with
// such a spec must be mapped, not fail the block.
func TestMapTxDataReadsFabricValidSpecs(t *testing.T) {
	m, setupKey := newSetupMapper(t)
	results := writeResults(t, "tns", setupKey, []byte("pp"))
	for name, spec := range map[string]*peer.ChaincodeSpec{
		"no chaincode id": {Input: &peer.ChaincodeInput{Args: [][]byte{[]byte("invoke"), []byte("request")}}},
		"no arguments":    {ChaincodeId: &peer.ChaincodeID{Name: "tns"}, Input: &peer.ChaincodeInput{}},
	} {
		t.Run(name, func(t *testing.T) {
			infos, err := m.MapTxData(context.Background(), envelopeWithSpec(t, "tx1", results, spec), filterMD(peer.TxValidationCode_VALID), 1, 0)
			require.NoError(t, err)
			require.Contains(t, infos, "tns/"+setupKey)
			require.Equal(t, []byte("pp"), infos["tns/"+setupKey].Value)
		})
	}
}
