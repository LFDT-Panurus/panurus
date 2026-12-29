/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package asn1fast

import (
	"bytes"
	"encoding/asn1"
	"fmt"
	"math"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFastMarshalTokenRequestForSigning_Compatibility verifies that the fast marshaller
// produces identical output to encoding/asn1 for TokenRequest structures with typed actions
func TestFastMarshalTokenRequestForSigning_Compatibility(t *testing.T) {
	testCases := []struct {
		name    string
		actions []*Action
	}{
		{
			name:    "Empty",
			actions: []*Action{},
		},
		{
			name: "Single issue",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		},
		{
			name: "Single transfer",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
			},
		},
		{
			name: "Multiple issues then transfers",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue2")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer2")},
			},
		},
		{
			name: "Mixed order: issue, transfer, issue, transfer",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue2")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer2")},
			},
		},
		{
			name: "Large data",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: make([]byte, 1000)},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: make([]byte, 2000)},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: make([]byte, 1500)},
			},
		},
		{
			name: "Many small items",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("a")},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("b")},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("c")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("1")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("2")},
			},
		},
		{
			name: "Empty byte slices",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte{}},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte{}},
			},
		},
		{
			name: "Binary data",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte{0x00, 0x01, 0x02, 0xFF}},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte{0xDE, 0xAD, 0xBE, 0xEF}},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte{0x12, 0x34, 0x56, 0x78}},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Fast marshaller output
			fastResult, err := MarshalTokenRequestForSigning(tc.actions)
			require.NoError(t, err)

			// Standard ASN.1 marshaller output
			type typedAction struct {
				Type int
				Data []byte
			}
			type tokenRequestForSigning struct {
				Actions []typedAction
			}

			// Convert Action to ASN.1 structure
			asn1Actions := make([]typedAction, len(tc.actions))
			for i, action := range tc.actions {
				// Map protobuf enum to ASN.1 integer
				var actionType int
				switch action.Type {
				case request.ActionType_ACTION_TYPE_ISSUE:
					actionType = 0
				case request.ActionType_ACTION_TYPE_TRANSFER:
					actionType = 1
				default:
					actionType = 0
				}
				asn1Actions[i] = typedAction{
					Type: actionType,
					Data: action.Raw,
				}
			}

			stdResult, err := asn1.Marshal(tokenRequestForSigning{
				Actions: asn1Actions,
			})
			require.NoError(t, err)

			// Results must be identical
			assert.Equal(t, stdResult, fastResult, "Fast marshaller output must match standard ASN.1")
		})
	}
}

// TestFastMarshalSignatureMessageV1_Compatibility verifies that the fast marshaller
// produces identical output to encoding/asn1 for SignatureMessage structures
func TestFastMarshalSignatureMessageV1_Compatibility(t *testing.T) {
	testCases := []struct {
		name    string
		request []byte
		anchor  []byte
	}{
		{
			name:    "Small data",
			request: []byte("request"),
			anchor:  []byte("anchor"),
		},
		{
			name:    "Empty request",
			request: []byte{},
			anchor:  []byte("anchor"),
		},
		{
			name:    "Large request",
			request: make([]byte, 5000),
			anchor:  []byte("anchor"),
		},
		{
			name:    "Large anchor",
			request: []byte("request"),
			anchor:  make([]byte, 128),
		},
		{
			name:    "Binary data",
			request: []byte{0x00, 0x01, 0x02, 0xFF, 0xDE, 0xAD, 0xBE, 0xEF},
			anchor:  []byte{0x12, 0x34, 0x56, 0x78, 0x9A, 0xBC, 0xDE, 0xF0},
		},
		{
			name:    "Length requiring 2-byte encoding",
			request: make([]byte, 200),
			anchor:  []byte("anchor"),
		},
		{
			name:    "Length requiring 3-byte encoding",
			request: make([]byte, 70000),
			anchor:  []byte("anchor"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Fast marshaller output
			fastResult, err := MarshalSignatureMessageV1(tc.request, tc.anchor)
			require.NoError(t, err)

			// Standard ASN.1 marshaller output
			type signatureMessage struct {
				Request []byte
				Anchor  []byte
			}
			stdResult, err := asn1.Marshal(signatureMessage{
				Request: tc.request,
				Anchor:  tc.anchor,
			})
			require.NoError(t, err)

			// Results must be identical
			assert.Equal(t, stdResult, fastResult, "Fast marshaller output must match standard ASN.1")
		})
	}
}

