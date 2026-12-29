/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"testing"
	"unsafe"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

func appendVarintField(b []byte, num protowire.Number, v uint64) []byte {
	b = protowire.AppendTag(b, num, protowire.VarintType)

	return protowire.AppendVarint(b, v)
}

func appendBytesField(b []byte, num protowire.Number, v []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)

	return protowire.AppendBytes(b, v)
}

func assertNoCopySlices(t *testing.T, raw []byte, tr *driver.TokenRequest) {
	t.Helper()

	rawStart := uintptr(unsafe.Pointer(unsafe.SliceData(raw)))
	rawEnd := rawStart + uintptr(len(raw))

	checkSlice := func(name string, s []byte) {
		assert.Equal(t, len(s), cap(s), "%s must use 3-index slicing (cap == len)", name)
		if len(s) > 0 {
			ptr := uintptr(unsafe.Pointer(unsafe.SliceData(s)))
			assert.GreaterOrEqual(t, ptr, rawStart, "%s should alias raw", name)
			assert.LessOrEqual(t, ptr+uintptr(len(s)), rawEnd, "%s should lie within raw", name)
		}
	}

	for _, a := range tr.Actions {
		checkSlice("TypedAction.Raw", a.Raw)
	}
	for _, sig := range tr.Signatures {
		if sig.Action != nil {
			checkSlice("ActionSignature.Signature", sig.Action.Signature)
		}
		if sig.Auditor != nil {
			checkSlice("AuditorSignature.Identity", sig.Auditor.Identity)
			checkSlice("AuditorSignature.Signature", sig.Auditor.Signature)
		}
	}
}

func assertEquivalentToFromBytes(t *testing.T, raw []byte) (*driver.TokenRequest, error) {
	t.Helper()

	want := &driver.TokenRequest{}
	wantErr := want.FromBytes(raw)

	got, gotErr := unmarshalTokenRequestNoCopy(raw)
	if wantErr != nil {
		require.Error(t, gotErr, "FromBytes rejected input (%v), but unmarshalTokenRequestNoCopy accepted it", wantErr)
		assert.Nil(t, got)

		return nil, gotErr
	}

	require.NoError(t, gotErr, "FromBytes accepted input, but unmarshalTokenRequestNoCopy rejected it")
	require.Equal(t, want, got)
	if len(raw) > 0 {
		assertNoCopySlices(t, raw, got)
	}

	return got, nil
}

func TestUnmarshalTokenRequestNoCopy_ValidAndZeroCopy(t *testing.T) {
	orig := &driver.TokenRequest{
		Version: driver.ProtocolV1,
		Actions: []*driver.TypedAction{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue-action-payload")},
			{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer-action-payload")},
		},
		Signatures: []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("sig-0")}},
			{Action: &driver.ActionSignature{ActionID: 1, Signature: []byte("sig-1")}},
			{Auditor: &driver.AuditorSignature{Identity: []byte("auditor-id"), Signature: []byte("auditor-sig")}},
		},
	}
	raw, err := orig.Bytes()
	require.NoError(t, err)

	got, err := assertEquivalentToFromBytes(t, raw)
	require.NoError(t, err)

	// Verify 3-index slicing prevents append from overwriting adjacent bytes in raw.
	rawSnapshot := append([]byte(nil), raw...)
	_ = append(got.Actions[0].Raw, 0xff)
	_ = append(got.Signatures[0].Action.Signature, 0xff)
	_ = append(got.Signatures[2].Auditor.Identity, 0xff)
	_ = append(got.Signatures[2].Auditor.Signature, 0xff)
	assert.Equal(t, rawSnapshot, raw, "append to zero-copy slices must not mutate raw")
}

