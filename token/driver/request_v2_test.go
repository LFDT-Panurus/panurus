/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"bytes"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"fmt"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMarshalToMessageToSign_V2_ReferenceFormulaAndProperties(t *testing.T) {
	t.Parallel()

	actions := []*TypedAction{
		{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue-action-bytes")},
		{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: bytes.Repeat([]byte{0x42}, 4096)},
	}
	anchor := []byte("tx-anchor-v2-test")

	trV1 := &TokenRequest{Version: ProtocolV1, Actions: actions}
	trV2 := &TokenRequest{Version: ProtocolV2, Actions: actions}
	trDefault := &TokenRequest{Actions: actions}

	v1Msg, err := trV1.MarshalToMessageToSign(anchor)
	require.NoError(t, err)

	v2Msg, err := trV2.MarshalToMessageToSign(anchor)
	require.NoError(t, err)

	defaultMsg, err := trDefault.MarshalToMessageToSign(anchor)
	require.NoError(t, err)

	// Default (Version == 0) must match explicit ProtocolV2.
	assert.Equal(t, v2Msg, defaultMsg)

	// Exact reference formula: prefix || SHA-512(prefix || canonical_V1_ASN1).
	h := sha512.New()
	h.Write([]byte(protocolV2SigningPrefix))
	h.Write(v1Msg)
	want := append([]byte(protocolV2SigningPrefix), h.Sum(nil)...)
	assert.Equal(t, want, v2Msg)
	assert.Len(t, v2Msg, len(protocolV2SigningPrefix)+sha512.Size)

	// Unconditional syntactic disjointness from V1 DER ASN.1 (0x30).
	assert.NotEqual(t, byte(0x30), v2Msg[0])
	assert.NotEqual(t, v1Msg, v2Msg)

	// Determinism.
	v2Msg2, err := trV2.MarshalToMessageToSign(anchor)
	require.NoError(t, err)
	assert.Equal(t, v2Msg, v2Msg2)

	// Sensitivity to anchor, action order, action type, and action payload.
	diffAnchor, err := trV2.MarshalToMessageToSign([]byte("tx-anchor-v2-other"))
	require.NoError(t, err)
	assert.NotEqual(t, v2Msg, diffAnchor)

	swappedOrder := &TokenRequest{Version: ProtocolV2, Actions: []*TypedAction{actions[1], actions[0]}}
	diffOrder, err := swappedOrder.MarshalToMessageToSign(anchor)
	require.NoError(t, err)
	assert.NotEqual(t, v2Msg, diffOrder)

	diffTypeReq := &TokenRequest{
		Version: ProtocolV2,
		Actions: []*TypedAction{
			{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: actions[0].Raw},
			actions[1],
		},
	}
	diffType, err := diffTypeReq.MarshalToMessageToSign(anchor)
	require.NoError(t, err)
	assert.NotEqual(t, v2Msg, diffType)

	// Signatures must not affect the signing message.
	trWithSig := &TokenRequest{
		Version: ProtocolV2,
		Actions: actions,
		Signatures: []*RequestSignature{
			{Action: &ActionSignature{ActionID: 0, Signature: []byte("sig")}},
		},
	}
	withSigMsg, err := trWithSig.MarshalToMessageToSign(anchor)
	require.NoError(t, err)
	assert.Equal(t, v2Msg, withSigMsg)
}

func TestMarshalToMessageToSign_V2_Errors(t *testing.T) {
	t.Parallel()

	tr := &TokenRequest{
		Version: ProtocolV2,
		Actions: []*TypedAction{{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")}},
	}

	_, err := tr.MarshalToMessageToSign(nil)
	require.ErrorIs(t, err, ErrAnchorEmpty)

	_, err = tr.MarshalToMessageToSign(bytes.Repeat([]byte("a"), MaxAnchorSize+1))
	require.ErrorIs(t, err, ErrAnchorTooLarge)

	unsupported := &TokenRequest{Version: ProtocolV2 + 1, Actions: tr.Actions}
	_, err = unsupported.MarshalToMessageToSign([]byte("anchor"))
	require.ErrorIs(t, err, ErrUnsupportedVersion)

	_, err = unsupported.ToProtos()
	require.ErrorIs(t, err, ErrUnsupportedVersion)

	nilAction := &TokenRequest{Version: ProtocolV2, Actions: []*TypedAction{nil}}
	_, err = nilAction.MarshalToMessageToSign([]byte("anchor"))
	require.Error(t, err)
}

func FuzzTokenRequestFromBytesAndMarshalToMessageToSign(f *testing.F) {
	for _, version := range []uint32{ProtocolV1, ProtocolV2} {
		raw, err := (&TokenRequest{
			Version: version,
			Actions: []*TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer")},
			},
		}).Bytes()
		require.NoError(f, err)
		f.Add(raw, []byte("tx-anchor"))
	}
	f.Add([]byte{}, []byte("tx-anchor"))
	f.Add([]byte("malformed"), []byte{})

	f.Fuzz(func(t *testing.T, raw, anchor []byte) {
		tr := &TokenRequest{}
		if err := tr.FromBytes(raw); err != nil {
			return
		}
		msg, err := tr.MarshalToMessageToSign(anchor)
		if err != nil {
			return
		}
		if tr.Version == ProtocolV2 {
			require.Len(t, msg, len(protocolV2SigningPrefix)+sha512.Size)
			require.True(t, bytes.HasPrefix(msg, []byte(protocolV2SigningPrefix)))
		}
	})
}

func BenchmarkMarshalToMessageToSign_V1_vs_V2(b *testing.B) {
	anchor := []byte("tx-anchor-benchmark-0123456789abcdef")
	for _, payloadSize := range []int{10 * 1024, 100 * 1024, 500 * 1024} {
		payload := bytes.Repeat([]byte{0x5a}, payloadSize)
		for _, tc := range []struct {
			name    string
			version uint32
		}{
			{name: "V1", version: ProtocolV1},
			{name: "V2", version: ProtocolV2},
		} {
			tr := &TokenRequest{
				Version: tc.version,
				Actions: []*TypedAction{
					{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: payload},
				},
			}
			b.Run(fmt.Sprintf("%s_%dKiB", tc.name, payloadSize/1024), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(payloadSize))
				for b.Loop() {
					msg, err := tr.MarshalToMessageToSign(anchor)
					if err != nil || len(msg) == 0 {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkMLDSA65_MultiInputVerify_V1_vs_V2(b *testing.B) {
	const payloadSize = 500 * 1024 // ~500 KiB post-quantum TokenRequest
	anchor := []byte("tx-anchor-mldsa65-benchmark-0123456789")
	payload := bytes.Repeat([]byte{0x7c}, payloadSize)

	for _, numInputs := range []int{1, 2, 4, 8} {
		keys := make([]*mldsa.PrivateKey, numInputs)
		pks := make([]*mldsa.PublicKey, numInputs)
		for i := range numInputs {
			sk, err := mldsa.GenerateKey(mldsa.MLDSA65())
			if err != nil {
				b.Fatal(err)
			}
			keys[i] = sk
			pks[i] = sk.PublicKey()
		}

		for _, tc := range []struct {
			name    string
			version uint32
		}{
			{name: "V1", version: ProtocolV1},
			{name: "V2", version: ProtocolV2},
		} {
			tr := &TokenRequest{
				Version: tc.version,
				Actions: []*TypedAction{
					{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: payload},
				},
			}
			msg, err := tr.MarshalToMessageToSign(anchor)
			if err != nil {
				b.Fatal(err)
			}
			sigs := make([][]byte, numInputs)
			for i := range numInputs {
				sig, err := keys[i].Sign(rand.Reader, msg, nil)
				if err != nil {
					b.Fatal(err)
				}
				sigs[i] = sig
			}

			b.Run(fmt.Sprintf("%s_inputs=%d", tc.name, numInputs), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					m, err := tr.MarshalToMessageToSign(anchor)
					if err != nil {
						b.Fatal(err)
					}
					for i := range numInputs {
						if err := mldsa.Verify(pks[i], m, sigs[i], nil); err != nil {
							b.Fatal(err)
						}
					}
				}
			})
		}
	}
}
