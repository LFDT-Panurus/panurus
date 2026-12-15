/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package token_test tests metadata.go which provides token transaction metadata filtering and matching functionality.
package token_test

import (
	"context"
	"errors"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	mock2 "github.com/LFDT-Panurus/panurus/token/mock"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMetadata_TestFilterBy tests the FilterBy method of the Metadata struct.
// It verifies that metadata can be correctly filtered based on enrollment IDs.
func TestMetadata_TestFilterBy(t *testing.T) {
	testCases := map[string]func(*testing.T){
		"case0": testFilterByCase0,
		"case1": testFilterByCase1,
	}
	for key, tc := range testCases {
		t.Run(key, tc)
	}
}

// testFilterByCase0 tests filtering metadata for transfer actions.
// It covers various scenarios: filtering by one enrollment ID (sender/receiver), multiple IDs, or an ID that doesn't exist.
func testFilterByCase0(t *testing.T) {
	t.Helper()
	// Case setup:
	// - Two transfers: Alice to Bob, and Charlie to Dave.

	// From Alice to Bob
	aliceToBob := &driver.TransferMetadata{
		Inputs: []*driver.TransferInputMetadata{
			{
				TokenID: &token2.ID{TxId: "pineapple", Index: 0},
				Senders: []*driver.AuditableIdentity{{Identity: token.Identity("Alice"), AuditInfo: []byte("Alice")}},
			},
		},
		Outputs: []*driver.TransferOutputMetadata{
			{
				OutputMetadata: []byte("Bob's output's token metadata"),
				Receivers:      []*driver.AuditableIdentity{{Identity: token.Identity("Bob"), AuditInfo: []byte("Bob")}},
			},
		},
	}
	// From Charlie to Dave
	charlieToDave := &driver.TransferMetadata{
		Inputs: []*driver.TransferInputMetadata{
			{
				TokenID: &token2.ID{TxId: "avocado", Index: 0},
				Senders: []*driver.AuditableIdentity{{Identity: token.Identity("Charlie"), AuditInfo: []byte("Charlie")}},
			},
		},
		Outputs: []*driver.TransferOutputMetadata{
			{
				OutputMetadata: []byte("Dave's output's token metadata"),
				Receivers:      []*driver.AuditableIdentity{{Identity: token.Identity("Dave"), AuditInfo: []byte("Dave")}},
			},
		},
	}

	ws := &mock.WalletService{}
	// Set up sequential returns for GetEnrollmentID to simulate identity resolution for various filter checks.
	ws.GetEnrollmentIDReturnsOnCall(0, "Bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(1, "Charlie", nil)
	ws.GetEnrollmentIDReturnsOnCall(2, "Bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(3, "Charlie", nil)
	ws.GetEnrollmentIDReturnsOnCall(4, "Bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(5, "Charlie", nil)
	ws.GetEnrollmentIDReturnsOnCall(6, "Bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(7, "Charlie", nil)

	metadata := &token.Metadata{
		WalletService: ws,
		TokenRequestMetadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{ActionID: 0, TransferMetadata: aliceToBob},
				{ActionID: 1, TransferMetadata: charlieToDave},
			},
			Application: map[string][]byte{"application": []byte("application")},
		},
		Logger: discardLogger{},
	}

	// Scenario: Filter by Bob. Bob should only see his received transfer and its sender.
	filteredMetadata, err := metadata.FilterBy(t.Context(), "Bob")
	require.NoError(t, err)
	assert.Len(t, filteredMetadata.TokenRequestMetadata.Actions, 2)
	assertEqualTransferMetadata(t, aliceToBob, filteredMetadata.TokenRequestMetadata.Actions[0].TransferMetadata, true)
	assertEmptyTransferMetadata(t, charlieToDave, filteredMetadata.TokenRequestMetadata.Actions[1].TransferMetadata)

	// Scenario: Filter by Charlie. Charlie should only see his received transfer and its sender.
	filteredMetadata, err = metadata.FilterBy(t.Context(), "Charlie")
	require.NoError(t, err)
	assert.Len(t, filteredMetadata.TokenRequestMetadata.Actions, 2)
	assertEmptyTransferMetadata(t, aliceToBob, filteredMetadata.TokenRequestMetadata.Actions[0].TransferMetadata)
	assertEqualTransferMetadata(t, charlieToDave, filteredMetadata.TokenRequestMetadata.Actions[1].TransferMetadata, true)

	// Scenario: Filter by Eve. Eve should not see any transfer metadata.
	filteredMetadata, err = metadata.FilterBy(t.Context(), "Eve")
	require.NoError(t, err)
	assertEmptyTransferMetadata(t, aliceToBob, filteredMetadata.TokenRequestMetadata.Actions[0].TransferMetadata)
	assertEmptyTransferMetadata(t, charlieToDave, filteredMetadata.TokenRequestMetadata.Actions[1].TransferMetadata)

	// Scenario: Filter by both Bob and Charlie. Both should see their respective metadata.
	filteredMetadata, err = metadata.FilterBy(t.Context(), "Bob", "Charlie")
	require.NoError(t, err)
	assertEqualTransferMetadata(t, aliceToBob, filteredMetadata.TokenRequestMetadata.Actions[0].TransferMetadata, true)
	assertEqualTransferMetadata(t, charlieToDave, filteredMetadata.TokenRequestMetadata.Actions[1].TransferMetadata, true)

	// Scenario: No enrollment IDs provided. Should return the original metadata unchanged.
	filteredMetadata, err = metadata.FilterBy(t.Context())
	require.NoError(t, err)
	assertEqualTransferMetadata(t, aliceToBob, filteredMetadata.TokenRequestMetadata.Actions[0].TransferMetadata, false)
	assertEqualTransferMetadata(t, charlieToDave, filteredMetadata.TokenRequestMetadata.Actions[1].TransferMetadata, false)
}

// testFilterByCase1 tests filtering metadata for issue actions.
func testFilterByCase1(t *testing.T) {
	t.Helper()
	// Case setup: Two separate issues for Alice and Bob.

	// Alice's issue
	aliceIssue := &driver.IssueMetadata{
		Issuer: driver.AuditableIdentity{Identity: token.Identity("Issuer"), AuditInfo: []byte("Issuer Audit Info")},
		Outputs: []*driver.IssueOutputMetadata{
			{
				OutputMetadata: []byte("Alice's output's token info"),
				Receivers:      []*driver.AuditableIdentity{{Identity: token.Identity("Alice"), AuditInfo: []byte("Alice")}},
			},
		},
	}
	// Bob's issue
	bobIssue := &driver.IssueMetadata{
		Issuer: driver.AuditableIdentity{Identity: token.Identity("Issuer"), AuditInfo: []byte("Issuer Audit Info")},
		Outputs: []*driver.IssueOutputMetadata{
			{
				OutputMetadata: []byte("Bob's output's token info"),
				Receivers:      []*driver.AuditableIdentity{{Identity: token.Identity("Bob"), AuditInfo: []byte("Bob")}},
			},
		},
	}

	ws := &mock.WalletService{}
	ws.GetEnrollmentIDReturnsOnCall(0, "Alice", nil)
	ws.GetEnrollmentIDReturnsOnCall(1, "Bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(2, "Alice", nil)
	ws.GetEnrollmentIDReturnsOnCall(3, "Bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(4, "Alice", nil)
	ws.GetEnrollmentIDReturnsOnCall(5, "Bob", nil)
	ws.GetEnrollmentIDReturnsOnCall(6, "Alice", nil)
	ws.GetEnrollmentIDReturnsOnCall(7, "Bob", nil)

	metadata := &token.Metadata{
		WalletService: ws,
		TokenRequestMetadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{ActionID: 0, IssueMetadata: aliceIssue},
				{ActionID: 1, IssueMetadata: bobIssue},
			},
		},
		Logger: discardLogger{},
	}

	// Filter by Alice. Only Alice's issue should be present.
	filteredMetadata, err := metadata.FilterBy(t.Context(), "Alice")
	require.NoError(t, err)
	assertEqualIssueMetadata(t, aliceIssue, filteredMetadata.TokenRequestMetadata.Actions[0].IssueMetadata)
	assertEmptyIssueMetadata(t, bobIssue, filteredMetadata.TokenRequestMetadata.Actions[1].IssueMetadata)

	// Filter by Bob. Only Bob's issue should be present.
	filteredMetadata, err = metadata.FilterBy(t.Context(), "Bob")
	require.NoError(t, err)
	assertEmptyIssueMetadata(t, aliceIssue, filteredMetadata.TokenRequestMetadata.Actions[0].IssueMetadata)
	assertEqualIssueMetadata(t, bobIssue, filteredMetadata.TokenRequestMetadata.Actions[1].IssueMetadata)
}

// assertEqualIssueMetadata is a helper to verify that issue metadata has been correctly preserved after filtering.
func assertEqualIssueMetadata(t *testing.T, original, filtered *driver.IssueMetadata) {
	t.Helper()
	assert.Equal(t, original, filtered)
}

// assertEmptyIssueMetadata verifies that metadata not belonging to a party has been cleared.
func assertEmptyIssueMetadata(t *testing.T, original, filtered *driver.IssueMetadata) {
	t.Helper()
	assert.Equal(t, original.Issuer, filtered.Issuer)
	assert.Len(t, original.Outputs, len(filtered.Outputs))
	for i := range len(original.Outputs) {
		assert.Empty(t, filtered.Outputs[i])
	}
}

// assertEmptyTransferMetadata verifies that transfer metadata not belonging to a party has been cleared.
func assertEmptyTransferMetadata(t *testing.T, original, filtered *driver.TransferMetadata) {
	t.Helper()
	for _, input := range filtered.Inputs {
		assert.Nil(t, input.TokenID)
		assert.Nil(t, input.Senders)
	}
	assert.Len(t, original.Outputs, len(filtered.Outputs))
	for i := range len(original.Outputs) {
		assert.Empty(t, filtered.Outputs[i])
	}
}

// assertEqualTransferMetadata verifies that transfer metadata has been correctly preserved or partially filtered.
func assertEqualTransferMetadata(t *testing.T, original, filtered *driver.TransferMetadata, noInputs bool) {
	t.Helper()
	for i, input := range original.Inputs {
		if noInputs {
			assert.Nil(t, filtered.Inputs[i].TokenID)
		} else {
			assert.Equal(t, input.TokenID, filtered.Inputs[i].TokenID)
		}
		assert.Equal(t, input.Senders, filtered.Inputs[i].Senders)
	}
	assert.Equal(t, original.Outputs, filtered.Outputs)
	assert.Equal(t, original.ExtraSigners, filtered.ExtraSigners)
}

// TestMetadata_TestMatchTransferAction tests that TransferMetadata.Match correctly validates a TransferAction.
func TestMetadata_TestMatchTransferAction(t *testing.T) {
	mockIssuer := token.Identity("issuer1")
	signer1 := token.Identity("signer1")

	transferActionWithIssuer := &mock.TransferAction{}
	transferActionWithIssuer.GetIssuerReturns(mockIssuer)
	transferActionWithIssuer.NumInputsReturns(1)
	transferActionWithIssuer.NumOutputsReturns(1)
	transferActionWithIssuer.ExtraSignersReturns([]token.Identity{signer1})

	tests := []struct {
		name          string
		action        *token.TransferAction
		meta          *token.TransferMetadata
		wantErr       bool
		expectedError string
	}{
		{
			name:   "match",
			action: &token.TransferAction{transferActionWithIssuer},
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{
					Issuer: driver.AuditableIdentity{
						Identity: mockIssuer,
					},
					Inputs:  []*driver.TransferInputMetadata{{}},
					Outputs: []*driver.TransferOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{
						{Identity: signer1},
					},
				},
			},
			wantErr: false,
		},
		{
			name:   "nil action",
			action: nil,
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{},
			},
			wantErr:       true,
			expectedError: "nil transfer action",
		},
		{
			name: "validation error",
			action: func() *token.TransferAction {
				a := &mock.TransferAction{}
				a.ValidateReturns(errors.New("validation failed"))

				return &token.TransferAction{a}
			}(),
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{},
			},
			wantErr:       true,
			expectedError: "failed validating transfer action",
		},
		{
			name:   "mismatch inputs",
			action: &token.TransferAction{transferActionWithIssuer},
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{
					Inputs: []*driver.TransferInputMetadata{},
				},
			},
			wantErr:       true,
			expectedError: "expected [0] inputs but got [1]",
		},
		{
			name:   "mismatch outputs",
			action: &token.TransferAction{transferActionWithIssuer},
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{
					Inputs:  []*driver.TransferInputMetadata{{}},
					Outputs: []*driver.TransferOutputMetadata{},
				},
			},
			wantErr:       true,
			expectedError: "expected [0] outputs but got [1]",
		},
		{
			name:   "mismatch extra signers count",
			action: &token.TransferAction{transferActionWithIssuer},
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{
					Inputs:       []*driver.TransferInputMetadata{{}},
					Outputs:      []*driver.TransferOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{},
				},
			},
			wantErr:       true,
			expectedError: "expected [0] extra signers but got [1]",
		},
		{
			name:   "mismatch extra signers",
			action: &token.TransferAction{transferActionWithIssuer},
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{
					Inputs:  []*driver.TransferInputMetadata{{}},
					Outputs: []*driver.TransferOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{
						{Identity: token.Identity("other")},
					},
				},
			},
			wantErr:       true,
			expectedError: "expected extra signer [2SmKENGwc1g33EvYXaxkGw887yekfl1TpU8vP1svz/o=] but got [kjnCsbFKyPwMtSk64mTokc83jkySwm75ZY82AM4yLrY=]",
		},
		{
			name:   "error: mismatch issuer",
			action: &token.TransferAction{transferActionWithIssuer},
			meta: &token.TransferMetadata{
				&driver.TransferMetadata{
					Issuer: driver.AuditableIdentity{
						Identity: token.Identity("other"),
					},
					Inputs:  []*driver.TransferInputMetadata{{}},
					Outputs: []*driver.TransferOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{
						{Identity: signer1},
					},
				},
			},
			wantErr:       true,
			expectedError: "expected issuer [2SmKENGwc1g33EvYXaxkGw887yekfl1TpU8vP1svz/o=] but got [issuer1]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.meta.Match(tt.action)
			if tt.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestMetadata_SpentTokenID tests the SpentTokenID function.
func TestMetadata_SpentTokenID(t *testing.T) {
	issueTokenID := &token2.ID{TxId: "issueTx", Index: 0}
	transferTokenID := &token2.ID{TxId: "transferTx", Index: 1}

	metadata := &token.Metadata{
		TokenRequestMetadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					IssueMetadata: &driver.IssueMetadata{
						Inputs: []*driver.IssueInputMetadata{{TokenID: issueTokenID}},
					},
				},
				{
					ActionID: 1,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{{TokenID: transferTokenID}},
					},
				},
			},
		},
	}

	spentIDs := metadata.SpentTokenID()
	assert.Len(t, spentIDs, 2)
	assert.Contains(t, spentIDs, issueTokenID)
	assert.Contains(t, spentIDs, transferTokenID)

	// Nil input entries (reachable from a decoded message) are skipped, not dereferenced.
	metadata.TokenRequestMetadata.Actions[0].IssueMetadata.Inputs = append(metadata.TokenRequestMetadata.Actions[0].IssueMetadata.Inputs, nil)
	metadata.TokenRequestMetadata.Actions[1].TransferMetadata.Inputs = append(metadata.TokenRequestMetadata.Actions[1].TransferMetadata.Inputs, nil)
	require.NotPanics(t, func() { spentIDs = metadata.SpentTokenID() })
	assert.Len(t, spentIDs, 2)
}