func TestUnmarshalTokenRequestNoCopy_OutOfOrderAndLastWinsScalars(t *testing.T) {
	// Action with repeated type (last wins: TRANSFER) and raw (last wins).
	ta := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
	ta = appendBytesField(ta, 2, []byte("old-raw"))
	ta = appendVarintField(ta, 1, uint64(request.ActionType_ACTION_TYPE_TRANSFER))
	ta = appendBytesField(ta, 2, []byte("new-raw"))
	act := appendBytesField(nil, 1, ta)

	// ActionSignature with repeated action_id (last wins: 0).
	sigWrap := appendBytesField(nil, 1, []byte("action-sig"))
	actSig := appendVarintField(nil, 1, 99)
	actSig = appendBytesField(actSig, 2, sigWrap)
	actSig = appendVarintField(actSig, 1, 0)
	reqSig := appendBytesField(nil, 1, actSig)

	// Out-of-order TokenRequest fields: signatures, actions, version=99, version=1.
	raw := appendBytesField(nil, 3, reqSig)
	raw = appendBytesField(raw, 2, act)
	raw = appendVarintField(raw, 1, 99)
	raw = appendVarintField(raw, 1, driver.ProtocolV1)

	got, err := assertEquivalentToFromBytes(t, raw)
	require.NoError(t, err)
	assert.Equal(t, uint32(driver.ProtocolV1), got.Version)
	assert.Equal(t, request.ActionType_ACTION_TYPE_TRANSFER, got.Actions[0].Type)
	assert.Equal(t, []byte("new-raw"), got.Actions[0].Raw)
	assert.Equal(t, uint32(0), got.Signatures[0].Action.ActionID)
}

func TestUnmarshalTokenRequestNoCopy_SubmessageMerging(t *testing.T) {
	// Two TypedAction fields in the same Action message must merge (type from 1st, raw from 2nd).
	ta1 := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
	ta2 := appendBytesField(nil, 2, []byte("merged-action"))
	act := appendBytesField(nil, 1, ta1)
	act = appendBytesField(act, 1, ta2)

	// Two ActionSignature fields in the same RequestSignature must merge,
	// and a trailing empty Signature submessage must NOT clear the earlier signature raw bytes.
	as1 := appendVarintField(nil, 1, 0)
	as2 := appendBytesField(nil, 2, appendBytesField(nil, 1, []byte("merged-sig")))
	as3 := appendBytesField(nil, 2, nil) // empty Signature submessage
	reqSig1 := appendBytesField(nil, 1, as1)
	reqSig1 = appendBytesField(reqSig1, 1, as2)
	reqSig1 = appendBytesField(reqSig1, 1, as3)

	// Two AuditorSignature fields must merge (identity from 1st, signature from 2nd),
	// plus an empty Identity submessage that must NOT clear the earlier identity.
	aud1 := appendBytesField(nil, 1, appendBytesField(nil, 1, []byte("aud-id")))
	aud2 := appendBytesField(nil, 2, appendBytesField(nil, 1, []byte("aud-sig")))
	aud3 := appendBytesField(nil, 1, nil) // empty Identity submessage
	reqSig2 := appendBytesField(nil, 2, aud1)
	reqSig2 = appendBytesField(reqSig2, 2, aud2)
	reqSig2 = appendBytesField(reqSig2, 2, aud3)

	raw := appendVarintField(nil, 1, driver.ProtocolV1)
	raw = appendBytesField(raw, 2, act)
	raw = appendBytesField(raw, 3, reqSig1)
	raw = appendBytesField(raw, 3, reqSig2)

	got, err := assertEquivalentToFromBytes(t, raw)
	require.NoError(t, err)
	assert.Equal(t, []byte("merged-action"), got.Actions[0].Raw)
	assert.Equal(t, []byte("merged-sig"), got.Signatures[0].Action.Signature)
	assert.Equal(t, driver.Identity("aud-id"), got.Signatures[1].Auditor.Identity)
	assert.Equal(t, []byte("aud-sig"), got.Signatures[1].Auditor.Signature)
}

