/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package actions

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/protos-go/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/driver"
	driverv1 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestTransferAction_Validate(t *testing.T) {
	tests := []struct {
		name          string
		action        *TransferAction
		wantErr       bool
		expectedError string
	}{
		{
			name:          "",
			action:        &TransferAction{},
			wantErr:       true,
			expectedError: "invalid number of token inputs, expected at least 1",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{},
			},
			wantErr:       true,
			expectedError: "invalid number of token inputs, expected at least 1",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					nil,
				},
			},
			wantErr:       true,
			expectedError: "invalid input at index [0], empty input",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID:    nil,
						Input: nil,
					},
				},
			},
			wantErr:       true,
			expectedError: "invalid input's ID at index [0], it is empty",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID:    &token.ID{},
						Input: nil,
					},
				},
			},
			wantErr:       true,
			expectedError: "invalid input's ID at index [0], tx id is empty",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID:    &token.ID{TxId: "txid"},
						Input: nil,
					},
				},
			},
			wantErr:       true,
			expectedError: "invalid input's token at index [0], empty token",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID:    &token.ID{TxId: "txid"},
						Input: &Output{},
					},
				},
			},
			wantErr:       true,
			expectedError: "invalid input token at index [0]: token owner cannot be empty",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID: &token.ID{TxId: "txid"},
						Input: &Output{
							Owner:    []byte("owner"),
							Type:     "",
							Quantity: "",
						},
					},
				},
			},
			wantErr:       true,
			expectedError: "invalid input token at index [0]: token quantity cannot be empty",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID: &token.ID{TxId: "txid"},
						Input: &Output{
							Owner:    []byte("owner"),
							Type:     "type",
							Quantity: "",
						},
					},
				},
			},
			wantErr:       true,
			expectedError: "invalid input token at index [0]: token quantity cannot be empty",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID: &token.ID{TxId: "txid"},
						Input: &Output{
							Owner:    []byte("owner"),
							Type:     "type",
							Quantity: "11",
						},
					},
				},
				Outputs: []*Output{
					nil,
				},
			},
			wantErr:       true,
			expectedError: "invalid output at index [0], empty output",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID: &token.ID{TxId: "txid"},
						Input: &Output{
							Owner:    []byte("owner"),
							Type:     "type",
							Quantity: "11",
						},
					},
				},
				Outputs: []*Output{
					{},
				},
			},
			wantErr:       true,
			expectedError: "invalid output's type at index [0], output type is empty",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID: &token.ID{TxId: "txid"},
						Input: &Output{
							Owner:    []byte("owner"),
							Type:     "type",
							Quantity: "11",
						},
					},
				},
				Outputs: []*Output{
					{
						Type: "type",
					},
				},
			},
			wantErr:       true,
			expectedError: "invalid output's quantity at index [0], output quantity is empty",
		},
		{
			name: "",
			action: &TransferAction{
				Inputs: []*TransferActionInput{
					{
						ID: &token.ID{TxId: "txid"},
						Input: &Output{
							Owner:    []byte("owner"),
							Type:     "type",
							Quantity: "11",
						},
					},
				},
				Outputs: []*Output{
					{
						Owner:    []byte("owner"),
						Type:     "type",
						Quantity: "11",
					},
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.action.Validate()
			if tt.wantErr {
				require.Error(t, err)
				require.EqualError(t, err, tt.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestTransferAction_Serialization(t *testing.T) {
	action := &TransferAction{
		Inputs: []*TransferActionInput{
			{
				ID: &token.ID{
					TxId:  "txid",
					Index: 0,
				},
				Input: &Output{
					Owner:    []byte("owner"),
					Type:     "type",
					Quantity: "11",
				},
			},
		},
		Outputs: []*Output{
			{
				Type:     "type",
				Quantity: "11",
				Owner:    []byte("owner"),
			},
		},
		Metadata: map[string][]byte{
			"metadata": []byte("{\"foo\":\"bar\"}"),
		},
		Issuer: nil,
	}
	raw, err := action.Serialize()
	require.NoError(t, err, "failed to serialize a new transfer action")

	action2 := &TransferAction{}
	err = action2.Deserialize(raw)
	require.NoError(t, err, "failed to deserialize a new transfer action")
	assert.Equal(t, action, action2, "deserialized action is not equal to the original one")

	raw2, err := action2.Serialize()
	require.NoError(t, err, "failed to serialize a new transfer action")

	action3 := &TransferAction{}
	err = action3.Deserialize(raw2)
	require.NoError(t, err, "failed to deserialize a new transfer action")
	assert.Equal(t, action2, action3, "deserialized action is not equal to the original one")
}

func TestTransferAction_GetIssuer(t *testing.T) {
	issuerId := []byte("issuer")
	action := &TransferAction{
		Issuer: issuerId,
	}
	issuer := action.GetIssuer()
	assert.True(t, issuer.Equal(issuerId), "unexpected issuer id in TransferAction")
}

func TestTransferAction_RemainingMethods(t *testing.T) {
	action := &TransferAction{
		Inputs: []*TransferActionInput{
			{
				ID: &token.ID{
					TxId:  "txid",
					Index: 0,
				},
				Input: &Output{
					Owner:    []byte("owner"),
					Type:     "type",
					Quantity: "11",
				},
			},
		},
		Outputs: []*Output{
			{
				Type:     "type",
				Quantity: "11",
				Owner:    []byte("owner"),
			},
			{
				Type:     "type",
				Quantity: "11",
				Owner:    nil, // Redeem
			},
		},
		Metadata: map[string][]byte{
			"foo": []byte("bar"),
		},
		Issuer: []byte("issuer"),
	}

	assert.Equal(t, 1, action.NumInputs())
	assert.Equal(t, 2, action.NumOutputs())
	serOutputs, err := action.GetSerializedOutputs()
	require.NoError(t, err)
	assert.Len(t, serOutputs, 2)
	assert.Len(t, action.GetOutputs(), 2)
	assert.False(t, action.IsRedeemAt(0))
	assert.True(t, action.IsRedeemAt(1))
	assert.True(t, action.IsRedeem())
	assert.False(t, action.IsGraphHiding())
	serOutput, err := action.SerializeOutputAt(0)
	require.NoError(t, err)
	assert.NotNil(t, serOutput)
	_, err = action.SerializeOutputAt(2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to serialize output in transfer action: it does not exist")

	inputs := action.GetInputs()
	assert.Len(t, inputs, 1)
	assert.Equal(t, "txid", inputs[0].TxId)

	serInputs, err := action.GetSerializedInputs()
	require.NoError(t, err)
	assert.Len(t, serInputs, 1)
	assert.NotNil(t, serInputs[0])

	assert.Nil(t, action.GetSerialNumbers())
	assert.Equal(t, map[string][]byte{"foo": []byte("bar")}, action.GetMetadata())
	assert.Nil(t, action.ExtraSigners())

	// Test GetSerializedOutputs with nil output
	action.Outputs = append(action.Outputs, nil)
	_, err = action.GetSerializedOutputs()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot serialize transfer action outputs: nil output at index [2]")

	// Test GetSerializedInputs with nil input
	action.Inputs = append(action.Inputs, nil)
	serInputs, err = action.GetSerializedInputs()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot serialize transfer action inputs: nil input at index [1]")
	assert.Nil(t, serInputs)
}

func TestTransferAction_SerializeOutputAt_Bounds(t *testing.T) {
	action := &TransferAction{
		Outputs: []*Output{
			{Type: "type", Quantity: "11", Owner: []byte("owner")},
			nil,
		},
	}

	tests := []struct {
		name          string
		index         int
		expectedError string
	}{
		{name: "negative index", index: -1, expectedError: "index [-1] out of bounds (len=2)"},
		{name: "large negative index", index: -1 << 31, expectedError: "out of bounds (len=2)"},
		{name: "index equal to length", index: 2, expectedError: "index [2] out of bounds (len=2)"},
		{name: "index past length", index: 100, expectedError: "index [100] out of bounds (len=2)"},
		{name: "nil output entry", index: 1, expectedError: "nil output at index [1]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				raw []byte
				err error
			)
			require.NotPanics(t, func() { raw, err = action.SerializeOutputAt(tc.index) })
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.expectedError)
			assert.Nil(t, raw)
		})
	}

	// empty action
	require.NotPanics(t, func() {
		_, err := (&TransferAction{}).SerializeOutputAt(-1)
		require.Error(t, err)
		_, err = (&TransferAction{}).SerializeOutputAt(0)
		require.Error(t, err)
	})

	raw, err := action.SerializeOutputAt(0)
	require.NoError(t, err)
	assert.NotEmpty(t, raw)
}

func TestTransferAction_IsRedeemAt_Bounds(t *testing.T) {
	action := &TransferAction{
		Outputs: []*Output{
			{Type: "type", Quantity: "11", Owner: []byte("owner")},
			{Type: "type", Quantity: "11"}, // redeem
			nil,
		},
	}

	tests := []struct {
		name     string
		action   *TransferAction
		index    int
		expected bool
	}{
		{name: "empty action, index 0", action: &TransferAction{}, index: 0, expected: false},
		{name: "empty action, negative index", action: &TransferAction{}, index: -1, expected: false},
		{name: "negative index", action: action, index: -1, expected: false},
		{name: "index equal to length", action: action, index: 3, expected: false},
		{name: "index past length", action: action, index: 100, expected: false},
		{name: "nil output entry", action: action, index: 2, expected: false},
		{name: "only nil output entry", action: &TransferAction{Outputs: []*Output{nil}}, index: 0, expected: false},
		{name: "non-redeem output", action: action, index: 0, expected: false},
		{name: "redeem output", action: action, index: 1, expected: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got bool
			require.NotPanics(t, func() { got = tc.action.IsRedeemAt(tc.index) })
			assert.Equal(t, tc.expected, got)
		})
	}
}

func TestTransferAction_IsRedeem_NilOutputs(t *testing.T) {
	require.NotPanics(t, func() {
		assert.False(t, (&TransferAction{}).IsRedeem())
		assert.False(t, (&TransferAction{Outputs: []*Output{nil}}).IsRedeem())
		assert.False(t, (&TransferAction{Outputs: []*Output{nil, {Owner: []byte("owner")}}}).IsRedeem())
		assert.True(t, (&TransferAction{Outputs: []*Output{nil, {Owner: nil}}}).IsRedeem())
	})

	// deserialized action whose wire outputs are nil or carry a nil token
	raw, err := proto.Marshal(&actions.TransferAction{
		Version: ProtocolV1,
		Outputs: []*actions.TransferActionOutput{
			{Token: nil},
			{Token: &actions.Token{Owner: []byte("owner"), Type: "type", Quantity: "11"}},
		},
	})
	require.NoError(t, err)
	action := &TransferAction{}
	require.NoError(t, action.Deserialize(raw))
	require.Len(t, action.Outputs, 2)
	assert.Nil(t, action.Outputs[0])
	require.NotPanics(t, func() {
		assert.False(t, action.IsRedeem())
		assert.False(t, action.IsRedeemAt(0))
		assert.False(t, action.IsRedeemAt(1))
		_, err := action.SerializeOutputAt(0)
		require.Error(t, err)
	})
}

func TestTransferAction_GetInputs_NilInputs(t *testing.T) {
	id := &token.ID{TxId: "txid", Index: 1}
	action := &TransferAction{
		Inputs: []*TransferActionInput{
			nil,
			{ID: id},
			{ID: nil},
		},
	}
	var inputs []*token.ID
	require.NotPanics(t, func() { inputs = action.GetInputs() })
	require.Len(t, inputs, 3)
	assert.Nil(t, inputs[0])
	assert.Equal(t, id, inputs[1])
	assert.Nil(t, inputs[2])

	require.NotPanics(t, func() { inputs = (&TransferAction{}).GetInputs() })
	assert.Empty(t, inputs)
}

func TestTransferAction_GetSerializedInputs_NilEntries(t *testing.T) {
	validInput := &TransferActionInput{
		ID:    &token.ID{TxId: "txid", Index: 0},
		Input: &Output{Owner: []byte("owner"), Type: "type", Quantity: "11"},
	}

	tests := []struct {
		name          string
		inputs        []*TransferActionInput
		expectedError string
	}{
		{
			name:          "nil input",
			inputs:        []*TransferActionInput{validInput, nil},
			expectedError: "cannot serialize transfer action inputs: nil input at index [1]",
		},
		{
			name:          "nil token in input",
			inputs:        []*TransferActionInput{{ID: &token.ID{TxId: "txid"}, Input: nil}},
			expectedError: "cannot serialize transfer action inputs: nil token in input at index [0]",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			action := &TransferAction{Inputs: tc.inputs}
			var (
				res [][]byte
				err error
			)
			require.NotPanics(t, func() { res, err = action.GetSerializedInputs() })
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.expectedError)
			assert.Nil(t, res)
		})
	}

	// deserialized action whose wire inputs are nil or omit the token
	for _, wireInputs := range [][]*actions.TransferActionInput{
		{nil},
		{{TokenId: &driverv1.TokenID{TxId: "txid", Index: 0}}},
		{{}},
	} {
		raw, err := proto.Marshal(&actions.TransferAction{
			Version: ProtocolV1,
			Inputs:  wireInputs,
		})
		require.NoError(t, err)
		action := &TransferAction{}
		require.NoError(t, action.Deserialize(raw))
		require.NotPanics(t, func() {
			_ = action.GetInputs()
			res, err := action.GetSerializedInputs()
			require.Error(t, err)
			assert.Nil(t, res)
		})
	}

	// valid inputs serialize without error
	res, err := (&TransferAction{Inputs: []*TransferActionInput{validInput}}).GetSerializedInputs()
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.NotEmpty(t, res[0])
}