// TestMetadata_Issue_Transfer tests the Issue and Transfer retrieval functions of Metadata.
func TestMetadata_Issue_Transfer(t *testing.T) {
	issueMeta := &driver.IssueMetadata{}
	transferMeta := &driver.TransferMetadata{}
	metadata := &token.Metadata{
		TokenRequestMetadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{ActionID: 0, IssueMetadata: issueMeta},
				{ActionID: 1, TransferMetadata: transferMeta},
			},
		},
	}

	// Test retrieving the first issue metadata.
	issue, err := metadata.Issue(0)
	require.NoError(t, err)
	assert.Equal(t, issueMeta, issue.IssueMetadata)

	// Test out-of-bounds issue index.
	_, err = metadata.Issue(1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "index [1] out of range [0:1]")

	// Test retrieving the first transfer metadata.
	transfer, err := metadata.Transfer(0)
	require.NoError(t, err)
	assert.Equal(t, transferMeta, transfer.TransferMetadata)

	// Test out-of-bounds transfer index.
	_, err = metadata.Transfer(1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "index [1] out of range [0:1]")
}

// TestIssueMetadata_IsOutputAbsent verifies the output presence check for IssueMetadata.
func TestIssueMetadata_IsOutputAbsent(t *testing.T) {
	issueMeta := &token.IssueMetadata{
		IssueMetadata: &driver.IssueMetadata{
			Outputs: []*driver.IssueOutputMetadata{
				{OutputMetadata: []byte("meta")},
				nil,
			},
		},
	}

	assert.False(t, issueMeta.IsOutputAbsent(0))
	assert.True(t, issueMeta.IsOutputAbsent(1))
	assert.True(t, issueMeta.IsOutputAbsent(2))
	assert.True(t, issueMeta.IsOutputAbsent(-1))
}

