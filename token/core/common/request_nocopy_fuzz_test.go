/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"errors"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/require"
)

func FuzzUnmarshalTokenRequestNoCopyEquivalence(f *testing.F) {
	valid, err := (&driver.TokenRequest{
		Version: driver.ProtocolV1,
		Actions: []*driver.TypedAction{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")},
			{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer")},
		},
		Signatures: []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("sig0")}},
			{Auditor: &driver.AuditorSignature{Identity: []byte("aud"), Signature: []byte("audsig")}},
		},
	}).Bytes()
	require.NoError(f, err)

	// Valid request
	f.Add(valid)
	// Empty & truncated/malformed payloads
	f.Add([]byte{})
	f.Add(valid[:len(valid)/2])
	f.Add([]byte{0x08, 0x01, 0xff})
	f.Add([]byte{0x08, 0x02})                  // unsupported version
	f.Add([]byte("\xa9\xfa\xf7\x9a000000000")) // field number > MaxValidNumber

	// Merged submessages
	ta1 := appendVarintField(nil, 1, uint64(request.ActionType_ACTION_TYPE_ISSUE))
	ta2 := appendBytesField(nil, 2, []byte("merged"))
	merged := appendVarintField(nil, 1, driver.ProtocolV1)
	merged = appendBytesField(merged, 2, appendBytesField(appendBytesField(nil, 1, ta1), 1, ta2))
	f.Add(merged)

	// Oneof-switched action (TypedAction -> HashedAction -> TypedAction)
	switched := appendVarintField(nil, 1, driver.ProtocolV1)
	actSwitched := appendBytesField(nil, 1, ta1)
	actSwitched = appendBytesField(actSwitched, 2, appendBytesField(nil, 1, []byte("hash")))
	actSwitched = appendBytesField(actSwitched, 1, ta2)
	switched = appendBytesField(switched, 2, actSwitched)
	f.Add(switched)

	f.Fuzz(func(t *testing.T, raw []byte) {
		want := &driver.TokenRequest{}
		wantErr := want.FromBytes(raw)

		got, gotErr := unmarshalTokenRequestNoCopy(raw)
		if wantErr != nil {
			require.Error(t, gotErr, "FromBytes returned error (%v), but unmarshalTokenRequestNoCopy succeeded", wantErr)
			require.Nil(t, got)
			require.Equal(
				t,
				errors.Is(wantErr, driver.ErrUnsupportedVersion),
				errors.Is(gotErr, driver.ErrUnsupportedVersion),
				"ErrUnsupportedVersion classification mismatch: want=%v got=%v",
				wantErr,
				gotErr,
			)

			return
		}

		require.NoError(t, gotErr, "FromBytes succeeded, but unmarshalTokenRequestNoCopy failed")
		require.Equal(t, want, got)
		for _, a := range got.Actions {
			require.Equal(t, len(a.Raw), cap(a.Raw))
		}
		for _, sig := range got.Signatures {
			if sig.Action != nil {
				require.Equal(t, len(sig.Action.Signature), cap(sig.Action.Signature))
			}
			if sig.Auditor != nil {
				require.Equal(t, len(sig.Auditor.Identity), cap(sig.Auditor.Identity))
				require.Equal(t, len(sig.Auditor.Signature), cap(sig.Auditor.Signature))
			}
		}
	})
}