func TestTransferActionInput_FromProtos(t *testing.T) {
	t.Run("nil input", func(t *testing.T) {
		in := &TransferActionInput{}
		var err error
		require.NotPanics(t, func() { err = in.FromProtos(nil) })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "nil input")
	})

	t.Run("reused input clears stale fields", func(t *testing.T) {
		in := &TransferActionInput{
			ID:    &token.ID{TxId: "stale", Index: 7},
			Input: &Output{Owner: []byte("stale"), Type: "stale", Quantity: "1"},
		}
		require.NoError(t, in.FromProtos(&actions.TransferActionInput{}))
		assert.Nil(t, in.ID)
		assert.Nil(t, in.Input)
	})

	t.Run("populates fields", func(t *testing.T) {
		in := &TransferActionInput{}
		require.NoError(t, in.FromProtos(&actions.TransferActionInput{
			TokenId: &driverv1.TokenID{TxId: "txid", Index: 3},
			Input:   &actions.Token{Owner: []byte("owner"), Type: "type", Quantity: "11"},
		}))
		assert.Equal(t, &token.ID{TxId: "txid", Index: 3}, in.ID)
		assert.Equal(t, &Output{Owner: []byte("owner"), Type: "type", Quantity: "11"}, in.Input)
	})
}

func TestTransferAction_DeserializeError(t *testing.T) {
	action := &TransferAction{}

	// Invalid bytes
	err := action.Deserialize([]byte("invalid"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to deserialize transfer action")

	// Version mismatch
	invalidVersionAction := &actions.TransferAction{
		Version: 0,
	}
	raw, err := proto.Marshal(invalidVersionAction)
	require.NoError(t, err)
	err = action.Deserialize(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid transfer version, expected [1], got [0]")

	// Nil output in proto
	nilOutputAction := &actions.TransferAction{
		Version: ProtocolV1,
		Outputs: []*actions.TransferActionOutput{
			nil,
			{Token: nil},
		},
	}
	raw, err = proto.Marshal(nilOutputAction)
	require.NoError(t, err)
	err = action.Deserialize(raw)
	require.NoError(t, err)
	assert.Len(t, action.Outputs, 2)
	assert.Nil(t, action.Outputs[0])
	assert.Nil(t, action.Outputs[1])
}

func TestTransferAction_MatchMetadata(t *testing.T) {
	owner0 := driver.Identity("owner0")
	owner1 := driver.Identity("owner1")
	other := driver.Identity("other")
	id0 := &token.ID{TxId: "tx0", Index: 0}
	id1 := &token.ID{TxId: "tx1", Index: 0}

	action := &TransferAction{
		Inputs: []*TransferActionInput{
			{ID: id0, Input: &Output{Owner: owner0, Type: "USD", Quantity: "10"}},
			{ID: id1, Input: &Output{Owner: owner1, Type: "USD", Quantity: "20"}},
		},
		Outputs: []*Output{{Owner: other, Type: "USD", Quantity: "30"}},
	}

	// Honest senders match.
	honest := &driver.TransferMetadata{
		Inputs: []*driver.TransferInputMetadata{
			{TokenID: id0, Senders: []*driver.AuditableIdentity{{Identity: owner0}}},
			{TokenID: id1, Senders: []*driver.AuditableIdentity{{Identity: owner1}}},
		},
		Outputs: []*driver.TransferOutputMetadata{{}},
	}
	require.NoError(t, honest.Match(action))

	// Filtered copy (all senders absent) is accepted by Match.
	filtered := &driver.TransferMetadata{
		Inputs:  []*driver.TransferInputMetadata{{}, {}},
		Outputs: []*driver.TransferOutputMetadata{{}},
	}
	require.NoError(t, filtered.Match(action))

	// Forged sender on input 1 is rejected.
	forged := &driver.TransferMetadata{
		Inputs: []*driver.TransferInputMetadata{
			{TokenID: id0, Senders: []*driver.AuditableIdentity{{Identity: owner0}}},
			{TokenID: id1, Senders: []*driver.AuditableIdentity{{Identity: other}}},
		},
		Outputs: []*driver.TransferOutputMetadata{{}},
	}
	err := forged.Match(action)
	require.ErrorContains(t, err, "sender identity at index [1] does not match token owner")

	// Multiple senders on input 0 is rejected.
	multi := &driver.TransferMetadata{
		Inputs: []*driver.TransferInputMetadata{
			{TokenID: id0, Senders: []*driver.AuditableIdentity{{Identity: owner0}, {Identity: other}}},
			{TokenID: id1, Senders: []*driver.AuditableIdentity{{Identity: owner1}}},
		},
		Outputs: []*driver.TransferOutputMetadata{{}},
	}
	err = multi.Match(action)
	require.ErrorContains(t, err, "input metadata at index [0] must have exactly one sender, found [2]")

	// Nil sender entry is rejected.
	nilSender := &driver.TransferMetadata{
		Inputs: []*driver.TransferInputMetadata{
			{TokenID: id0, Senders: []*driver.AuditableIdentity{nil}},
			{TokenID: id1, Senders: []*driver.AuditableIdentity{{Identity: owner1}}},
		},
		Outputs: []*driver.TransferOutputMetadata{{}},
	}
	err = nilSender.Match(action)
	require.ErrorContains(t, err, "sender at index [0] is nil")

	// GetInputOwners handles nil inputs and returns each input's owner.
	assert.Equal(t, []driver.Identity{owner0, owner1}, action.GetInputOwners())
	nilInputAction := &TransferAction{Inputs: []*TransferActionInput{nil, {ID: id0}}}
	assert.Equal(t, []driver.Identity{nil, nil}, nilInputAction.GetInputOwners())
}