func TestUnmarshalTokenRequestNoCopy_OneofSwitching(t *testing.T) {
	t.Run("TypedAction_HashedAction_TypedAction_resets_previous_variant", func(t *testing.T) {
		// 1st TypedAction sets Type=ISSUE; HashedAction resets oneof; 2nd TypedAction sets only Raw.
		// Because oneof switched, 2nd TypedAction has Type=UNSPECIFIED -> must be rejected.
		ta1 := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
		ha := appendBytesField(nil, 1, []byte("some-hash"))
		ta2 := appendBytesField(nil, 2, []byte("payload"))

		act := appendBytesField(nil, 1, ta1)
		act = appendBytesField(act, 2, ha)
		act = appendBytesField(act, 1, ta2)

		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, act)

		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
	})

	t.Run("TypedAction_HashedAction_TypedAction_valid_second_variant", func(t *testing.T) {
		ta1 := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
		ta1 = appendBytesField(ta1, 2, []byte("first"))
		ha := appendBytesField(nil, 1, []byte("some-hash"))
		ta2 := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_TRANSFER))
		ta2 = appendBytesField(ta2, 2, []byte("second"))

		act := appendBytesField(nil, 1, ta1)
		act = appendBytesField(act, 2, ha)
		act = appendBytesField(act, 1, ta2)

		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, act)

		got, err := assertEquivalentToFromBytes(t, raw)
		require.NoError(t, err)
		assert.Equal(t, request.ActionType_ACTION_TYPE_TRANSFER, got.Actions[0].Type)
		assert.Equal(t, []byte("second"), got.Actions[0].Raw)
	})

	t.Run("TypedAction_then_HashedAction_rejected", func(t *testing.T) {
		ta := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
		ta = appendBytesField(ta, 2, []byte("first"))
		ha := appendBytesField(nil, 1, []byte("hash"))

		act := appendBytesField(nil, 1, ta)
		act = appendBytesField(act, 2, ha)

		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, act)

		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
	})

	t.Run("Malformed_HashedAction_before_valid_TypedAction_rejected", func(t *testing.T) {
		ta := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
		ta = appendBytesField(ta, 2, []byte("payload"))

		act := appendBytesField(nil, 2, []byte{0xff, 0xff}) // truncated varint in HashedAction
		act = appendBytesField(act, 1, ta)

		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, act)

		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
	})

	t.Run("ActionSignature_to_AuditorSignature_switch", func(t *testing.T) {
		ta := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
		ta = appendBytesField(ta, 2, []byte("payload"))
		act := appendBytesField(nil, 1, ta)

		as := appendVarintField(nil, 1, 0)
		as = appendBytesField(as, 2, appendBytesField(nil, 1, []byte("act-sig")))
		aud := appendBytesField(nil, 1, appendBytesField(nil, 1, []byte("aud-id")))
		aud = appendBytesField(aud, 2, appendBytesField(nil, 1, []byte("aud-sig")))

		reqSig := appendBytesField(nil, 1, as)
		reqSig = appendBytesField(reqSig, 2, aud)

		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, act)
		raw = appendBytesField(raw, 3, reqSig)

		got, err := assertEquivalentToFromBytes(t, raw)
		require.NoError(t, err)
		require.Len(t, got.Signatures, 1)
		assert.Nil(t, got.Signatures[0].Action)
		require.NotNil(t, got.Signatures[0].Auditor)
		assert.Equal(t, []byte("aud-sig"), got.Signatures[0].Auditor.Signature)
	})
}

func TestUnmarshalTokenRequestNoCopy_UnknownFieldsAndWrongWireTypes(t *testing.T) {
	ta := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_TRANSFER))
	ta = appendBytesField(ta, 2, []byte("payload"))
	// Unknown varint, fixed32, fixed64, bytes, and group fields inside TypedAction.
	ta = appendVarintField(ta, 99, 12345)
	ta = protowire.AppendTag(ta, 100, protowire.Fixed32Type)
	ta = protowire.AppendFixed32(ta, 0xdeadbeef)
	ta = protowire.AppendTag(ta, 101, protowire.Fixed64Type)
	ta = protowire.AppendFixed64(ta, 0x0102030405060708)
	ta = appendBytesField(ta, 102, []byte("unknown-bytes"))
	ta = protowire.AppendTag(ta, 103, protowire.StartGroupType)
	ta = appendVarintField(ta, 1, 42)
	ta = protowire.AppendTag(ta, 103, protowire.EndGroupType)
	// Wrong wire type on known field 1 (bytes instead of varint) — proto3 skips it.
	ta = appendBytesField(ta, 1, []byte("wrong-wire-type"))

	act := appendBytesField(nil, 1, ta)
	// Wrong wire type on Action field 1 (varint instead of bytes).
	act = appendVarintField(act, 1, 7)

	raw := appendVarintField(nil, 1, driver.ProtocolV1)
	// Wrong wire type on TokenRequest field 1 (bytes instead of varint) — skipped.
	raw = appendBytesField(raw, 1, []byte("skip-me"))
	raw = appendBytesField(raw, 2, act)

	got, err := assertEquivalentToFromBytes(t, raw)
	require.NoError(t, err)
	assert.Equal(t, uint32(driver.ProtocolV1), got.Version)
	assert.Equal(t, request.ActionType_ACTION_TYPE_TRANSFER, got.Actions[0].Type)
	assert.Equal(t, []byte("payload"), got.Actions[0].Raw)
}

