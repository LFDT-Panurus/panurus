/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package asn1fast

import (
	"bytes"
	"errors"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteSignatureMessageV1_MatchesMarshal(t *testing.T) {
	t.Parallel()

	sizes := []int{0, 1, 127, 128, 255, 256, 65535, 65536}
	for _, size := range sizes {
		raw := bytes.Repeat([]byte{0xab}, size)
		actions := []*Action{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: raw},
			{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer-payload")},
		}
		anchor := []byte("tx-anchor-1234567890")

		reqBytes, err := MarshalTokenRequestForSigning(actions)
		require.NoError(t, err)
		want, err := MarshalSignatureMessageV1(reqBytes, anchor)
		require.NoError(t, err)

		var got bytes.Buffer
		require.NoError(t, WriteSignatureMessageV1(&got, actions, anchor))
		assert.Equal(t, want, got.Bytes(), "mismatch for action size %d", size)
	}
}

func TestWriteSignatureMessageV1_EmptyActionsAndNilGuard(t *testing.T) {
	t.Parallel()

	anchor := []byte("anchor")
	reqBytes, err := MarshalTokenRequestForSigning(nil)
	require.NoError(t, err)
	want, err := MarshalSignatureMessageV1(reqBytes, anchor)
	require.NoError(t, err)

	var got bytes.Buffer
	require.NoError(t, WriteSignatureMessageV1(&got, nil, anchor))
	assert.Equal(t, want, got.Bytes())

	// Nil action must return an error rather than panic.
	err = WriteSignatureMessageV1(&got, []*Action{nil}, anchor)
	require.Error(t, err)
}

type failingWriter struct {
	failAfter int
	writes    int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes > w.failAfter {
		return 0, errors.New("write failed")
	}

	return len(p), nil
}

func TestWriteSignatureMessageV1_PropagatesWriteError(t *testing.T) {
	t.Parallel()

	actions := []*Action{
		{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("a")},
		{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("b")},
	}
	anchor := []byte("anchor")

	for failAfter := range 14 {
		w := &failingWriter{failAfter: failAfter}
		err := WriteSignatureMessageV1(w, actions, anchor)
		require.Error(t, err, "expected error when failing after %d writes", failAfter)
	}
}

func FuzzWriteSignatureMessageV1MatchesMarshal(f *testing.F) {
	f.Add(uint8(1), []byte("issue"), uint8(2), []byte("transfer"), []byte("anchor-1"))
	f.Add(uint8(0), []byte{}, uint8(2), bytes.Repeat([]byte("x"), 300), []byte("a"))
	f.Add(uint8(1), bytes.Repeat([]byte{0xff}, 128), uint8(1), []byte("y"), []byte{})

	f.Fuzz(func(t *testing.T, t1 uint8, raw1 []byte, t2 uint8, raw2 []byte, anchor []byte) {
		actions := []*Action{
			{Type: request.ActionType(t1 % 4), Raw: raw1},
			{Type: request.ActionType(t2 % 4), Raw: raw2},
		}
		reqBytes, err := MarshalTokenRequestForSigning(actions)
		require.NoError(t, err)
		want, err := MarshalSignatureMessageV1(reqBytes, anchor)
		require.NoError(t, err)

		var got bytes.Buffer
		require.NoError(t, WriteSignatureMessageV1(&got, actions, anchor))
		require.Equal(t, want, got.Bytes())
	})
}