// TestTransferMetadata_IsOutputInputAbsent verifies output and input presence checks for TransferMetadata.
func TestTransferMetadata_IsOutputInputAbsent(t *testing.T) {
	transferMeta := &token.TransferMetadata{
		TransferMetadata: &driver.TransferMetadata{
			Inputs: []*driver.TransferInputMetadata{
				{Senders: []*driver.AuditableIdentity{{Identity: []byte("sender")}}},
				{Senders: nil},
				nil,
			},
			Outputs: []*driver.TransferOutputMetadata{
				{OutputMetadata: []byte("meta")},
				nil,
			},
		},
	}

	// Test outputs presence.
	assert.False(t, transferMeta.IsOutputAbsent(0))
	assert.True(t, transferMeta.IsOutputAbsent(1))
	assert.True(t, transferMeta.IsOutputAbsent(2))

	// Test inputs presence.
	assert.False(t, transferMeta.IsInputAbsent(0))
	assert.True(t, transferMeta.IsInputAbsent(1))
	assert.True(t, transferMeta.IsInputAbsent(2))
	assert.True(t, transferMeta.IsInputAbsent(3))
}

// TestMetadata_FilterBy_Errors tests error propagation in the FilterBy method.
func TestMetadata_FilterBy_Errors(t *testing.T) {
	ctx := context.Background()
	ws := &mock.WalletService{}
	ws.GetEnrollmentIDReturns("", errors.New("failed getting enrollment ID"))

	metadata := &token.Metadata{
		WalletService: ws,
		Logger:        discardLogger{},
		TokenRequestMetadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					IssueMetadata: &driver.IssueMetadata{
						Outputs: []*driver.IssueOutputMetadata{
							{Receivers: []*driver.AuditableIdentity{{Identity: []byte("receiver")}}},
						},
					},
				},
			},
		},
	}

	// Scenario: WalletService fails to resolve enrollment ID during issue filtering.
	_, err := metadata.FilterBy(ctx, "Bob")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed filtering issue")

	// Scenario: WalletService fails to resolve enrollment ID during transfer filtering.
	metadata.TokenRequestMetadata.Actions = []*driver.ActionMetadataEntry{
		{
			ActionID: 0,
			TransferMetadata: &driver.TransferMetadata{
				Outputs: []*driver.TransferOutputMetadata{
					{Receivers: []*driver.AuditableIdentity{{Identity: []byte("receiver")}}},
				},
			},
		},
	}
	_, err = metadata.FilterBy(ctx, "Bob")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed filtering transfer")
}

