/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsertx_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/internal/endorsertx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"github.com/stretchr/testify/require"
)

func marshal(tb testing.TB, m proto.Message) []byte {
	tb.Helper()
	b, err := proto.Marshal(m)
	require.NoError(tb, err)

	return b
}

func txData(tb testing.TB, results []byte, spec *peer.ChaincodeSpec, actions int) []byte {
	tb.Helper()
	resp := marshal(tb, &peer.ProposalResponsePayload{Extension: marshal(tb, &peer.ChaincodeAction{Results: results})})
	capBytes := marshal(tb, &peer.ChaincodeActionPayload{
		ChaincodeProposalPayload: marshal(tb, &peer.ChaincodeProposalPayload{Input: marshal(tb, &peer.ChaincodeInvocationSpec{ChaincodeSpec: spec})}),
		Action:                   &peer.ChaincodeEndorsedAction{ProposalResponsePayload: resp},
	})
	tx := &peer.Transaction{}
	for range actions {
		tx.Actions = append(tx.Actions, &peer.TransactionAction{Payload: capBytes})
	}

	return marshal(tb, tx)
}

// Results reads the chaincode action whatever the invocation spec holds, as Fabric's committer does.
func TestResults(t *testing.T) {
	results := []byte("results")
	for name, spec := range map[string]*peer.ChaincodeSpec{
		"full spec":       {ChaincodeId: &peer.ChaincodeID{Name: "cc"}, Input: &peer.ChaincodeInput{Args: [][]byte{[]byte("f")}}},
		"no chaincode id": {Input: &peer.ChaincodeInput{Args: [][]byte{[]byte("f")}}},
		"no arguments":    {ChaincodeId: &peer.ChaincodeID{Name: "cc"}, Input: &peer.ChaincodeInput{}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := endorsertx.Results(&common.Payload{Data: txData(t, results, spec, 1)})
			require.NoError(t, err)
			require.Equal(t, results, got)
		})
	}
}

// Results rejects what Fabric's committer rejects.
func TestResultsRejectsMalformedTransactions(t *testing.T) {
	spec := &peer.ChaincodeSpec{Input: &peer.ChaincodeInput{}}
	for name, data := range map[string][]byte{
		"junk transaction": []byte("not a transaction"),
		"no action":        txData(t, nil, spec, 0),
		"two actions":      txData(t, []byte("r"), spec, 2),
		"no endorsed action": marshal(t, &peer.Transaction{Actions: []*peer.TransactionAction{{
			Payload: marshal(t, &peer.ChaincodeActionPayload{}),
		}}}),
		"no extension": marshal(t, &peer.Transaction{Actions: []*peer.TransactionAction{{
			Payload: marshal(t, &peer.ChaincodeActionPayload{Action: &peer.ChaincodeEndorsedAction{}}),
		}}}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := endorsertx.Results(&common.Payload{Data: data})
			require.Error(t, err)
		})
	}
	t.Run("nil payload", func(t *testing.T) {
		_, err := endorsertx.Results(nil)
		require.Error(t, err)
	})
}

// FuzzResults feeds attacker-ordered transaction bytes to Results. It must never panic.
func FuzzResults(f *testing.F) {
	spec := &peer.ChaincodeSpec{Input: &peer.ChaincodeInput{}}
	valid := txData(f, []byte("results"), spec, 1)
	f.Add(valid)
	f.Add([]byte{})
	f.Add(valid[:len(valid)/2])
	f.Add(txData(f, nil, spec, 0))
	f.Add(txData(f, []byte("r"), spec, 2))

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = endorsertx.Results(&common.Payload{Data: data})
	})
}