// TestFastMarshalTokenRequestForSigning_EdgeCases tests edge cases and boundary conditions
func TestFastMarshalTokenRequestForSigning_EdgeCases(t *testing.T) {
	t.Run("Nil slices", func(t *testing.T) {
		fast, err := MarshalTokenRequestForSigning(nil)
		require.NoError(t, err)

		type typedAction struct {
			Type int
			Data []byte
		}
		type tokenRequestForSigning struct {
			Actions []typedAction
		}
		std, err := asn1.Marshal(tokenRequestForSigning{})
		require.NoError(t, err)

		assert.Equal(t, std, fast)
	})

	t.Run("127-byte data (short form boundary)", func(t *testing.T) {
		data := make([]byte, 127)
		actions := []*Action{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: data},
		}
		fast, err := MarshalTokenRequestForSigning(actions)
		require.NoError(t, err)

		type typedAction struct {
			Type int
			Data []byte
		}
		type tokenRequestForSigning struct {
			Actions []typedAction
		}
		std, err := asn1.Marshal(tokenRequestForSigning{
			Actions: []typedAction{{Type: 0, Data: data}},
		})
		require.NoError(t, err)

		assert.Equal(t, std, fast)
	})

	t.Run("128-byte data (long form boundary)", func(t *testing.T) {
		data := make([]byte, 128)
		actions := []*Action{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: data},
		}
		fast, err := MarshalTokenRequestForSigning(actions)
		require.NoError(t, err)

		type typedAction struct {
			Type int
			Data []byte
		}
		type tokenRequestForSigning struct {
			Actions []typedAction
		}
		std, err := asn1.Marshal(tokenRequestForSigning{
			Actions: []typedAction{{Type: 0, Data: data}},
		})
		require.NoError(t, err)

		assert.Equal(t, std, fast)
	})
}

// TestEncodedLength verifies the length encoding calculation
func TestEncodedLength(t *testing.T) {
	testCases := []struct {
		length   int
		expected int
	}{
		{0, 1},        // Short form
		{127, 1},      // Short form max
		{128, 2},      // Long form 1 byte
		{255, 2},      // Long form 1 byte max
		{256, 3},      // Long form 2 bytes
		{65535, 3},    // Long form 2 bytes max
		{65536, 4},    // Long form 3 bytes
		{16777215, 4}, // Long form 3 bytes max
		{16777216, 5}, // Long form 4 bytes
	}

	for _, tc := range testCases {
		// #nosec G115 -- tc.length is a test value, converting to string for test name
		t.Run(fmt.Sprintf("length_%d", tc.length), func(t *testing.T) {
			result := encodedLength(tc.length)
			assert.Equal(t, tc.expected, result)
		})
	}
}

// TestAppendLength verifies the length encoding implementation
func TestAppendLength(t *testing.T) {
	testCases := []struct {
		name     string
		length   int
		expected []byte
	}{
		{"Zero", 0, []byte{0x00}},
		{"Short form max", 127, []byte{0x7F}},
		{"Long form 1 byte", 128, []byte{0x81, 0x80}},
		{"Long form 1 byte max", 255, []byte{0x81, 0xFF}},
		{"Long form 2 bytes", 256, []byte{0x82, 0x01, 0x00}},
		{"Long form 2 bytes max", 65535, []byte{0x82, 0xFF, 0xFF}},
		{"Long form 3 bytes", 65536, []byte{0x83, 0x01, 0x00, 0x00}},
		{"Long form 4 bytes", 16777216, []byte{0x84, 0x01, 0x00, 0x00, 0x00}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := appendLength(nil, tc.length)
			assert.Equal(t, tc.expected, result)
		})
	}
}