// TestIssueMetadata_Match tests that IssueMetadata.Match correctly validates an IssueAction.
func TestIssueMetadata_Match(t *testing.T) {
	issuer1 := token.Identity("issuer1")
	issuer2 := token.Identity("issuer2")
	signer1 := token.Identity("signer1")

	action := &mock.IssueAction{}
	action.GetIssuerReturns(issuer1)
	action.NumInputsReturns(1)
	action.NumOutputsReturns(1)
	action.ExtraSignersReturns([]token.Identity{signer1})

	tests := []struct {
		name          string
		meta          *token.IssueMetadata
		action        *token.IssueAction
		wantErr       bool
		expectedError string
	}{
		{
			name: "match",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{
					Issuer:  driver.AuditableIdentity{Identity: issuer1},
					Inputs:  []*driver.IssueInputMetadata{{}},
					Outputs: []*driver.IssueOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{
						{Identity: signer1},
					},
				},
			},
			action:  token.NewIssueAction(action),
			wantErr: false,
		},
		{
			name: "nil action",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{},
			},
			action:        nil,
			wantErr:       true,
			expectedError: "nil issue action",
		},
		{
			name: "validation error",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{},
			},
			action: func() *token.IssueAction {
				a := &mock.IssueAction{}
				a.ValidateReturns(errors.New("validation failed"))

				return token.NewIssueAction(a)
			}(),
			wantErr:       true,
			expectedError: "failed validating issue action",
		},
		{
			name: "mismatch inputs",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{
					Inputs: []*driver.IssueInputMetadata{},
				},
			},
			action:        token.NewIssueAction(action),
			wantErr:       true,
			expectedError: "expected [0] inputs but got [1]",
		},
		{
			name: "mismatch outputs",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{
					Inputs:  []*driver.IssueInputMetadata{{}},
					Outputs: []*driver.IssueOutputMetadata{},
				},
			},
			action:        token.NewIssueAction(action),
			wantErr:       true,
			expectedError: "expected [0] outputs but got [1]",
		},
		{
			name: "mismatch extra signers count",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{
					Inputs:       []*driver.IssueInputMetadata{{}},
					Outputs:      []*driver.IssueOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{},
				},
			},
			action:        token.NewIssueAction(action),
			wantErr:       true,
			expectedError: "expected [1] extra signers but got [0]",
		},
		{
			name: "mismatch extra signers",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{
					Inputs:  []*driver.IssueInputMetadata{{}},
					Outputs: []*driver.IssueOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{
						{Identity: token.Identity("other")},
					},
				},
			},
			action:        token.NewIssueAction(action),
			wantErr:       true,
			expectedError: "extra signer [kjnCsbFKyPwMtSk64mTokc83jkySwm75ZY82AM4yLrY=] from action not found in metadata",
		},
		{
			name: "mismatch issuer",
			meta: &token.IssueMetadata{
				IssueMetadata: &driver.IssueMetadata{
					Issuer:  driver.AuditableIdentity{Identity: issuer2},
					Inputs:  []*driver.IssueInputMetadata{{}},
					Outputs: []*driver.IssueOutputMetadata{{}},
					ExtraSigners: []driver.AuditableIdentity{
						{Identity: signer1},
					},
				},
			},
			action:        token.NewIssueAction(action),
			wantErr:       true,
			expectedError: "expected issuer [rsmHNvYoUlo66pbKvtlmcSCSUva4NmJtEX1q+N9m+hk=] but got [issuer1]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.meta.Match(tt.action)
			if tt.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// newFilterMetadataByRequest returns a request paying Bob and Charlie in one transfer.
// The wallet service resolves each receiver's enrollment ID from its audit info.
func newFilterMetadataByRequest(t *testing.T) (*token.Request, *driver.TransferMetadata) {
	t.Helper()
	transfer := &driver.TransferMetadata{
		Inputs: []*driver.TransferInputMetadata{
			{
				TokenID: &token2.ID{TxId: "pineapple", Index: 0},
				Senders: []*driver.AuditableIdentity{{Identity: token.Identity("Alice"), AuditInfo: []byte("Alice")}},
			},
		},
		Outputs: []*driver.TransferOutputMetadata{
			{
				OutputMetadata: []byte("Bob's output's token metadata"),
				Receivers:      []*driver.AuditableIdentity{{Identity: token.Identity("Bob"), AuditInfo: []byte("Bob")}},
			},
			{
				OutputMetadata: []byte("Charlie's output's token metadata"),
				Receivers:      []*driver.AuditableIdentity{{Identity: token.Identity("Charlie"), AuditInfo: []byte("Charlie")}},
			},
		},
	}

	ws := &mock.WalletService{}
	ws.GetEnrollmentIDStub = func(_ context.Context, _ driver.Identity, auditInfo []byte) (string, error) {
		return string(auditInfo), nil
	}
	tms := &mock.TokenManagerService{}
	tms.WalletServiceReturns(ws)
	ppm := &mock.PublicParamsManager{}
	ppm.PublicParametersReturns(&mock.PublicParameters{})
	tms.PublicParamsManagerReturns(ppm)
	vault := &mock.Vault{}
	vault.QueryEngineReturns(&mock.QueryEngine{})
	vp := &mock2.VaultProvider{}
	vp.VaultReturns(vault, nil)
	ms, err := token.NewManagementService(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}, tms, discardLogger{}, vp, nil, nil)
	require.NoError(t, err)

	req := token.NewRequest(ms, "an_anchor")
	req.Metadata.Actions = []*driver.ActionMetadataEntry{{ActionID: 0, TransferMetadata: transfer}}

	return req, transfer
}

