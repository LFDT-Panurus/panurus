/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTransferInputMetadata_SpendAuditInfoRoundTrip(t *testing.T) {
	in := &TransferInputMetadata{
		TokenID: &token.ID{TxId: "tx1", Index: 2},
		Senders: []*AuditableIdentity{
			{Identity: Identity("nymEID"), AuditInfo: []byte("receive-audit-info-rh1")},
		},
		SpendAuditInfo: []byte("spend-audit-info-rh2"),
	}

	p, err := in.ToProtos()
	require.NoError(t, err)
	assert.Equal(t, []byte("spend-audit-info-rh2"), p.SpendAuditInfo)

	decoded := &TransferInputMetadata{}
	require.NoError(t, decoded.FromProtos(p))
	assert.Equal(t, in.TokenID, decoded.TokenID)
	require.Len(t, decoded.Senders, 1)
	assert.Equal(t, in.Senders[0].Identity, decoded.Senders[0].Identity)
	assert.Equal(t, in.Senders[0].AuditInfo, decoded.Senders[0].AuditInfo)
	assert.Equal(t, in.SpendAuditInfo, decoded.SpendAuditInfo)
}

func TestTransferInputMetadata_EffectiveAuditInfo(t *testing.T) {
	var nilMeta *TransferInputMetadata
	assert.Nil(t, nilMeta.EffectiveAuditInfo())

	empty := &TransferInputMetadata{}
	assert.Nil(t, empty.EffectiveAuditInfo())

	onlySender := &TransferInputMetadata{
		Senders: []*AuditableIdentity{
			{Identity: Identity("nymEID"), AuditInfo: []byte("sender-ai")},
		},
	}
	assert.Equal(t, []byte("sender-ai"), onlySender.EffectiveAuditInfo())

	withSpend := &TransferInputMetadata{
		Senders: []*AuditableIdentity{
			{Identity: Identity("nymEID"), AuditInfo: []byte("sender-ai")},
		},
		SpendAuditInfo: []byte("spend-ai"),
	}
	assert.Equal(t, []byte("spend-ai"), withSpend.EffectiveAuditInfo())
}
