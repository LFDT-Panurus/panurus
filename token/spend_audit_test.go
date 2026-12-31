/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"context"
	"errors"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type spendAuditDeserializerStub struct {
	*mock.Deserializer
	matchSpendFn func(ctx context.Context, id driver.Identity, auditInfo, sig []byte) error
}

func (s *spendAuditDeserializerStub) MatchSpendIdentity(ctx context.Context, id driver.Identity, auditInfo, sig []byte) error {
	return s.matchSpendFn(ctx, id, auditInfo, sig)
}

func TestSignatureService_MatchSpendIdentity(t *testing.T) {
	ctx := t.Context()

	t.Run("delegates when deserializer implements SpendAuditMatcher", func(t *testing.T) {
		var gotID driver.Identity
		var gotAI, gotSig []byte
		stub := &spendAuditDeserializerStub{
			Deserializer: &mock.Deserializer{},
			matchSpendFn: func(_ context.Context, id driver.Identity, auditInfo, sig []byte) error {
				gotID, gotAI, gotSig = id, auditInfo, sig

				return nil
			},
		}
		sigSvc := &SignatureService{deserializer: stub}
		require.NoError(t, sigSvc.MatchSpendIdentity(ctx, Identity("owner"), []byte("ai"), []byte("sig")))
		assert.Equal(t, driver.Identity("owner"), gotID)
		assert.Equal(t, []byte("ai"), gotAI)
		assert.Equal(t, []byte("sig"), gotSig)
	})

	t.Run("falls back to MatchIdentity when deserializer does not implement SpendAuditMatcher", func(t *testing.T) {
		des := &mock.Deserializer{}
		sigSvc := &SignatureService{deserializer: des}
		require.NoError(t, sigSvc.MatchSpendIdentity(ctx, Identity("owner"), []byte("ai"), []byte("sig")))
		assert.Equal(t, 1, des.MatchIdentityCallCount())
	})
}

func TestRequest_AppendSpendAuditInfo(t *testing.T) {
	idA := driver.Identity("owner-A")
	idB := driver.Identity("owner-B")
	combinedID := driver.Identity("combined-AB")
	req := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{
								TokenID: &token.ID{TxId: "tx1", Index: 0},
								Senders: []*driver.AuditableIdentity{{Identity: idA, AuditInfo: []byte("old-A")}},
							},
							{
								TokenID: &token.ID{TxId: "tx2", Index: 0},
								Senders: []*driver.AuditableIdentity{{Identity: idB, AuditInfo: []byte("old-B")}},
							},
						},
						OwnerSigners: []driver.AuditableIdentity{
							{Identity: combinedID, AuditInfo: []byte("old-combined")},
						},
					},
				},
			},
		},
	}

	req.AppendSpendAuditInfo(map[string][]byte{
		idA.UniqueID():        []byte("fresh-spend-A"),
		combinedID.UniqueID(): []byte("fresh-spend-combined"),
	})

	assert.Equal(t, []byte("fresh-spend-A"), req.Metadata.Actions[0].TransferMetadata.Inputs[0].SpendAuditInfo)
	assert.Nil(t, req.Metadata.Actions[0].TransferMetadata.Inputs[1].SpendAuditInfo)
	assert.Equal(t, []byte("fresh-spend-combined"), req.Metadata.Actions[0].TransferMetadata.OwnerSigners[0].AuditInfo)
}

func TestMetadata_FilterBy_PreservesSpendAuditInfo(t *testing.T) {
	ws := &mock.WalletService{}
	ws.GetEnrollmentIDReturnsOnCall(0, "bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(1, "charlie", nil)

	md := &Metadata{
		WalletService: ws,
		TokenRequestMetadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{
								TokenID:        &token.ID{TxId: "tx1", Index: 0},
								Senders:        []*driver.AuditableIdentity{{Identity: Identity("alice"), AuditInfo: []byte("old-ai")}},
								SpendAuditInfo: []byte("fresh-spend-ai"),
							},
						},
						Outputs: []*driver.TransferOutputMetadata{
							{
								Receivers: []*driver.AuditableIdentity{{Identity: Identity("bob"), AuditInfo: []byte("bob-ai")}},
							},
						},
					},
				},
			},
		},
	}

	filteredForBob, err := md.FilterBy(t.Context(), "bob")
	require.NoError(t, err)
	require.Len(t, filteredForBob.TokenRequestMetadata.Actions, 1)
	bobIn := filteredForBob.TokenRequestMetadata.Actions[0].TransferMetadata.Inputs[0]
	assert.Nil(t, bobIn.TokenID)
	assert.Equal(t, []byte("fresh-spend-ai"), bobIn.SpendAuditInfo)

	filteredForAlice, err := md.FilterBy(t.Context(), "alice")
	require.NoError(t, err)
	aliceIn := filteredForAlice.TokenRequestMetadata.Actions[0].TransferMetadata.Inputs[0]
	assert.Nil(t, aliceIn.Senders)
	assert.Nil(t, aliceIn.SpendAuditInfo)
}