// TestRequest_FilterMetadataBy_MultipleEIDs verifies that FilterMetadataBy keeps the metadata
// of every passed enrollment ID, as Metadata.FilterBy does (issue #2713).
func TestRequest_FilterMetadataBy_MultipleEIDs(t *testing.T) {
	req, transfer := newFilterMetadataByRequest(t)

	filtered, err := req.FilterMetadataBy(t.Context(), "Bob", "Charlie")
	require.NoError(t, err)
	require.Len(t, filtered.Metadata.Actions, 1)
	assertEqualTransferMetadata(t, transfer, filtered.Metadata.Actions[0].TransferMetadata, true)

	filtered, err = req.FilterMetadataBy(t.Context(), "Charlie")
	require.NoError(t, err)
	got := filtered.Metadata.Actions[0].TransferMetadata
	require.Len(t, got.Outputs, 2)
	assert.Nil(t, got.Outputs[0])
	assert.Equal(t, transfer.Outputs[1], got.Outputs[1])
}

// TestRequest_FilterMetadataBy_NoEIDs verifies that FilterMetadataBy does not panic without
// enrollment IDs and, like Metadata.FilterBy, returns the metadata unfiltered.
func TestRequest_FilterMetadataBy_NoEIDs(t *testing.T) {
	req, transfer := newFilterMetadataByRequest(t)

	var filtered *token.Request
	var err error
	require.NotPanics(t, func() {
		filtered, err = req.FilterMetadataBy(t.Context())
	})
	require.NoError(t, err)
	require.Len(t, filtered.Metadata.Actions, 1)
	assert.Equal(t, transfer, filtered.Metadata.Actions[0].TransferMetadata)
}