// TestFastMarshalRoundTrip verifies that fast-marshalled data can be unmarshalled correctly
func TestFastMarshalRoundTrip(t *testing.T) {
	actions := []*Action{
		{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
		{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue2")},
		{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
	}

	// Fast marshal
	marshalled, err := MarshalTokenRequestForSigning(actions)
	require.NoError(t, err)

	// Unmarshal using standard ASN.1
	type typedAction struct {
		Type int
		Data []byte
	}
	type tokenRequestForSigning struct {
		Actions []typedAction
	}
	var unmarshalled tokenRequestForSigning
	_, err = asn1.Unmarshal(marshalled, &unmarshalled)
	require.NoError(t, err)

	// Verify data integrity
	require.Len(t, actions, len(unmarshalled.Actions))
	for i, action := range actions {
		var expectedType int
		switch action.Type {
		case request.ActionType_ACTION_TYPE_ISSUE:
			expectedType = 0
		case request.ActionType_ACTION_TYPE_TRANSFER:
			expectedType = 1
		}
		assert.Equal(t, expectedType, unmarshalled.Actions[i].Type)
		assert.Equal(t, action.Raw, unmarshalled.Actions[i].Data)
	}
}

// TestFastMarshalSignatureMessageRoundTrip verifies round-trip compatibility
func TestFastMarshalSignatureMessageRoundTrip(t *testing.T) {
	request := []byte("request-data")
	anchor := []byte("anchor-data")

	// Fast marshal
	marshalled, err := MarshalSignatureMessageV1(request, anchor)
	require.NoError(t, err)

	// Unmarshal using standard ASN.1
	type signatureMessage struct {
		Request []byte
		Anchor  []byte
	}
	var unmarshalled signatureMessage
	_, err = asn1.Unmarshal(marshalled, &unmarshalled)
	require.NoError(t, err)

	// Verify data integrity
	assert.Equal(t, request, unmarshalled.Request)
	assert.Equal(t, anchor, unmarshalled.Anchor)
}

// TestFastMarshalDeterministic verifies that fast marshaller is deterministic
func TestFastMarshalDeterministic(t *testing.T) {
	actions := []*Action{
		{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
		{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue2")},
		{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
	}

	// Marshal multiple times
	result1, err := MarshalTokenRequestForSigning(actions)
	require.NoError(t, err)

	result2, err := MarshalTokenRequestForSigning(actions)
	require.NoError(t, err)

	result3, err := MarshalTokenRequestForSigning(actions)
	require.NoError(t, err)

	// All results must be identical
	assert.True(t, bytes.Equal(result1, result2))
	assert.True(t, bytes.Equal(result2, result3))
}

// TestMarshalSignatureMessageV1FromActions_Equivalence verifies byte-for-byte parity
// between MarshalSignatureMessageV1FromActions and the two-step
// MarshalSignatureMessageV1(MarshalTokenRequestForSigning(actions), anchor) flow.
func TestMarshalSignatureMessageV1FromActions_Equivalence(t *testing.T) {
	makePayload := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i*31 + 7)
		}

		return b
	}

	testCases := []struct {
		name    string
		actions []*Action
		anchor  []byte
	}{
		{
			name:    "Nil actions",
			actions: nil,
			anchor:  []byte("anchor"),
		},
		{
			name:    "Empty actions",
			actions: []*Action{},
			anchor:  []byte("anchor"),
		},
		{
			name:    "Empty actions and empty anchor",
			actions: []*Action{},
			anchor:  []byte{},
		},
		{
			name: "Single issue",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue-1")},
			},
			anchor: []byte("tx-anchor-1"),
		},
		{
			name: "Single transfer",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer-1")},
			},
			anchor: []byte("tx-anchor-2"),
		},
		{
			name: "Many mixed actions with binary and empty raw",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte{}},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte{0x00, 0xFF, 0xDE, 0xAD}},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue-2")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer-2")},
			},
			anchor: makePayload(128),
		},
		{
			name: "Unknown action types map to default 0",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_UNSPECIFIED, Raw: []byte("unspecified")},
				{Type: request.ActionType(99), Raw: []byte("unknown-99")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer")},
			},
			anchor: []byte("anchor-unknown-types"),
		},
		{
			name: "DER boundary 127 bytes",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: makePayload(127)},
			},
			anchor: []byte("anchor-127"),
		},
		{
			name: "DER boundary 128 bytes",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: makePayload(128)},
			},
			anchor: []byte("anchor-128"),
		},
		{
			name: "DER boundary 255 bytes",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: makePayload(255)},
			},
			anchor: []byte("anchor-255"),
		},
		{
			name: "DER boundary 256 bytes",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: makePayload(256)},
			},
			anchor: []byte("anchor-256"),
		},
		{
			name: "DER boundary 65535 bytes",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: makePayload(65535)},
			},
			anchor: []byte("anchor-65535"),
		},
		{
			name: "DER boundary 65536 bytes",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: makePayload(65536)},
			},
			anchor: []byte("anchor-65536"),
		},
		{
			name: "Large 870KB payload",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: makePayload(870 * 1024)},
			},
			anchor: []byte("anchor-870kb"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			reqBytes, err := MarshalTokenRequestForSigning(tc.actions)
			require.NoError(t, err)
			expected, err := MarshalSignatureMessageV1(reqBytes, tc.anchor)
			require.NoError(t, err)

			got, err := MarshalSignatureMessageV1FromActions(tc.actions, tc.anchor)
			require.NoError(t, err)

			assert.Equal(t, expected, got)
			assert.Equal(t, len(got), cap(got), "output slice must be sized exactly with a single allocation")
		})
	}
}

// TestMarshalSignatureMessageV1FromActions_NilAction verifies that nil elements in actions return an error.
func TestMarshalSignatureMessageV1FromActions_NilAction(t *testing.T) {
	testCases := []struct {
		name    string
		actions []*Action
	}{
		{
			name:    "Single nil action",
			actions: []*Action{nil},
		},
		{
			name: "Nil action first",
			actions: []*Action{
				nil,
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")},
			},
		},
		{
			name: "Nil action in middle",
			actions: []*Action{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")},
				nil,
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer")},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := MarshalSignatureMessageV1FromActions(tc.actions, []byte("anchor"))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "is nil")

			_, err = MarshalTokenRequestForSigning(tc.actions)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "is nil")
		})
	}
}

// TestCheckASN1Length verifies the uint32 upper-bound length guard.
func TestCheckASN1Length(t *testing.T) {
	require.NoError(t, checkASN1Length(0))
	require.NoError(t, checkASN1Length(65536))
	if uint64(math.MaxInt) >= maxASN1Length {
		require.NoError(t, checkASN1Length(maxASN1Length))
	}
	require.Error(t, checkASN1Length(maxASN1Length+1))
}