func TestUnmarshalTokenRequestNoCopy_VarintTruncationAndNegativeEnum(t *testing.T) {
	t.Run("64bit_version_truncates_to_ProtocolV1", func(t *testing.T) {
		// (1 << 32) | 1 truncates to uint32(1) == ProtocolV1.
		raw := appendVarintField(nil, 1, (uint64(1)<<32)|uint64(driver.ProtocolV1))
		got, err := assertEquivalentToFromBytes(t, raw)
		require.NoError(t, err)
		assert.Equal(t, uint32(driver.ProtocolV1), got.Version)
	})

	t.Run("64bit_action_type_truncates_to_valid_enum", func(t *testing.T) {
		ta := appendVarintField(nil, 1, (uint64(7)<<32)|uint64(request.ActionType_ACTION_TYPE_ISSUE))
		ta = appendBytesField(ta, 2, []byte("payload"))
		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, appendBytesField(nil, 1, ta))

		got, err := assertEquivalentToFromBytes(t, raw)
		require.NoError(t, err)
		assert.Equal(t, request.ActionType_ACTION_TYPE_ISSUE, got.Actions[0].Type)
	})

	t.Run("negative_enum_rejected", func(t *testing.T) {
		negOne := ^uint64(0) // -1 in two's complement
		ta := appendVarintField(nil, 1, negOne)
		ta = appendBytesField(ta, 2, []byte("payload"))
		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, appendBytesField(nil, 1, ta))

		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
	})
}

func TestUnmarshalTokenRequestNoCopy_ErrorsAndEdgeCases(t *testing.T) {
	t.Run("unsupported_version_error_wrapping", func(t *testing.T) {
		raw := appendVarintField(nil, 1, 2)
		_, err := assertEquivalentToFromBytes(t, raw)
		require.ErrorIs(t, err, driver.ErrUnsupportedVersion)
	})

	t.Run("empty_raw_unsupported_version", func(t *testing.T) {
		_, err := assertEquivalentToFromBytes(t, nil)
		require.ErrorIs(t, err, driver.ErrUnsupportedVersion)
		_, err = assertEquivalentToFromBytes(t, []byte{})
		require.ErrorIs(t, err, driver.ErrUnsupportedVersion)
	})

	t.Run("empty_action_submessage_rejected", func(t *testing.T) {
		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, nil)
		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
	})

	t.Run("empty_typed_action_raw_rejected", func(t *testing.T) {
		ta := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
		ta = appendBytesField(ta, 2, nil)
		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 2, appendBytesField(nil, 1, ta))
		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
	})

	t.Run("empty_signature_submessage_rejected", func(t *testing.T) {
		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 3, nil)
		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
	})

	t.Run("auditor_signature_with_empty_identity_accepted", func(t *testing.T) {
		aud := appendBytesField(nil, 1, appendBytesField(nil, 1, nil)) // Identity{Raw: []byte{}}
		aud = appendBytesField(aud, 2, appendBytesField(nil, 1, []byte("sig")))
		raw := appendVarintField(nil, 1, driver.ProtocolV1)
		raw = appendBytesField(raw, 3, appendBytesField(nil, 2, aud))

		_, err := assertEquivalentToFromBytes(t, raw)
		require.NoError(t, err)
	})

	t.Run("field_number_above_MaxValidNumber_rejected_as_wire_error", func(t *testing.T) {
		// Tag with field number > protowire.MaxValidNumber (MessageSet range).
		raw := []byte("\xa9\xfa\xf7\x9a000000000")
		_, err := assertEquivalentToFromBytes(t, raw)
		require.Error(t, err)
		assert.NotErrorIs(t, err, driver.ErrUnsupportedVersion)
	})
}