// discardLogger is a token.Logger that throws everything away.
type discardLogger struct{}

func (discardLogger) Debugf(string, ...any)                         {}
func (discardLogger) DebugfContext(context.Context, string, ...any) {}
func (discardLogger) Infof(string, ...any)                          {}
func (discardLogger) Warnf(string, ...any)                          {}

// TestRequest_FilterMetadataBy_KeepsOwnerSigners verifies that filtering keeps the owner signers,
// with their audit info only for the parties that also see the senders.
func TestRequest_FilterMetadataBy_KeepsOwnerSigners(t *testing.T) {
	req, transfer := newFilterMetadataByRequest(t)
	transfer.OwnerSigners = []driver.AuditableIdentity{{Identity: token.Identity("C"), AuditInfo: []byte("C audit")}}

	filtered, err := req.FilterMetadataBy(t.Context(), "Bob")
	require.NoError(t, err)
	assert.Equal(t, transfer.OwnerSigners, filtered.Metadata.Actions[0].TransferMetadata.OwnerSigners)

	filtered, err = req.FilterMetadataBy(t.Context(), "Dave")
	require.NoError(t, err)
	assert.Equal(t, []driver.AuditableIdentity{{Identity: token.Identity("C")}}, filtered.Metadata.Actions[0].TransferMetadata.OwnerSigners)
}

