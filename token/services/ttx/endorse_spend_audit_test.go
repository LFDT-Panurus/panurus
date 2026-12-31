/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignaturePayload_SpendAuditInfoRoundTrip(t *testing.T) {
	orig := &SignaturePayload{
		Signature:      []byte("sig-bytes"),
		SpendAuditInfo: []byte("spend-audit-info-rh2"),
	}
	raw, err := json.Marshal(orig)
	require.NoError(t, err)

	var decoded SignaturePayload
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, orig.Signature, decoded.Signature)
	assert.Equal(t, orig.SpendAuditInfo, decoded.SpendAuditInfo)
}

func TestCheckEndorsedTransferMetadata_SpendAuditInfo(t *testing.T) {
	base := func(spendAI []byte) *driver.TransferMetadata {
		return &driver.TransferMetadata{
			Inputs: []*driver.TransferInputMetadata{
				{
					TokenID: &token.ID{TxId: "tx1", Index: 0},
					Senders: []*driver.AuditableIdentity{
						{Identity: driver.Identity("alice"), AuditInfo: []byte("old-ai")},
					},
					SpendAuditInfo: spendAI,
				},
			},
		}
	}

	// Sign-time addition of SpendAuditInfo (ex empty, rc populated) is allowed.
	require.NoError(t, checkEndorsedTransferMetadata(0, base(nil), base([]byte("fresh-spend-ai"))))

	// Identical non-empty SpendAuditInfo is allowed.
	require.NoError(t, checkEndorsedTransferMetadata(0, base([]byte("fresh-spend-ai")), base([]byte("fresh-spend-ai"))))

	// Mutating an already-present SpendAuditInfo is rejected.
	err := checkEndorsedTransferMetadata(0, base([]byte("fresh-spend-ai")), base([]byte("tampered-spend-ai")))
	require.Error(t, err)
	assert.ErrorContains(t, err, "spend audit info changed")
}