func TestExtractTransferInputs_SpendAuditInfo(t *testing.T) {
	ctx := t.Context()
	owner := driver.Identity("nymEID-alice")
	oldAI := []byte("audit-info-rh1-revoked")
	freshAI := []byte("audit-info-rh2-active")
	wrongEIDAI := []byte("audit-info-eve")

	newReq := func(des driver.Deserializer, ws driver.WalletService) *Request {
		tms := &mock.TokenManagerService{}
		tms.DeserializerReturns(des)
		tms.WalletServiceReturns(ws)

		return &Request{
			TokenService: &ManagementService{tms: tms},
		}
	}

	action := &mock.TransferAction{}
	action.IsGraphHidingReturns(false)

	t.Run("recovery uses SpendAuditInfo for RH and OwnerAuditInfo when EID matches", func(t *testing.T) {
		des := &mock.Deserializer{}
		ws := &mock.WalletService{}
		ws.GetEIDAndRHCalls(func(_ context.Context, _ driver.Identity, ai []byte) (string, string, error) {
			if string(ai) == string(oldAI) {
				return "alice", "rh1-revoked", nil
			}

			return "alice", "rh2-active", nil
		})

		req := newReq(des, ws)
		md := &TransferMetadata{
			TransferMetadata: &driver.TransferMetadata{
				Inputs: []*driver.TransferInputMetadata{
					{
						TokenID:        &token.ID{TxId: "tx1", Index: 0},
						Senders:        []*driver.AuditableIdentity{{Identity: owner, AuditInfo: oldAI}},
						SpendAuditInfo: freshAI,
					},
				},
			},
		}

		inputs, err := req.extractTransferInputs(ctx, 0, action, md, true)
		require.NoError(t, err)
		require.Len(t, inputs, 1)
		assert.Equal(t, request.ActionType_ACTION_TYPE_TRANSFER, inputs[0].ActionType)
		assert.Equal(t, "alice", inputs[0].EnrollmentID)
		assert.Equal(t, "rh2-active", inputs[0].RevocationHandler)
		assert.Equal(t, freshAI, inputs[0].OwnerAuditInfo)
		assert.Equal(t, 2, des.MatchIdentityCallCount())
	})

	t.Run("rejects SpendAuditInfo with mismatched EID (split-brain attack)", func(t *testing.T) {
		des := &mock.Deserializer{}
		ws := &mock.WalletService{}
		ws.GetEIDAndRHCalls(func(_ context.Context, _ driver.Identity, ai []byte) (string, string, error) {
			if string(ai) == string(oldAI) {
				return "alice", "rh1", nil
			}

			return "eve", "rh2", nil
		})

		req := newReq(des, ws)
		md := &TransferMetadata{
			TransferMetadata: &driver.TransferMetadata{
				Inputs: []*driver.TransferInputMetadata{
					{
						TokenID:        &token.ID{TxId: "tx1", Index: 0},
						Senders:        []*driver.AuditableIdentity{{Identity: owner, AuditInfo: oldAI}},
						SpendAuditInfo: wrongEIDAI,
					},
				},
			},
		}

		_, err := req.extractTransferInputs(ctx, 0, action, md, true)
		require.Error(t, err)
		assert.ErrorContains(t, err, "spend audit info enrollment id [eve] does not match sender enrollment id [alice]")
	})

	t.Run("rejects SpendAuditInfo that fails MatchIdentity", func(t *testing.T) {
		des := &mock.Deserializer{}
		des.MatchIdentityCalls(func(_ context.Context, _ driver.Identity, ai []byte) error {
			if string(ai) == string(freshAI) {
				return errors.New("bad spend audit info")
			}

			return nil
		})
		ws := &mock.WalletService{}
		ws.GetEIDAndRHReturns("alice", "rh1", nil)

		req := newReq(des, ws)
		md := &TransferMetadata{
			TransferMetadata: &driver.TransferMetadata{
				Inputs: []*driver.TransferInputMetadata{
					{
						TokenID:        &token.ID{TxId: "tx1", Index: 0},
						Senders:        []*driver.AuditableIdentity{{Identity: owner, AuditInfo: oldAI}},
						SpendAuditInfo: freshAI,
					},
				},
			},
		}

		_, err := req.extractTransferInputs(ctx, 0, action, md, true)
		require.Error(t, err)
		assert.ErrorContains(t, err, "spend audit info does not match identity")
	})
}