// sameOwnerTransferAction is a transfer action that can be same-owner signed.
type sameOwnerTransferAction struct {
	*mock.TransferAction
	sameOwner bool
}

func (a *sameOwnerTransferAction) IsSameOwnerSigned() bool { return a.sameOwner }

// TestTransferMetadata_Match_OwnerSigners verifies that Match requires owner signers exactly when
// the action is same-owner signed.
func TestTransferMetadata_Match_OwnerSigners(t *testing.T) {
	newAction := func() *mock.TransferAction {
		a := &mock.TransferAction{}
		a.NumInputsReturns(2)
		a.NumOutputsReturns(1)

		return a
	}
	signers := []driver.AuditableIdentity{{Identity: token.Identity("C")}}
	for _, tc := range []struct {
		name    string
		action  driver.TransferAction
		signers []driver.AuditableIdentity
		wantErr string
	}{
		{name: "plain action, no owner signers", action: newAction()},
		{name: "plain action with owner signers", action: newAction(), signers: signers, wantErr: "expected same-owner signature [false]"},
		{name: "unflagged action with owner signers", action: &sameOwnerTransferAction{TransferAction: newAction()}, signers: signers, wantErr: "expected same-owner signature [false]"},
		{name: "flagged action with owner signers", action: &sameOwnerTransferAction{TransferAction: newAction(), sameOwner: true}, signers: signers},
		{name: "flagged action without owner signers", action: &sameOwnerTransferAction{TransferAction: newAction(), sameOwner: true}, wantErr: "expected same-owner signature [true]"},
		{name: "flagged action with an empty owner signer", action: &sameOwnerTransferAction{TransferAction: newAction(), sameOwner: true}, signers: []driver.AuditableIdentity{{}}, wantErr: "owner signer [0] is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := &driver.TransferMetadata{
				Inputs:       []*driver.TransferInputMetadata{{}, {}},
				Outputs:      []*driver.TransferOutputMetadata{{}},
				OwnerSigners: tc.signers,
			}
			err := meta.Match(tc.action)
			if tc.wantErr == "" {
				require.NoError(t, err)

				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestMatch_InputTokenIDs checks that Match rejects metadata token IDs that differ from the action's
// input IDs (GHSA-wh8g-22f8-6cqm). The metadata is not signed, so these IDs must not be trusted.
func TestMatch_InputTokenIDs(t *testing.T) {
	id0 := &token2.ID{TxId: "tx0", Index: 0}
	id1 := &token2.ID{TxId: "tx1", Index: 1}
	other := &token2.ID{TxId: "victim", Index: 0}
	sameTxOtherIndex := &token2.ID{TxId: "tx0", Index: 7}
	issuer := token.Identity("issuer")

	tests := []struct {
		name      string
		actionIDs []*token2.ID
		metaIDs   []*token2.ID
		wantErr   string
	}{
		{name: "equal", actionIDs: []*token2.ID{id0, id1}, metaIDs: []*token2.ID{id0, id1}},
		{name: "equal by value, not pointer", actionIDs: []*token2.ID{id0}, metaIDs: []*token2.ID{{TxId: "tx0", Index: 0}}},
		{name: "nil metadata IDs (filtered copy)", actionIDs: []*token2.ID{id0, id1}, metaIDs: []*token2.ID{nil, nil}},
		{name: "one nil, one equal is rejected", actionIDs: []*token2.ID{id0, id1}, metaIDs: []*token2.ID{nil, id1}, wantErr: "missing token ID at input [0]"},
		{name: "nil action IDs (graph hiding)", actionIDs: []*token2.ID{nil}, metaIDs: []*token2.ID{id0}},
		{name: "no action IDs reported", actionIDs: nil, metaIDs: []*token2.ID{id0}},
		{name: "different tx", actionIDs: []*token2.ID{id0}, metaIDs: []*token2.ID{other}, wantErr: "token ID mismatch at input [0]"},
		{name: "same tx, different index", actionIDs: []*token2.ID{id0}, metaIDs: []*token2.ID{sameTxOtherIndex}, wantErr: "token ID mismatch at input [0]"},
		{name: "mismatch on the second input", actionIDs: []*token2.ID{id0, id1}, metaIDs: []*token2.ID{id0, other}, wantErr: "token ID mismatch at input [1]"},
		{name: "metadata swaps the inputs", actionIDs: []*token2.ID{id0, id1}, metaIDs: []*token2.ID{id1, id0}, wantErr: "token ID mismatch at input [0]"},
		{name: "metadata repeats one ID", actionIDs: []*token2.ID{id0, id1}, metaIDs: []*token2.ID{id0, id0}, wantErr: "token ID mismatch at input [1]"},
	}

	for _, tc := range tests {
		t.Run("transfer/"+tc.name, func(t *testing.T) {
			action := &mock.TransferAction{}
			action.GetIssuerReturns(issuer)
			action.NumInputsReturns(len(tc.metaIDs))
			action.NumOutputsReturns(1)
			action.GetInputsReturns(tc.actionIDs)

			inputs := make([]*driver.TransferInputMetadata, len(tc.metaIDs))
			for i, id := range tc.metaIDs {
				inputs[i] = &driver.TransferInputMetadata{TokenID: id}
			}
			meta := &token.TransferMetadata{TransferMetadata: &driver.TransferMetadata{
				Issuer:  driver.AuditableIdentity{Identity: issuer},
				Inputs:  inputs,
				Outputs: []*driver.TransferOutputMetadata{{}},
			}}

			err := meta.Match(&token.TransferAction{TransferAction: action})
			if tc.wantErr == "" {
				require.NoError(t, err)

				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})

		t.Run("issue/"+tc.name, func(t *testing.T) {
			action := &mock.IssueAction{}
			action.GetIssuerReturns(issuer)
			action.NumInputsReturns(len(tc.metaIDs))
			action.NumOutputsReturns(1)
			action.GetInputsReturns(tc.actionIDs)

			inputs := make([]*driver.IssueInputMetadata, len(tc.metaIDs))
			for i, id := range tc.metaIDs {
				inputs[i] = &driver.IssueInputMetadata{TokenID: id}
			}
			meta := &token.IssueMetadata{IssueMetadata: &driver.IssueMetadata{
				Issuer:  driver.AuditableIdentity{Identity: issuer},
				Inputs:  inputs,
				Outputs: []*driver.IssueOutputMetadata{{}},
			}}

			err := meta.Match(token.NewIssueAction(action))
			if tc.wantErr == "" {
				require.NoError(t, err)

				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}

	t.Run("nil input metadata entry is skipped", func(t *testing.T) {
		action := &mock.TransferAction{}
		action.GetIssuerReturns(issuer)
		action.NumInputsReturns(1)
		action.NumOutputsReturns(1)
		action.GetInputsReturns([]*token2.ID{id0})
		meta := &token.TransferMetadata{TransferMetadata: &driver.TransferMetadata{
			Issuer:  driver.AuditableIdentity{Identity: issuer},
			Inputs:  []*driver.TransferInputMetadata{nil},
			Outputs: []*driver.TransferOutputMetadata{{}},
		}}
		require.NoError(t, meta.Match(&token.TransferAction{TransferAction: action}))
	})
}
