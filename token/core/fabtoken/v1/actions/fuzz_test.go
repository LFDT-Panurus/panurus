/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package actions

import (
	"math"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/protos-go/v1/actions"
	driverv1 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/require"
)

// maxFuzzActionBytes bounds the size of the fuzzed inputs to keep each iteration fast.
const maxFuzzActionBytes = 64 << 10

// fuzzIndices are the indices probed on every fuzzed action, including out-of-bounds ones.
var fuzzIndices = []int{math.MinInt, -1, 0, 1, 2, math.MaxInt}

// FuzzTransferActionDeserializeNoPanic fuzzes TransferAction.Deserialize with arbitrary bytes and,
// on success, calls every accessor without calling Validate first: callers may inspect a
// deserialized action before (or without) validating it, so none of them may panic.
func FuzzTransferActionDeserializeNoPanic(f *testing.F) {
	valid := &TransferAction{
		Inputs: []*TransferActionInput{
			{
				ID:    &token.ID{TxId: "txid", Index: 0},
				Input: &Output{Owner: []byte("owner"), Type: "type", Quantity: "11"},
			},
		},
		Outputs: []*Output{
			{Owner: []byte("owner"), Type: "type", Quantity: "11"},
			{Type: "type", Quantity: "11"}, // redeem
		},
		Metadata: map[string][]byte{"key": []byte("value")},
		Issuer:   []byte("issuer"),
	}
	raw, err := valid.Serialize()
	require.NoError(f, err)
	f.Add(raw)
	f.Add([]byte{})
	f.Add([]byte("malformed"))
	f.Add(raw[:len(raw)/2])

	// wire actions with empty inputs and outputs, as produced by nil or token-less entries
	malformed, err := proto.Marshal(&actions.TransferAction{
		Version: ProtocolV1,
		Inputs: []*actions.TransferActionInput{
			{},
			{TokenId: &driverv1.TokenID{TxId: "txid"}},
			{Input: &actions.Token{Type: "type", Quantity: "11"}},
		},
		Outputs: []*actions.TransferActionOutput{
			{},
			{Token: &actions.Token{Type: "type", Quantity: "11"}},
		},
	})
	require.NoError(f, err)
	f.Add(malformed)

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzActionBytes {
			t.Skip()
		}
		require.NotPanics(t, func() {
			action := &TransferAction{}
			if err := action.Deserialize(raw); err != nil {
				return
			}
			_ = action.NumInputs()
			_ = action.NumOutputs()
			_ = action.GetInputs()
			_, _ = action.GetSerializedInputs()
			_, _ = action.GetSerializedOutputs()
			_ = action.GetOutputs()
			_ = action.IsRedeem()
			_ = action.IsGraphHiding()
			_ = action.GetSerialNumbers()
			_ = action.GetMetadata()
			_ = action.GetIssuer()
			_ = action.ExtraSigners()
			for _, index := range fuzzIndices {
				_ = action.IsRedeemAt(index)
				_, _ = action.SerializeOutputAt(index)
			}
			_, _ = action.Serialize()
			_ = action.Validate()
		})
	})
}

// FuzzIssueActionDeserializeNoPanic fuzzes IssueAction.Deserialize with arbitrary bytes and, on
// success, calls every accessor without calling Validate first.
func FuzzIssueActionDeserializeNoPanic(f *testing.F) {
	valid := &IssueAction{
		Issuer: []byte("issuer"),
		Outputs: []*Output{
			{Owner: []byte("owner"), Type: "type", Quantity: "11"},
		},
		Metadata: map[string][]byte{"key": []byte("value")},
	}
	raw, err := valid.Serialize()
	require.NoError(f, err)
	f.Add(raw)
	f.Add([]byte{})
	f.Add([]byte("malformed"))
	f.Add(raw[:len(raw)/2])

	// wire action with a token-less output
	malformed, err := proto.Marshal(&actions.IssueAction{
		Version: ProtocolV1,
		Outputs: []*actions.IssueActionOutput{{}},
	})
	require.NoError(f, err)
	f.Add(malformed)

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzActionBytes {
			t.Skip()
		}
		require.NotPanics(t, func() {
			action := &IssueAction{}
			if err := action.Deserialize(raw); err != nil {
				return
			}
			_ = action.NumInputs()
			_ = action.NumOutputs()
			_ = action.GetInputs()
			_, _ = action.GetSerializedInputs()
			_, _ = action.GetSerializedOutputs()
			_ = action.GetOutputs()
			_ = action.GetSerialNumbers()
			_ = action.IsAnonymous()
			_ = action.IsGraphHiding()
			_ = action.GetIssuer()
			_ = action.GetMetadata()
			_ = action.ExtraSigners()
			_, _ = action.Serialize()
			_ = action.Validate()
		})
	})
}

// FuzzOutputDeserializeNoPanic fuzzes Output.Deserialize with arbitrary bytes and, on success,
// calls the Output accessors and re-serializes it.
func FuzzOutputDeserializeNoPanic(f *testing.F) {
	raw, err := (&Output{Owner: []byte("owner"), Type: "type", Quantity: "11"}).Serialize()
	require.NoError(f, err)
	f.Add(raw)
	f.Add([]byte{})
	f.Add([]byte("malformed"))
	f.Add(raw[:len(raw)/2])

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzActionBytes {
			t.Skip()
		}
		require.NotPanics(t, func() {
			output := &Output{}
			if err := output.Deserialize(raw); err != nil {
				return
			}
			_ = output.IsRedeem()
			_ = output.GetOwner()
			_ = output.Validate(true)
			_ = output.Validate(false)
			_, _ = output.Serialize()
		})
	})
}

// FuzzOutputMetadataDeserializeNoPanic fuzzes OutputMetadata.Deserialize with arbitrary bytes and,
// on success, re-serializes it.
func FuzzOutputMetadataDeserializeNoPanic(f *testing.F) {
	raw, err := (&OutputMetadata{Issuer: []byte("issuer")}).Serialize()
	require.NoError(f, err)
	f.Add(raw)
	f.Add([]byte{})
	f.Add([]byte("malformed"))
	f.Add(raw[:len(raw)/2])

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzActionBytes {
			t.Skip()
		}
		require.NotPanics(t, func() {
			metadata := &OutputMetadata{}
			if err := metadata.Deserialize(raw); err != nil {
				return
			}
			_, _ = metadata.Serialize()
		})
	})
}
