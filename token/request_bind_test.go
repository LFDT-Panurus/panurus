/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"context"
	"testing"

	driver2 "github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingBinder struct {
	bound map[string]string // ephemeral -> long term
}

func (b *recordingBinder) Bind(_ context.Context, longTerm Identity, ephemeral ...Identity) error {
	for _, e := range ephemeral {
		b.bound[string(e)] = string(longTerm)
	}

	return nil
}

func transferWith(sender, receiver string) *driver.ActionMetadataEntry {
	return &driver.ActionMetadataEntry{
		TransferMetadata: &driver.TransferMetadata{
			Inputs:  []*driver.TransferInputMetadata{{Senders: []*driver.AuditableIdentity{{Identity: Identity(sender)}}}},
			Outputs: []*driver.TransferOutputMetadata{{Receivers: []*driver.AuditableIdentity{{Identity: Identity(receiver)}}}},
		},
	}
}

func newBindRequest(t *testing.T, local string, actions ...*driver.ActionMetadataEntry) *Request {
	t.Helper()
	ws := &driver2.WalletService{}
	ws.WalletCalls(func(_ context.Context, id driver.Identity) driver.Wallet {
		if string(id) == local {
			return &driver2.Wallet{}
		}

		return nil
	})
	ms := &ManagementService{logger: noopLogger{}}
	ms.walletManager = &WalletManager{walletService: ws, managementService: ms}

	return &Request{Metadata: &driver.TokenRequestMetadata{Actions: actions}, TokenService: ms}
}

// BindActionsFrom must only touch the actions appended by one counterparty (issue #2867).
func TestRequest_BindActionsFrom(t *testing.T) {
	ctx := t.Context()
	const bob, charlie = "bob-lt", "charlie-lt"
	r := newBindRequest(t, "alice",
		transferWith("alice", "carol-remote"), // initiator's own action, remote recipient
		transferWith("bob-eph", "alice"),      // from bob
		transferWith("charlie-eph", "alice"),  // from charlie
	)

	b := &recordingBinder{bound: map[string]string{}}
	require.NoError(t, r.BindActionsFrom(ctx, b, Identity(bob), 1, 2))
	require.NoError(t, r.BindActionsFrom(ctx, b, Identity(charlie), 2, 3))
	assert.Equal(t, map[string]string{"bob-eph": bob, "charlie-eph": charlie}, b.bound)

	// BindTo covers the whole request
	all := &recordingBinder{bound: map[string]string{}}
	require.NoError(t, r.BindTo(ctx, all, Identity(charlie)))
	assert.Len(t, all.bound, 3)

	require.Error(t, r.BindActionsFrom(ctx, b, Identity(bob), 2, 1))
	require.Error(t, r.BindActionsFrom(ctx, b, Identity(bob), 0, 4))
}

// The owner signers of a transfer of a counterparty are bound to it, so that their signature is requested there.
func TestRequest_BindActionsFrom_OwnerSigners(t *testing.T) {
	r := newBindRequest(t, "alice", transferWith("bob-eph", "alice"))
	r.Metadata.Actions[0].TransferMetadata.OwnerSigners = []driver.AuditableIdentity{{Identity: Identity("bob-combined")}}

	b := &recordingBinder{bound: map[string]string{}}
	require.NoError(t, r.BindTo(t.Context(), b, Identity("bob-lt")))
	assert.Equal(t, map[string]string{"bob-eph": "bob-lt", "bob-combined": "bob-lt"}, b.bound)
}
