/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"encoding/asn1"
	"reflect"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMarshalToMessageToSignV1_UsesFastMarshaller verifies that V1 uses the fast marshaller
func TestMarshalToMessageToSignV1_UsesFastMarshaller(t *testing.T) {
	tr := &TokenRequest{
		Actions: []*TypedAction{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue2")},
			{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
		},
	}
	anchor := []byte("test-anchor")

	// Get V1 output (should use fast marshaller)
	v1Result, err := tr.marshalToMessageToSignV1(anchor)
	require.NoError(t, err)

	// Manually construct expected output using standard ASN.1
	type typedAction struct {
		Type int
		Data []byte
	}
	type tokenRequestForSigning struct {
		Actions []typedAction
	}

	// Convert TypedAction to ASN.1 structure
	asn1Actions := make([]typedAction, len(tr.Actions))
	for i, action := range tr.Actions {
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

	requestBytes, err := asn1.Marshal(tokenRequestForSigning{
		Actions: asn1Actions,
	})
	require.NoError(t, err)

	type signatureMessage struct {
		Request []byte
		Anchor  []byte
	}
	expectedResult, err := asn1.Marshal(signatureMessage{
		Request: requestBytes,
		Anchor:  anchor,
	})
	require.NoError(t, err)

	// V1 should produce identical output
	assert.Equal(t, expectedResult, v1Result, "V1 should produce ASN.1-compatible output")
}

// BenchmarkMarshalToMessageToSignV1_Complete benchmarks the complete V1 marshalling flow
func BenchmarkMarshalToMessageToSignV1_Complete(b *testing.B) {
	anchor := []byte("test-anchor-data")

	b.Run("Small", func(b *testing.B) {
		tr := &TokenRequest{
			Actions: []*TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: make([]byte, 500)},
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: make([]byte, 800)},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: make([]byte, 600)},
			},
		}

		b.ResetTimer()
		b.ReportAllocs()
		for range b.N {
			_, err := tr.marshalToMessageToSignV1(anchor)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Large870KB", func(b *testing.B) {
		tr := &TokenRequest{
			Actions: []*TypedAction{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: make([]byte, 870*1024)},
			},
		}

		b.ResetTimer()
		b.ReportAllocs()
		for range b.N {
			_, err := tr.marshalToMessageToSignV1(anchor)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}

// TestTypedActionIsDeclaredInDriver checks that TypedAction is a driver type, not an
// alias of the internal asn1fast.Action, so that its fields show in this package's Godoc.
func TestTypedActionIsDeclaredInDriver(t *testing.T) {
	assert.Equal(t, "github.com/LFDT-Panurus/panurus/token/driver", reflect.TypeFor[TypedAction]().PkgPath())
}
