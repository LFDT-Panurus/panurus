/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// requestFromBytesSeeds returns valid, malformed and edge-case encodings of a
// request with metadata, shared by the FromBytes fuzz targets.
func requestFromBytesSeeds(f *testing.F) [][]byte {
	f.Helper()

	v1 := uint32(driver.ProtocolV1)
	typed := func(t request.ActionType, raw []byte) *request.Action {
		return &request.Action{Action: &request.Action_TypedAction{TypedAction: &request.TypedAction{Type: t, Raw: raw}}}
	}
	msgs := []*request.TokenRequestWithMetadata{
		// valid: issue and transfer actions, application metadata, issue metadata
		{
			Version: v1,
			Anchor:  "tx-1",
			Request: &request.TokenRequest{
				Version: v1,
				Actions: []*request.Action{
					typed(request.ActionType_ACTION_TYPE_ISSUE, []byte("issue")),
					typed(request.ActionType_ACTION_TYPE_TRANSFER, []byte("transfer")),
				},
			},
			Metadata: &request.TokenRequestMetadata{
				Version:             v1,
				ApplicationMetadata: map[string][]byte{"k": []byte("v")},
				Metadata: []*request.ActionMetadata{
					{Metadata: &request.ActionMetadata_IssueMetadata{IssueMetadata: &request.IssueMetadata{}}},
				},
			},
		},
		// version only
		{Version: v1},
		// wrong versions
		{Version: v1 + 1, Anchor: "tx"},
		{Version: v1, Request: &request.TokenRequest{Version: 99}},
		{Version: v1, Request: &request.TokenRequest{Version: v1}, Metadata: &request.TokenRequestMetadata{Version: 99}},
		// nil, unspecified and empty actions
		{Version: v1, Request: &request.TokenRequest{Version: v1, Actions: []*request.Action{{}}}},
		{Version: v1, Request: &request.TokenRequest{Version: v1, Actions: []*request.Action{typed(request.ActionType_ACTION_TYPE_UNSPECIFIED, []byte("x"))}}},
		{Version: v1, Request: &request.TokenRequest{Version: v1, Actions: []*request.Action{typed(request.ActionType_ACTION_TYPE_ISSUE, nil)}}},
		// metadata entries with no issue or transfer metadata (the #2553 shape)
		{Version: v1, Metadata: &request.TokenRequestMetadata{Version: v1, Metadata: []*request.ActionMetadata{{}}}},
		{Version: v1, Metadata: &request.TokenRequestMetadata{Version: v1, Metadata: []*request.ActionMetadata{
			{Metadata: &request.ActionMetadata_TransferMetadata{TransferMetadata: &request.TransferMetadata{}}},
		}}},
		// transfer input carrying per-input spend_audit_info
		{Version: v1, Metadata: &request.TokenRequestMetadata{Version: v1, Metadata: []*request.ActionMetadata{
			{Metadata: &request.ActionMetadata_TransferMetadata{TransferMetadata: &request.TransferMetadata{
				Inputs: []*request.TransferInputMetadata{
					{
						Senders: []*request.AuditableIdentity{
							{AuditInfo: []byte("ai-rh1")},
						},
						SpendAuditInfo: []byte("ai-rh2"),
					},
				},
			}}},
		}}},
	}

	seeds := make([][]byte, 0, len(msgs)+4)
	for _, m := range msgs {
		raw, err := proto.Marshal(m)
		require.NoError(f, err)
		seeds = append(seeds, raw)
	}
	valid := seeds[0]
	seeds = append(seeds, valid[:len(valid)/2], []byte{}, []byte("not a proto"), append(append([]byte{}, valid...), 0xff, 0xff))

	return seeds
}

// checkAcceptedRequest checks the invariants of a request that FromBytes accepted.
func checkAcceptedRequest(t *testing.T, r *Request) {
	t.Helper()

	// An accepted request re-encodes and decodes to the same anchor and shape.
	again, err := r.Bytes()
	require.NoError(t, err)
	r2 := NewRequest(nil, "")
	require.NoError(t, r2.FromBytes(again))
	require.Equal(t, r.Anchor, r2.Anchor)
	require.Len(t, r2.Actions.Actions, len(r.Actions.Actions))
	require.Len(t, r2.Actions.Signatures, len(r.Actions.Signatures))
	require.Len(t, r2.Metadata.Actions, len(r.Metadata.Actions))
}

// FuzzRequestFromBytesNoPanic feeds peer-supplied bytes to Request.FromBytes. Any input may
// fail; none may panic, and an accepted request must survive a re-encode.
func FuzzRequestFromBytesNoPanic(f *testing.F) {
	for _, seed := range requestFromBytesSeeds(f) {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		r := NewRequest(nil, "")
		if err := r.FromBytes(raw); err != nil {
			return
		}
		checkAcceptedRequest(t, r)
	})
}

// FuzzNewFullRequestFromBytesNoPanic feeds peer-supplied bytes to NewFullRequestFromBytes.
// It must not panic and must return a request exactly when it returns no error.
func FuzzNewFullRequestFromBytesNoPanic(f *testing.F) {
	for _, seed := range requestFromBytesSeeds(f) {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		r, err := NewFullRequestFromBytes(nil, raw)
		if err != nil {
			require.Nil(t, r)

			return
		}
		require.NotNil(t, r)
		checkAcceptedRequest(t, r)
	})
}
