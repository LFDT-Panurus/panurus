/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package token tests Request serialization and application metadata handling.
package token

import (
	"context"
	"errors"
	"testing"

	driver2 "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type dummySelector struct{}

func (d dummySelector) Select(ctx context.Context, ownerFilter OwnerFilter, q string, tokenType token.Type) ([]*token.ID, token.Quantity, error) {
	panic("implement me")
}

func (d dummySelector) Close() error {
	panic("implement me")
}

// TestRequestSerialization verifies that a Request can be serialized to bytes and
// deserialized back without data loss. Tests both full serialization (Bytes/FromBytes)
// and audit-specific serialization (MarshalToAudit).
func TestRequestSerialization(t *testing.T) {
	r := NewRequest(nil, "hello world")
	r.Actions = &driver.TokenRequest{
		Actions: []*driver.TypedAction{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue2")},
			{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
		},
		Signatures: []*driver.RequestSignature{
			{
				Action: &driver.ActionSignature{
					ActionID:  0,
					Signature: []byte("signature1"),
				},
			},
			{
				Auditor: &driver.AuditorSignature{
					Identity:  Identity("auditor1"),
					Signature: []byte("signature1"),
				},
			},
		},
	}
	raw, err := r.Bytes()
	require.NoError(t, err)

	r2 := NewRequest(nil, "")
	err = r2.FromBytes(raw)
	require.NoError(t, err)
	raw2, err := r2.Bytes()
	require.NoError(t, err)

	assert.Equal(t, raw, raw2)

	mRaw, err := r.MarshalToAudit()
	require.NoError(t, err)
	mRaw2, err := r2.MarshalToAudit()
	require.NoError(t, err)

	assert.Equal(t, mRaw, mRaw2)
}

// TestRequest_FromBytes_ErrorCases tests error paths in FromBytes method
func TestRequest_FromBytes_ErrorCases(t *testing.T) {
	t.Run("invalid bytes", func(t *testing.T) {
		r := &Request{}
		err := r.FromBytes([]byte("invalid data"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed unmarshaling request")
	})

	t.Run("empty bytes", func(t *testing.T) {
		r := &Request{}
		err := r.FromBytes([]byte{})
		require.Error(t, err)
	})
}

// TestRequest_ApplicationMetadata verifies that ApplicationMetadata correctly retrieves
// metadata values by key, returning nil for non-existent keys.
func TestRequest_ApplicationMetadata(t *testing.T) {
	// Test case: No application metadata set
	request := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Application: map[string][]byte{},
		},
	}

	// Retrieve non-existent metadata
	data := request.ApplicationMetadata("key")
	assert.Nil(t, data)

	// Test case: Application metadata set
	request = &Request{
		Metadata: &driver.TokenRequestMetadata{
			Application: map[string][]byte{
				"key1": []byte("value1"),
				"key2": []byte("value2"),
			},
		},
	}

	// Retrieve existing metadata
	data = request.ApplicationMetadata("key1")
	assert.Equal(t, []byte("value1"), data)

	// Retrieve non-existent metadata
	data = request.ApplicationMetadata("non_existent_key")
	assert.Nil(t, data)
}

// TestRequest_SetApplicationMetadata verifies that SetApplicationMetadata correctly
// stores metadata values, initializing the metadata structure if needed.
func TestRequest_SetApplicationMetadata(t *testing.T) {
	// Test case: No application metadata set
	request := &Request{}

	// Set application metadata
	request.SetApplicationMetadata("key", []byte("value"))

	// Assert metadata set correctly
	assert.NotNil(t, request.Metadata)
	assert.NotNil(t, request.Metadata.Application)
	assert.Equal(t, []byte("value"), request.Metadata.Application["key"])

	// Test case: Application metadata already set
	request = &Request{
		Metadata: &driver.TokenRequestMetadata{
			Application: map[string][]byte{
				"key1": []byte("value1"),
			},
		},
	}

	// Set additional application metadata
	request.SetApplicationMetadata("key2", []byte("value2"))

	// Assert metadata set correctly
	assert.NotNil(t, request.Metadata)
	assert.NotNil(t, request.Metadata.Application)
	assert.Equal(t, []byte("value1"), request.Metadata.Application["key1"])
	assert.Equal(t, []byte("value2"), request.Metadata.Application["key2"])
}

// TestCompileIssueOptions tests the compileIssueOptions function
func TestCompileIssueOptions(t *testing.T) {
	t.Run("no options", func(t *testing.T) {
		opts, err := compileIssueOptions()
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Nil(t, opts.Attributes)
	})

	t.Run("with issue attribute", func(t *testing.T) {
		opts, err := compileIssueOptions(
			WithIssueAttribute("key1", "value1"),
			WithIssueAttribute("key2", 123),
		)
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Equal(t, "value1", opts.Attributes["key1"])
		assert.Equal(t, 123, opts.Attributes["key2"])
	})

	t.Run("with issue metadata", func(t *testing.T) {
		metadata := []byte("test metadata")
		opts, err := compileIssueOptions(
			WithIssueMetadata("meta1", metadata),
		)
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Equal(t, metadata, opts.Attributes[IssueMetadataPrefix+"meta1"])
	})

	t.Run("with error in option", func(t *testing.T) {
		errorOption := func(o *IssueOptions) error {
			return errors.New("test error")
		}
		_, err := compileIssueOptions(errorOption)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "test error")
	})
}

// TestCompileTransferOptions tests the CompileTransferOptions function
func TestCompileTransferOptions(t *testing.T) {
	t.Run("no options", func(t *testing.T) {
		opts, err := CompileTransferOptions()
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Nil(t, opts.Attributes)
		assert.Nil(t, opts.Selector)
		assert.Nil(t, opts.TokenIDs)
	})

	t.Run("with transfer attribute", func(t *testing.T) {
		opts, err := CompileTransferOptions(
			WithTransferAttribute("key1", "value1"),
		)
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Equal(t, "value1", opts.Attributes["key1"])
	})

	t.Run("with transfer metadata", func(t *testing.T) {
		metadata := []byte("transfer metadata")
		opts, err := CompileTransferOptions(
			WithTransferMetadata("meta1", metadata),
		)
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Equal(t, metadata, opts.Attributes[TransferMetadataPrefix+"meta1"])
	})

	t.Run("with public transfer metadata", func(t *testing.T) {
		metadata := []byte("public metadata")
		opts, err := CompileTransferOptions(
			WithPublicTransferMetadata("public1", metadata),
		)
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Equal(t, metadata, opts.Attributes[TransferMetadataPrefix+PublicMetadataPrefix+"public1"])
	})

	t.Run("with public issue metadata", func(t *testing.T) {
		metadata := []byte("public issue metadata")
		opts, err := compileIssueOptions(
			WithPublicIssueMetadata("public1", metadata),
		)
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Equal(t, metadata, opts.Attributes[IssueMetadataPrefix+PublicMetadataPrefix+"public1"])
	})

	t.Run("with token selector", func(t *testing.T) {
		mockSelector := &dummySelector{}
		opts, err := CompileTransferOptions(
			WithTokenSelector(mockSelector),
		)
		require.NoError(t, err)
		assert.NotNil(t, opts)
		assert.Equal(t, mockSelector, opts.Selector)
	})

	t.Run("with error in option", func(t *testing.T) {
		errorOption := func(o *TransferOptions) error {
			return errors.New("test transfer error")
		}
		_, err := CompileTransferOptions(errorOption)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "test transfer error")
	})
}

// TestWithTokenIDs tests the WithTokenIDs option
func TestWithTokenIDs(t *testing.T) {
	tokenID1 := &token.ID{TxId: "tx1", Index: 0}
	tokenID2 := &token.ID{TxId: "tx2", Index: 1}

	opts, err := CompileTransferOptions(
		WithTokenIDs(tokenID1, tokenID2),
	)
	require.NoError(t, err)
	assert.NotNil(t, opts)
	assert.Len(t, opts.TokenIDs, 2)
	assert.Equal(t, tokenID1, opts.TokenIDs[0])
	assert.Equal(t, tokenID2, opts.TokenIDs[1])
}

// TestWithRestRecipientIdentity tests the WithRestRecipientIdentity option
func TestWithRestRecipientIdentity(t *testing.T) {
	recipientData := &RecipientData{
		Identity: []byte("recipient identity"),
	}

	opts, err := CompileTransferOptions(
		WithRestRecipientIdentity(recipientData),
	)
	require.NoError(t, err)
	assert.NotNil(t, opts)
	assert.Equal(t, recipientData, opts.RestRecipientIdentity)
}

// TestRequest_ID tests the ID method
func TestRequest_ID(t *testing.T) {
	r := &Request{
		Anchor: "test-anchor-123",
	}
	assert.Equal(t, RequestAnchor("test-anchor-123"), r.ID())
}

// TestRequest_String tests the String method
func TestRequest_String(t *testing.T) {
	r := &Request{
		Anchor: "test-anchor",
	}
	assert.Equal(t, "test-anchor", r.String())
}

// TestRequest_SetTokenService tests SetTokenService
func TestRequest_SetTokenService(t *testing.T) {
	r := &Request{}
	tms := &ManagementService{
		id: TMSID{Network: "test"},
	}

	r.SetTokenService(tms)
	assert.Equal(t, tms, r.TokenService)
}

// TestRequest_AddAuditorSignature tests AddAuditorSignature
func TestRequest_AddAuditorSignature(t *testing.T) {
	r := &Request{
		Actions: &driver.TokenRequest{},
	}

	identity := Identity("auditor1")
	signature := []byte("signature1")

	r.AddAuditorSignature(identity, signature)

	require.Len(t, r.Actions.Signatures, 1)
	require.NotNil(t, r.Actions.Signatures[0].Auditor)
	assert.Equal(t, identity, r.Actions.Signatures[0].Auditor.Identity)
	assert.Equal(t, signature, r.Actions.Signatures[0].Auditor.Signature)

	// Add another
	r.AddAuditorSignature(Identity("auditor2"), []byte("sig2"))
	require.Len(t, r.Actions.Signatures, 2)
	require.NotNil(t, r.Actions.Signatures[1].Auditor)
}

// TestRequest_AllApplicationMetadata tests AllApplicationMetadata
func TestRequest_AllApplicationMetadata(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Application: map[string][]byte{
				"key1": []byte("value1"),
				"key2": []byte("value2"),
			},
		},
	}

	metadata := r.AllApplicationMetadata()
	assert.Len(t, metadata, 2)
	assert.Equal(t, []byte("value1"), metadata["key1"])
	assert.Equal(t, []byte("value2"), metadata["key2"])
}

// TestRequest_MarshalToSign tests MarshalToSign
func TestRequest_MarshalToSign(t *testing.T) {
	r := &Request{
		Anchor: "test-anchor",
		Actions: &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		},
	}

	data, err := r.MarshalToSign()
	require.NoError(t, err)
	assert.NotNil(t, data)
	assert.NotEmpty(t, data)
}

// TestRequest_RequestToBytes tests RequestToBytes
func TestRequest_RequestToBytes(t *testing.T) {
	r := &Request{
		Anchor: "test-anchor",
		Actions: &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		},
	}

	data, err := r.RequestToBytes()
	require.NoError(t, err)
	assert.NotNil(t, data)
	assert.NotEmpty(t, data)
}

// TestRequest_Issues tests Issues method with empty metadata
func TestRequest_Issues_Empty(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{},
		},
	}

	issues := r.Issues()
	assert.Empty(t, issues)
}

// TestRequest_Transfers tests Transfers method with empty metadata
func TestRequest_Transfers_Empty(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{},
		},
	}

	transfers := r.Transfers()
	assert.Empty(t, transfers)
}

// TestRequest_TransferSigners tests TransferSigners with empty metadata
func TestRequest_TransferSigners_Empty(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{},
		},
	}

	signers := r.TransferSigners()
	assert.Empty(t, signers)
}

// TestRequest_IssueSigners tests IssueSigners with empty metadata
func TestRequest_IssueSigners_Empty(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{},
		},
	}

	signers := r.IssueSigners()
	assert.Empty(t, signers)
}

// TestNewRequestFromBytes tests NewRequestFromBytes function
func TestNewRequestFromBytes(t *testing.T) {
	t.Run("valid request", func(t *testing.T) {
		// Create a request and serialize it
		original := NewRequest(nil, "test-anchor")
		original.Actions = &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		}

		actionsBytes, err := original.Actions.Bytes()
		require.NoError(t, err)

		metadataBytes, err := original.Metadata.Bytes()
		require.NoError(t, err)

		// Deserialize using NewRequestFromBytes
		restored, err := NewRequestFromBytes(nil, "test-anchor", actionsBytes, metadataBytes)
		require.NoError(t, err)
		assert.NotNil(t, restored)
		assert.Equal(t, RequestAnchor("test-anchor"), restored.Anchor)
		assert.NotNil(t, restored.Actions)
		assert.NotNil(t, restored.Metadata)
	})

	t.Run("empty metadata", func(t *testing.T) {
		original := NewRequest(nil, "test-anchor")
		original.Actions = &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		}

		actionsBytes, err := original.Actions.Bytes()
		require.NoError(t, err)

		// Deserialize with empty metadata
		restored, err := NewRequestFromBytes(nil, "test-anchor", actionsBytes, nil)
		require.NoError(t, err)
		assert.NotNil(t, restored)
		assert.Equal(t, RequestAnchor("test-anchor"), restored.Anchor)
	})

	t.Run("invalid actions", func(t *testing.T) {
		_, err := NewRequestFromBytes(nil, "test-anchor", []byte("invalid"), nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed unmarshalling token request")
	})

	t.Run("invalid metadata", func(t *testing.T) {
		original := NewRequest(nil, "test-anchor")
		original.Actions = &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		}

		actionsBytes, err := original.Actions.Bytes()
		require.NoError(t, err)

		_, err = NewRequestFromBytes(nil, "test-anchor", actionsBytes, []byte("invalid"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed unmarshalling token request metadata")
	})
}

// TestNewFullRequestFromBytes tests NewFullRequestFromBytes function
func TestNewFullRequestFromBytes(t *testing.T) {
	t.Run("valid request", func(t *testing.T) {
		// Create and serialize a full request
		original := NewRequest(nil, "test-anchor")
		original.Actions = &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		}

		fullBytes, err := original.Bytes()
		require.NoError(t, err)

		// Deserialize using NewFullRequestFromBytes
		restored, err := NewFullRequestFromBytes(nil, fullBytes)
		require.NoError(t, err)
		assert.NotNil(t, restored)
		assert.Equal(t, original.Anchor, restored.Anchor)
	})

	t.Run("invalid bytes", func(t *testing.T) {
		_, err := NewFullRequestFromBytes(nil, []byte("invalid"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to unmarshal request")
	})
}

// TestRequest_Issue tests the Issue function
func TestRequest_Issue(t *testing.T) {
	ctx := t.Context()

	t.Run("nil wallet", func(t *testing.T) {
		req := NewRequest(nil, "test-anchor")
		_, err := req.Issue(ctx, nil, Identity("receiver"), "USD", 100)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "wallet is nil")
	})

	t.Run("empty type", func(t *testing.T) {
		req := NewRequest(nil, "test-anchor")
		wallet := &IssuerWallet{}
		_, err := req.Issue(ctx, wallet, Identity("receiver"), "", 100)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "type is empty")
	})

	t.Run("zero quantity", func(t *testing.T) {
		req := NewRequest(nil, "test-anchor")
		wallet := &IssuerWallet{}
		_, err := req.Issue(ctx, wallet, Identity("receiver"), "USD", 0)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "q is zero")
	})

	t.Run("none receiver", func(t *testing.T) {
		// Setup mocks
		mockPP := &driver2.PublicParameters{}
		mockPP.MaxTokenValueReturns(1000000)

		mockPPM := &driver2.PublicParamsManager{}
		mockPPM.PublicParametersReturns(mockPP)

		tms := &ManagementService{
			publicParametersManager: &PublicParametersManager{
				ppm: mockPPM,
				pp:  &PublicParameters{PublicParameters: mockPP},
			},
		}
		req := NewRequest(tms, "test-anchor")

		mockWallet := &IssuerWallet{}
		_, err := req.Issue(ctx, mockWallet, Identity(nil), "USD", 100)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "all recipients should be defined")
	})

	t.Run("quantity exceeds max token value", func(t *testing.T) {
		// Setup mocks
		mockPP := &driver2.PublicParameters{}
		mockPP.MaxTokenValueReturns(100)

		mockPPM := &driver2.PublicParamsManager{}
		mockPPM.PublicParametersReturns(mockPP)

		tms := &ManagementService{
			publicParametersManager: &PublicParametersManager{
				ppm: mockPPM,
				pp:  &PublicParameters{PublicParameters: mockPP},
			},
		}
		req := NewRequest(tms, "test-anchor")

		mockWallet := &IssuerWallet{}
		_, err := req.Issue(ctx, mockWallet, Identity("receiver"), "USD", 200)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "q is larger than max token value")
	})
}

// TestRequest_Transfer tests the Transfer function
func TestRequest_Transfer(t *testing.T) {
	ctx := t.Context()

	t.Run("zero value", func(t *testing.T) {
		req := NewRequest(nil, "test-anchor")
		wallet := &OwnerWallet{}
		_, err := req.Transfer(ctx, wallet, "USD", []uint64{0, 100}, []Identity{Identity("receiver1"), Identity("receiver2")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "value is zero")
	})

	t.Run("multiple zero values", func(t *testing.T) {
		req := NewRequest(nil, "test-anchor")
		wallet := &OwnerWallet{}
		_, err := req.Transfer(ctx, wallet, "USD", []uint64{100, 0}, []Identity{Identity("receiver1"), Identity("receiver2")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "value is zero")
	})
}

// TestRequest_Redeem tests the Redeem function
func TestRequest_Redeem(t *testing.T) {
	// Redeem internally calls prepareTransfer which validates zero values
	// The validation happens in the Transfer path, so we test it there
	// Redeem-specific logic would require extensive mocking of TransferService
	t.Skip("Redeem requires extensive mocking - covered by integration tests")
}

// TestRequest_Upgrade tests the Upgrade function
func TestRequest_Upgrade(t *testing.T) {
	ctx := t.Context()

	t.Run("nil wallet", func(t *testing.T) {
		req := NewRequest(nil, "test-anchor")
		_, err := req.Upgrade(ctx, nil, Identity("receiver"), nil, nil, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "wallet is nil")
	})

	t.Run("empty tokens", func(t *testing.T) {
		req := NewRequest(nil, "test-anchor")
		wallet := &IssuerWallet{}
		_, err := req.Upgrade(ctx, wallet, Identity("receiver"), nil, []token.LedgerToken{}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tokens is empty")
	})
}

// TestRequest_IsValid tests the IsValid function
func TestRequest_IsValid(t *testing.T) {
	ctx := t.Context()

	t.Run("nil token service", func(t *testing.T) {
		req := &Request{
			TokenService: nil,
			Actions:      &driver.TokenRequest{},
			Metadata:     &driver.TokenRequestMetadata{},
		}
		err := req.IsValid(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid token service in request")
	})

	t.Run("nil actions", func(t *testing.T) {
		req := &Request{
			TokenService: &ManagementService{},
			Actions:      nil,
			Metadata:     &driver.TokenRequestMetadata{},
		}
		err := req.IsValid(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid actions in request")
	})

	t.Run("nil metadata", func(t *testing.T) {
		req := &Request{
			TokenService: &ManagementService{},
			Actions:      &driver.TokenRequest{},
			Metadata:     nil,
		}
		err := req.IsValid(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid metadata in request")
	})
}

// TestRequest_Outputs tests the Outputs function
func TestRequest_Outputs(t *testing.T) {
	// Outputs requires extensive mocking of IssueService, TransferService, and metadata
	// The function is better covered by integration tests
	t.Skip("Outputs requires extensive mocking - covered by integration tests")
}

// Note: Counterfeiter-generated mocks are used from driver/mock package:
// - TokenManagerService: driver/mock/tms.go
// - IssueAction: driver/mock/ia.go

// TestRequest_Issues tests Issues method with populated metadata
func TestRequest_Issues(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					IssueMetadata: &driver.IssueMetadata{
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer1"),
						},
						Outputs: []*driver.IssueOutputMetadata{
							{
								Receivers: []*driver.AuditableIdentity{
									{Identity: Identity("recipient1")},
								},
							},
						},
						ExtraSigners: []driver.AuditableIdentity{
							{Identity: Identity("signer1")},
						},
					},
				},
				{
					ActionID: 1,
					IssueMetadata: &driver.IssueMetadata{
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer2"),
						},
						Outputs: []*driver.IssueOutputMetadata{
							{
								Receivers: []*driver.AuditableIdentity{
									{Identity: Identity("recipient2")},
								},
							},
						},
					},
				},
			},
		},
	}

	issues := r.Issues()
	require.Len(t, issues, 2)
	assert.Equal(t, Identity("issuer1"), issues[0].Issuer)
	assert.Len(t, issues[0].Receivers, 1)
	assert.Equal(t, Identity("recipient1"), issues[0].Receivers[0])
	assert.Len(t, issues[0].ExtraSigners, 1)
	assert.Equal(t, Identity("signer1"), issues[0].ExtraSigners[0])

	assert.Equal(t, Identity("issuer2"), issues[1].Issuer)
	assert.Len(t, issues[1].Receivers, 1)
	assert.Equal(t, Identity("recipient2"), issues[1].Receivers[0])
}

// TestRequest_Transfers tests Transfers method with populated metadata
func TestRequest_Transfers(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{
								Senders: []*driver.AuditableIdentity{
									{Identity: Identity("sender1")},
								},
							},
						},
						Outputs: []*driver.TransferOutputMetadata{
							{
								Receivers: []*driver.AuditableIdentity{
									{Identity: Identity("receiver1")},
								},
							},
						},
						ExtraSigners: []driver.AuditableIdentity{
							{Identity: Identity("extra1")},
						},
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer1"),
						},
					},
				},
			},
		},
	}

	transfers := r.Transfers()
	require.Len(t, transfers, 1)
	assert.Len(t, transfers[0].Senders, 1)
	assert.Equal(t, Identity("sender1"), transfers[0].Senders[0])
	assert.Len(t, transfers[0].Receivers, 1)
	assert.Equal(t, Identity("receiver1"), transfers[0].Receivers[0])
	assert.Len(t, transfers[0].ExtraSigners, 1)
	assert.Equal(t, Identity("extra1"), transfers[0].ExtraSigners[0])
	assert.Equal(t, Identity("issuer1"), transfers[0].Issuer)
}

// TestRequest_TransferSigners tests TransferSigners with populated metadata
func TestRequest_TransferSigners(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{
								Senders: []*driver.AuditableIdentity{
									{Identity: Identity("sender1")},
									{Identity: Identity("sender2")},
								},
							},
						},
						Outputs: []*driver.TransferOutputMetadata{
							{
								Receivers: []*driver.AuditableIdentity{
									{Identity: Identity("receiver1")},
								},
							},
						},
						ExtraSigners: []driver.AuditableIdentity{
							{Identity: Identity("extra1")},
						},
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer1"),
						},
					},
				},
			},
		},
	}

	signers := r.TransferSigners()
	require.Len(t, signers, 4) // 2 senders + 1 issuer + 1 extra
	assert.Equal(t, Identity("sender1"), signers[0])
	assert.Equal(t, Identity("sender2"), signers[1])
	assert.Equal(t, Identity("issuer1"), signers[2])
	assert.Equal(t, Identity("extra1"), signers[3])
}

// TestRequest_IssueSigners tests IssueSigners with populated metadata
func TestRequest_IssueSigners(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					IssueMetadata: &driver.IssueMetadata{
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer1"),
						},
						ExtraSigners: []driver.AuditableIdentity{
							{Identity: Identity("extra1")},
							{Identity: Identity("extra2")},
						},
					},
				},
				{
					ActionID: 1,
					IssueMetadata: &driver.IssueMetadata{
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer2"),
						},
					},
				},
			},
		},
	}

	signers := r.IssueSigners()
	require.Len(t, signers, 4) // 2 issuers + 2 extras
	assert.Equal(t, Identity("issuer1"), signers[0])
	assert.Equal(t, Identity("extra1"), signers[1])
	assert.Equal(t, Identity("extra2"), signers[2])
	assert.Equal(t, Identity("issuer2"), signers[3])
}

// TestRequest_AppendSignatures tests AppendSignatures method
func TestRequest_AppendSignatures(t *testing.T) {
	r := &Request{
		Actions: &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
			},
		},
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					IssueMetadata: &driver.IssueMetadata{
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer1"),
						},
					},
				},
				{
					ActionID: 1,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{
								Senders: []*driver.AuditableIdentity{
									{Identity: Identity("sender1")},
								},
							},
						},
						Outputs: []*driver.TransferOutputMetadata{
							{
								Receivers: []*driver.AuditableIdentity{
									{Identity: Identity("receiver1")},
								},
							},
						},
					},
				},
			},
		},
		TokenService: &ManagementService{
			logger: noopLogger{},
		},
	}

	// Test with all signatures present
	sigmas := map[string][]byte{
		Identity("issuer1").UniqueID(): []byte("sig1"),
		Identity("sender1").UniqueID(): []byte("sig2"),
	}

	allPresent := r.AppendSignatures(sigmas)
	assert.True(t, allPresent)
	require.Len(t, r.Actions.Signatures, 2)
	require.NotNil(t, r.Actions.Signatures[0].Action)
	require.NotNil(t, r.Actions.Signatures[1].Action)
	assert.Equal(t, []byte("sig1"), r.Actions.Signatures[0].Action.Signature)
	assert.Equal(t, uint32(0), r.Actions.Signatures[0].Action.ActionID)
	assert.Equal(t, []byte("sig2"), r.Actions.Signatures[1].Action.Signature)
	assert.Equal(t, uint32(1), r.Actions.Signatures[1].Action.ActionID)

	// Test with missing signature
	r.Actions.Signatures = nil
	sigmas = map[string][]byte{
		Identity("issuer1").UniqueID(): []byte("sig1"),
	}

	allPresent = r.AppendSignatures(sigmas)
	assert.False(t, allPresent)
	require.Len(t, r.Actions.Signatures, 2)
	require.NotNil(t, r.Actions.Signatures[0].Action)
	require.NotNil(t, r.Actions.Signatures[1].Action)
	assert.Equal(t, []byte("sig1"), r.Actions.Signatures[0].Action.Signature)
	assert.Nil(t, r.Actions.Signatures[1].Action.Signature)
}

// TestRequest_AppendSignatures_PreservesAuditorSignatures tests that AppendSignatures
// keeps auditor signatures attached before it is called
func TestRequest_AppendSignatures_PreservesAuditorSignatures(t *testing.T) {
	r := &Request{
		Actions: &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		},
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					IssueMetadata: &driver.IssueMetadata{
						Issuer: driver.AuditableIdentity{
							Identity: Identity("issuer1"),
						},
					},
				},
			},
		},
		TokenService: &ManagementService{
			logger: noopLogger{},
		},
	}

	r.AddAuditorSignature(Identity("auditor1"), []byte("auditor-sig"))

	allPresent := r.AppendSignatures(map[string][]byte{
		Identity("issuer1").UniqueID(): []byte("sig1"),
	})
	assert.True(t, allPresent)
	require.Len(t, r.Actions.Signatures, 2)
	require.NotNil(t, r.Actions.Signatures[0].Auditor)
	assert.Equal(t, Identity("auditor1"), r.Actions.Signatures[0].Auditor.Identity)
	assert.Equal(t, []byte("auditor-sig"), r.Actions.Signatures[0].Auditor.Signature)
	require.NotNil(t, r.Actions.Signatures[1].Action)
	assert.Equal(t, []byte("sig1"), r.Actions.Signatures[1].Action.Signature)

	// calling AppendSignatures again appends another action signature and
	// leaves the auditor signature in place
	allPresent = r.AppendSignatures(map[string][]byte{
		Identity("issuer1").UniqueID(): []byte("sig2"),
	})
	assert.True(t, allPresent)
	require.Len(t, r.Actions.Signatures, 3)
	require.NotNil(t, r.Actions.Signatures[0].Auditor)
	assert.Equal(t, Identity("auditor1"), r.Actions.Signatures[0].Auditor.Identity)
	require.NotNil(t, r.Actions.Signatures[2].Action)
	assert.Equal(t, []byte("sig2"), r.Actions.Signatures[2].Action.Signature)
}

// TestRequest_cleanupInputIDs tests the cleanupInputIDs utility function
func TestRequest_cleanupInputIDs(t *testing.T) {
	r := &Request{}

	// Test with nil values
	input := []*token.ID{
		{TxId: "tx1", Index: 0},
		nil,
		{TxId: "tx2", Index: 1},
		nil,
		{TxId: "tx3", Index: 2},
	}

	result := r.cleanupInputIDs(input)
	require.Len(t, result, 3)
	assert.Equal(t, "tx1", result[0].TxId)
	assert.Equal(t, "tx2", result[1].TxId)
	assert.Equal(t, "tx3", result[2].TxId)

	// Test with no nil values
	input = []*token.ID{
		{TxId: "tx1", Index: 0},
		{TxId: "tx2", Index: 1},
	}

	result = r.cleanupInputIDs(input)
	require.Len(t, result, 2)

	// Test with all nil values
	input = []*token.ID{nil, nil, nil}
	result = r.cleanupInputIDs(input)
	assert.Empty(t, result)

	// Test with empty slice
	input = []*token.ID{}
	result = r.cleanupInputIDs(input)
	assert.Empty(t, result)
}

// TestRequest_GetMetadata tests GetMetadata method
func TestRequest_GetMetadata(t *testing.T) {
	mockTokensService := &driver2.TokensService{}
	mockWalletService := &driver2.WalletService{}
	mockTMS := &driver2.TokenManagerService{}
	mockTMS.TokensServiceReturns(mockTokensService)
	mockTMS.WalletServiceReturns(mockWalletService)

	tms := &ManagementService{
		tms:    mockTMS,
		logger: noopLogger{},
	}

	r := &Request{
		TokenService: tms,
		Metadata: &driver.TokenRequestMetadata{
			Application: map[string][]byte{"key": []byte("value")},
		},
	}

	metadata, err := r.GetMetadata()
	require.NoError(t, err)
	assert.NotNil(t, metadata)
	assert.Equal(t, mockTokensService, metadata.TokenService)
	assert.Equal(t, mockWalletService, metadata.WalletService)
	assert.Equal(t, r.Metadata, metadata.TokenRequestMetadata)
	assert.NotNil(t, metadata.Logger)
}

// TestRequest_PublicParamsHash tests PublicParamsHash method
func TestRequest_PublicParamsHash(t *testing.T) {
	expectedHash := PPHash("test-hash-123")
	mockPPM := &driver2.PublicParamsManager{}
	mockPPM.PublicParamsHashReturns(expectedHash)

	tms := &ManagementService{
		publicParametersManager: &PublicParametersManager{
			ppm: mockPPM,
		},
	}

	r := &Request{
		TokenService: tms,
	}

	hash := r.PublicParamsHash()
	assert.Equal(t, expectedHash, hash)
}

// TestRequest_AuditRecord_OwnerAuditInfo checks how AuditRecord fills an input's
// audit info: from the request, falling back to the local store for an upgrade
// input, which is the only kind reaching it with none.
func TestRequest_AuditRecord_OwnerAuditInfo(t *testing.T) {
	ctx := t.Context()
	owner := Identity("owner1")
	metadataAuditInfo := []byte("audit-info-from-metadata")
	localAuditInfo := []byte("audit-info-from-wallet-service")
	const differsMsg = "differs from the locally stored one"
	const lookupFailedMsg = "failed getting the local audit info"

	// no output keeps the action deobfuscation out of play
	newTransferRequest := func(t *testing.T, senderAuditInfo []byte) (*Request, *driver2.WalletService, *testRecorder) {
		t.Helper()
		transferAction := &driver2.TransferAction{}
		transferAction.NumInputsReturns(1)
		transferAction.NumOutputsReturns(0)

		transferService := &driver2.TransferService{}
		transferService.DeserializeTransferActionReturns(transferAction, nil)

		tms := &driver2.TokenManagerService{}
		tms.TransferServiceReturns(transferService)

		return newAuditRecordRequest(t, tms, &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
			},
		}, &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{
								TokenID: &token.ID{TxId: "tx1", Index: 0},
								Senders: []*driver.AuditableIdentity{
									{Identity: owner, AuditInfo: senderAuditInfo},
								},
							},
						},
					},
				},
			},
		}, owner)
	}

	newUpgradeRequest := func(t *testing.T) (*Request, *driver2.WalletService, *testRecorder) {
		t.Helper()
		issueAction := &driver2.IssueAction{}
		issueAction.NumInputsReturns(1)
		issueAction.NumOutputsReturns(0)

		issueService := &driver2.IssueService{}
		issueService.DeserializeIssueActionReturns(issueAction, nil)

		tms := &driver2.TokenManagerService{}
		tms.IssueServiceReturns(issueService)

		return newAuditRecordRequest(t, tms, &driver.TokenRequest{
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue1")},
			},
		}, &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					IssueMetadata: &driver.IssueMetadata{
						Inputs: []*driver.IssueInputMetadata{
							{TokenID: &token.ID{TxId: "tx1", Index: 0}},
						},
					},
				},
			},
		}, owner)
	}

	// the case the change is about: the enrollment id has to resolve from the
	// blob stored next to it
	t.Run("the two sources disagree", func(t *testing.T) {
		req, walletService, rec := newTransferRequest(t, metadataAuditInfo)
		record, err := req.AuditRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, record.Inputs.Count())

		in := record.Inputs.At(0)
		assert.Equal(t, metadataAuditInfo, in.OwnerAuditInfo)
		assert.Equal(t, eidFor(metadataAuditInfo), in.EnrollmentID)
		assert.Equal(t, rhFor(metadataAuditInfo), in.RevocationHandler)
		assert.NotEqual(t, eidFor(localAuditInfo), in.EnrollmentID)
		// still read, to notice the disagreement
		assert.Equal(t, 1, walletService.GetAuditInfoCallCount())
		assert.Len(t, rec.MessagesContaining(differsMsg), 1)
	})

	t.Run("the two sources agree", func(t *testing.T) {
		req, walletService, rec := newTransferRequest(t, localAuditInfo)
		record, err := req.AuditRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, record.Inputs.Count())

		in := record.Inputs.At(0)
		assert.Equal(t, localAuditInfo, in.OwnerAuditInfo)
		assert.Equal(t, eidFor(localAuditInfo), in.EnrollmentID)
		assert.Equal(t, 1, walletService.GetAuditInfoCallCount())
		assert.Empty(t, rec.MessagesContaining(differsMsg))
	})

	// a counterparty's owner: the auditor stores no copy
	t.Run("the local store has no copy", func(t *testing.T) {
		req, walletService, rec := newTransferRequest(t, metadataAuditInfo)
		walletService.GetAuditInfoReturns(nil, nil)

		record, err := req.AuditRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, record.Inputs.Count())

		in := record.Inputs.At(0)
		assert.Equal(t, metadataAuditInfo, in.OwnerAuditInfo)
		assert.Equal(t, eidFor(metadataAuditInfo), in.EnrollmentID)
		assert.Empty(t, rec.MessagesContaining(differsMsg))
	})

	t.Run("the local lookup fails for a transfer input", func(t *testing.T) {
		req, walletService, rec := newTransferRequest(t, metadataAuditInfo)
		walletService.GetAuditInfoReturns(nil, errors.New("store unavailable"))

		record, err := req.AuditRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, record.Inputs.Count())

		in := record.Inputs.At(0)
		assert.Equal(t, metadataAuditInfo, in.OwnerAuditInfo)
		assert.Equal(t, eidFor(metadataAuditInfo), in.EnrollmentID)
		assert.Len(t, rec.MessagesContaining(lookupFailedMsg), 1)
	})

	t.Run("an upgrade input falls back to the local store", func(t *testing.T) {
		req, walletService, _ := newUpgradeRequest(t)

		record, err := req.AuditRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, record.Inputs.Count())
		assert.Equal(t, localAuditInfo, record.Inputs.At(0).OwnerAuditInfo)
		assert.Equal(t, 1, walletService.GetAuditInfoCallCount())
	})

	t.Run("an upgrade input with no audit info anywhere", func(t *testing.T) {
		req, walletService, _ := newUpgradeRequest(t)
		walletService.GetAuditInfoReturns(nil, nil)

		record, err := req.AuditRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, record.Inputs.Count())
		assert.Empty(t, record.Inputs.At(0).OwnerAuditInfo)
	})

	t.Run("the local lookup fails for an upgrade input", func(t *testing.T) {
		req, walletService, _ := newUpgradeRequest(t)
		walletService.GetAuditInfoReturns(nil, errors.New("store unavailable"))

		_, err := req.AuditRecord(ctx)
		require.ErrorContains(t, err, "store unavailable")
	})

	// the stored token, not the metadata sender, names the owner and enrollment id
	t.Run("owner and enrollment ID come from the stored token", func(t *testing.T) {
		req, _, _ := newTransferRequest(t, metadataAuditInfo)
		req.Metadata.Actions[0].TransferMetadata.Inputs[0].Senders[0].Identity = Identity("mallory")

		record, err := req.AuditRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, record.Inputs.Count())

		in := record.Inputs.At(0)
		assert.Equal(t, owner, in.Owner)
		assert.Equal(t, eidFor(metadataAuditInfo), in.EnrollmentID)
	})

	t.Run("enrollment ID resolution failure is returned", func(t *testing.T) {
		req, walletService, _ := newTransferRequest(t, metadataAuditInfo)
		calls := 0
		walletService.GetEIDAndRHCalls(func(context.Context, driver.Identity, []byte) (string, string, error) {
			calls++
			if calls > 1 {
				return "", "", errors.New("boom")
			}

			return "eid", "rh", nil
		})

		_, err := req.AuditRecord(ctx)
		require.ErrorContains(t, err, "failed getting enrollment id and revocation handle for input [0]")
	})
}

// eidFor and rhFor are what blob b resolves to, mirroring the identity layer
// deriving both from the blob, not from the identity.
func eidFor(b []byte) string { return "eid-of-" + string(b) }
func rhFor(b []byte) string  { return "rh-of-" + string(b) }

// newAuditRecordRequest assembles a Request with one input token owned by owner,
// whose wallet service stores "audit-info-from-wallet-service" for every
// identity and resolves any blob to eidFor/rhFor of it. The returned recorder
// holds what the request logs.
func newAuditRecordRequest(
	tb testing.TB,
	tms *driver2.TokenManagerService,
	actions *driver.TokenRequest,
	metadata *driver.TokenRequestMetadata,
	owner Identity,
) (*Request, *driver2.WalletService, *testRecorder) {
	tb.Helper()
	walletService := &driver2.WalletService{}
	walletService.GetAuditInfoReturns([]byte("audit-info-from-wallet-service"), nil)
	walletService.GetEIDAndRHCalls(func(_ context.Context, _ driver.Identity, auditInfo []byte) (string, string, error) {
		if len(auditInfo) == 0 {
			// as production does: the enrollment id lives in the blob
			return "", "", errors.New("nil audit info")
		}

		return eidFor(auditInfo), rhFor(auditInfo), nil
	})

	pp := &driver2.PublicParameters{}
	pp.PrecisionReturns(64)
	ppm := &driver2.PublicParamsManager{}
	ppm.PublicParametersReturns(pp)

	tms.WalletServiceReturns(walletService)
	tms.PublicParamsManagerReturns(ppm)

	qe := &driver2.QueryEngine{}
	qe.ListAuditTokensReturns([]*token.Token{{Owner: owner, Type: "USD", Quantity: "0x64"}}, nil)
	vault := &driver2.Vault{}
	vault.QueryEngineReturns(qe)

	logger, rec := newTestLogger()

	return &Request{
		Anchor:   "test-anchor",
		Actions:  actions,
		Metadata: metadata,
		TokenService: &ManagementService{
			tms:    tms,
			logger: logger,
			vault:  &Vault{v: vault, logger: logger},
		},
	}, walletService, rec
}

// TestRequest_ParseInputIDs_MixedTokenTypes verifies that parseInputIDs and transfer/redeem
// surface the token type mismatch error instead of dropping it when GetTokens succeeds.
func TestRequest_ParseInputIDs_MixedTokenTypes(t *testing.T) {
	ctx := t.Context()
	ids := []*token.ID{
		{TxId: "tx1", Index: 0},
		{TxId: "tx2", Index: 0},
	}

	newMixedTypeReq := func() *Request {
		return newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("alice"), Type: "EUR", Quantity: "0x14"},
		}, &driver2.WalletService{})
	}

	t.Run("parseInputIDs returns type mismatch error", func(t *testing.T) {
		req := newMixedTypeReq()
		gotIDs, sum, typ, err := req.parseInputIDs(ctx, ids)
		require.EqualError(t, err, "tokens must have the same type [USD]!=[EUR]")
		assert.Nil(t, gotIDs)
		assert.Nil(t, sum)
		assert.Empty(t, typ)
	})

	t.Run("parseInputIDs succeeds when all tokens have the same type", func(t *testing.T) {
		ws := &driver2.WalletService{}
		ws.GetEIDAndRHReturns("alice", "rh", nil)
		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x14"},
		}, ws)
		gotIDs, sum, typ, err := req.parseInputIDs(ctx, ids)
		require.NoError(t, err)
		assert.Equal(t, ids, gotIDs)
		assert.Equal(t, token.Type("USD"), typ)
		assert.Equal(t, "30", sum.Decimal())
	})

	t.Run("Transfer reports type mismatch instead of empty type", func(t *testing.T) {
		req := newMixedTypeReq()
		_, err := req.Transfer(ctx, &OwnerWallet{}, "USD", []uint64{30}, []Identity{Identity("bob")}, WithTokenIDs(ids...))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed parsing passed input tokens")
		assert.Contains(t, err.Error(), "tokens must have the same type [USD]!=[EUR]")
		assert.NotContains(t, err.Error(), "type is empty")
	})

	t.Run("Redeem reports type mismatch instead of empty type", func(t *testing.T) {
		req := newMixedTypeReq()
		_, err := req.Redeem(ctx, &OwnerWallet{}, "USD", 30, WithTokenIDs(ids...))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed parsing passed input tokens")
		assert.Contains(t, err.Error(), "tokens must have the same type [USD]!=[EUR]")
		assert.NotContains(t, err.Error(), "type is empty")
	})
}

// TestRequest_TransferSigners_OwnerSigners tests that OwnerSigners replace the input senders
func TestRequest_TransferSigners_OwnerSigners(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 7,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{Senders: []*driver.AuditableIdentity{{Identity: Identity("sender1")}}},
							{Senders: []*driver.AuditableIdentity{{Identity: Identity("sender2")}}},
						},
						OwnerSigners: []driver.AuditableIdentity{{Identity: Identity("owner")}},
						ExtraSigners: []driver.AuditableIdentity{{Identity: Identity("extra1")}},
						Issuer:       driver.AuditableIdentity{Identity: Identity("issuer1")},
					},
				},
			},
		},
	}

	transfers := r.Transfers()
	require.Len(t, transfers, 1)
	assert.Len(t, transfers[0].Senders, 2)
	assert.Equal(t, []Identity{Identity("owner")}, transfers[0].OwnerSigners)

	assert.Equal(t, []Identity{Identity("owner"), Identity("issuer1"), Identity("extra1")}, r.TransferSigners())

	withActions := r.TransferSignersWithActions()
	require.Len(t, withActions, 3)
	assert.Equal(t, Identity("owner"), withActions[0].Signer)
	assert.Equal(t, Identity("issuer1"), withActions[1].Signer)
	assert.Equal(t, Identity("extra1"), withActions[2].Signer)
	for _, s := range withActions {
		assert.Equal(t, uint32(7), s.ActionID)
	}
}

// TestRequest_TransferSignersWithActions_Senders tests that senders sign when no OwnerSigners are set
func TestRequest_TransferSignersWithActions_Senders(t *testing.T) {
	r := &Request{
		Metadata: &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{Senders: []*driver.AuditableIdentity{{Identity: Identity("sender1")}}},
							{Senders: []*driver.AuditableIdentity{{Identity: Identity("sender2")}}},
						},
					},
				},
			},
		},
	}

	assert.Equal(t, []Identity{Identity("sender1"), Identity("sender2")}, r.TransferSigners())
	withActions := r.TransferSignersWithActions()
	require.Len(t, withActions, 2)
	assert.Equal(t, Identity("sender1"), withActions[0].Signer)
	assert.Equal(t, Identity("sender2"), withActions[1].Signer)
}

func TestRequest_Inputs_MissingMetadata(t *testing.T) {
	ctx := t.Context()
	id0 := &token.ID{TxId: "tx0", Index: 0}

	newReq := func(graphHiding bool, inMeta *driver.TransferInputMetadata) *Request {
		action := &driver2.TransferAction{}
		action.NumInputsReturns(1)
		action.NumOutputsReturns(1)
		action.IsGraphHidingReturns(graphHiding)
		if !graphHiding {
			action.GetInputsReturns([]*token.ID{id0})
		}

		ts := &driver2.TransferService{}
		ts.DeserializeTransferActionReturns(action, nil)

		ws := &driver2.WalletService{}
		ws.GetEIDAndRHReturns("alice", "rh", nil)

		req := newTestRequestForInputEID(t, nil, ws)
		req.TokenService.tms.(*driver2.TokenManagerService).TransferServiceReturns(ts)
		req.Actions = &driver.TokenRequest{
			Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("raw")}},
		}
		req.Metadata = &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					TransferMetadata: &driver.TransferMetadata{
						Inputs:  []*driver.TransferInputMetadata{inMeta},
						Outputs: []*driver.TransferOutputMetadata{{}},
					},
				},
			},
		}

		return req
	}

	t.Run("rejects absent input sender metadata", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{})
		_, err := req.Inputs(ctx)
		require.ErrorContains(t, err, "missing input sender metadata for transfer [0,0]")
	})

	t.Run("rejects absent input token ID on non-graph-hiding action", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			Senders: []*driver.AuditableIdentity{{Identity: Identity("alice")}},
		})
		_, err := req.Inputs(ctx)
		require.ErrorContains(t, err, "missing input token ID metadata for transfer [0,0]")
	})

	t.Run("rejects nil sender entry", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{nil},
		})
		_, err := req.Inputs(ctx)
		require.ErrorContains(t, err, "nil input sender metadata for transfer [0,0]")
	})

	t.Run("allows nil token ID on graph-hiding action when sender is present", func(t *testing.T) {
		req := newReq(true, &driver.TransferInputMetadata{
			Senders: []*driver.AuditableIdentity{{Identity: Identity("alice")}},
		})
		ins, err := req.Inputs(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, ins.Count())
		assert.Nil(t, ins.At(0).Id)
		assert.Equal(t, Identity("alice"), ins.At(0).Owner)
	})

	t.Run("rejects sender audit info mismatch via Deserializer.MatchIdentity", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{{Identity: Identity("bob"), AuditInfo: []byte("alice-audit")}},
		})
		des := &driver2.Deserializer{}
		des.MatchIdentityReturns(errors.New("identity mismatch"))
		req.TokenService.tms.(*driver2.TokenManagerService).DeserializerReturns(des)

		_, err := req.Inputs(ctx)
		require.ErrorContains(t, err, "sender audit info does not match identity [0,0]")
		assert.Equal(t, 1, des.MatchIdentityCallCount())
	})

	t.Run("rejects phantom trailing transfer metadata entry", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{{Identity: Identity("alice")}},
		})
		req.Metadata.Actions = append(req.Metadata.Actions, &driver.ActionMetadataEntry{
			ActionID: 1,
			TransferMetadata: &driver.TransferMetadata{
				Inputs: []*driver.TransferInputMetadata{
					{Senders: []*driver.AuditableIdentity{{Identity: Identity("bob")}}},
				},
			},
		})

		_, err := req.Inputs(ctx)
		require.ErrorContains(t, err, "transfer metadata count [2] does not match transfer actions count [1]")
		require.ErrorContains(t, req.IsValid(ctx), "transfer metadata count [2] does not match transfer actions count [1]")
	})

	t.Run("rejects phantom trailing issue metadata entry", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{{Identity: Identity("alice")}},
		})
		req.Metadata.Actions = append(req.Metadata.Actions, &driver.ActionMetadataEntry{
			ActionID: 1,
			IssueMetadata: &driver.IssueMetadata{
				Issuer: driver.AuditableIdentity{Identity: Identity("bob-issuer")},
			},
		})

		_, err := req.Inputs(ctx)
		require.ErrorContains(t, err, "issue metadata count [1] does not match issue actions count [0]")
		require.ErrorContains(t, req.IsValid(ctx), "issue metadata count [1] does not match issue actions count [0]")
	})

	t.Run("rejects missing issue input token ID when failOnMissing is true", func(t *testing.T) {
		issueAction := &driver2.IssueAction{}
		issueAction.NumInputsReturns(1)
		issueAction.IsGraphHidingReturns(false)

		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{{Identity: Identity("alice")}},
		})
		_, err := req.extractIssueInputs(0, issueAction, &IssueMetadata{
			IssueMetadata: &driver.IssueMetadata{
				Inputs: []*driver.IssueInputMetadata{{TokenID: nil}},
			},
		}, true)
		require.ErrorContains(t, err, "missing input token ID metadata for issue [0,0]")

		// Filtered mode (failOnMissing=false) still allows nil token ID.
		ins, err := req.extractIssueInputs(0, issueAction, &IssueMetadata{
			IssueMetadata: &driver.IssueMetadata{
				Inputs: []*driver.IssueInputMetadata{{TokenID: nil}},
			},
		}, false)
		require.NoError(t, err)
		require.Len(t, ins, 1)
		assert.Nil(t, ins[0].Id)
	})

	t.Run("rejects sender audit info mismatch in InputsAndOutputs and IsValid", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{{Identity: Identity("bob"), AuditInfo: []byte("forged-audit")}},
		})
		des := &driver2.Deserializer{}
		des.MatchIdentityReturns(errors.New("identity mismatch"))
		req.TokenService.tms.(*driver2.TokenManagerService).DeserializerReturns(des)

		_, _, _, err := req.InputsAndOutputs(ctx)
		require.ErrorContains(t, err, "sender audit info does not match identity [0,0]")
		require.ErrorContains(t, req.IsValid(ctx), "sender audit info does not match identity [0,0]")
	})

	t.Run("InputsAndOutputsNoRecipients skips sender MatchIdentity and GetEIDAndRH", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{{Identity: Identity("bob"), AuditInfo: []byte("forged-audit")}},
		})
		tms := req.TokenService.tms.(*driver2.TokenManagerService)
		des := &driver2.Deserializer{}
		des.MatchIdentityReturns(errors.New("identity mismatch"))
		tms.DeserializerReturns(des)
		ws := tms.WalletService().(*driver2.WalletService)

		is, os, err := req.InputsAndOutputsNoRecipients(ctx)
		require.NoError(t, err)
		require.NotNil(t, os)
		require.Equal(t, 1, is.Count())
		assert.Equal(t, id0, is.At(0).Id)
		assert.Equal(t, Identity("bob"), is.At(0).Owner)
		assert.Equal(t, []byte("forged-audit"), is.At(0).OwnerAuditInfo)
		assert.Empty(t, is.At(0).EnrollmentID)
		assert.Empty(t, is.At(0).RevocationHandler)
		assert.Zero(t, des.MatchIdentityCallCount())
		assert.Zero(t, ws.GetEIDAndRHCallCount())
	})

	t.Run("InputsAndOutputsNoRecipients still rejects nil sender", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{nil},
		})
		_, _, err := req.InputsAndOutputsNoRecipients(ctx)
		require.ErrorContains(t, err, "nil input sender metadata for transfer [0,0]")
	})

	t.Run("rejects swapped action and metadata kinds", func(t *testing.T) {
		req := newReq(false, &driver.TransferInputMetadata{
			TokenID: id0,
			Senders: []*driver.AuditableIdentity{{Identity: Identity("alice")}},
		})
		req.Actions.Actions = []*driver.TypedAction{
			{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")},
			{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer")},
		}
		req.Metadata.Actions = []*driver.ActionMetadataEntry{
			{ActionID: 0, TransferMetadata: req.Metadata.Actions[0].TransferMetadata},
			{ActionID: 1, IssueMetadata: &driver.IssueMetadata{}},
		}

		_, err := req.Inputs(ctx)
		require.ErrorContains(t, err, "action metadata at index [0] does not match issue action")
		require.ErrorContains(t, req.IsValid(ctx), "action metadata at index [0] does not match issue action")
		_, err = req.Outputs(ctx)
		require.ErrorContains(t, err, "action metadata at index [0] does not match issue action")
	})

	t.Run("binds TransferMetadata.OwnerSigners to OwnerSignersResolver", func(t *testing.T) {
		combined := Identity("combined-owner")
		victim := Identity("victim-key")

		newSameOwnerReq := func(ts driver.TransferService, listed []driver.AuditableIdentity) *Request {
			ws := &driver2.WalletService{}
			ws.GetEIDAndRHReturns("alice", "rh", nil)
			req := newTestRequestForInputEID(t, nil, ws)
			req.TokenService.tms.(*driver2.TokenManagerService).TransferServiceReturns(ts)
			req.Actions = &driver.TokenRequest{
				Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("raw")}},
			}
			req.Metadata = &driver.TokenRequestMetadata{
				Actions: []*driver.ActionMetadataEntry{
					{
						TransferMetadata: &driver.TransferMetadata{
							Inputs: []*driver.TransferInputMetadata{
								{TokenID: id0, Senders: []*driver.AuditableIdentity{{Identity: Identity("alice")}}},
							},
							Outputs:      []*driver.TransferOutputMetadata{{}},
							OwnerSigners: listed,
						},
					},
				},
			}

			return req
		}

		baseAction := &driver2.TransferAction{}
		baseAction.NumInputsReturns(1)
		baseAction.NumOutputsReturns(1)
		baseAction.GetInputsReturns([]*token.ID{id0})
		soAction := &sameOwnerStubTransferAction{TransferAction: baseAction, sameOwner: true}

		baseTS := &driver2.TransferService{}
		baseTS.DeserializeTransferActionReturns(soAction, nil)

		// Driver does not implement OwnerSignersResolver.
		_, err := newSameOwnerReq(baseTS, []driver.AuditableIdentity{{Identity: combined}}).Inputs(ctx)
		require.ErrorContains(t, err, "lists owner signers, but its driver does not support them")

		// Forged extra victim identity in OwnerSigners is rejected.
		resTS := &resolvingTransferService{TransferService: baseTS, signers: []driver.Identity{combined}}
		forgedReq := newSameOwnerReq(resTS, []driver.AuditableIdentity{{Identity: combined}, {Identity: victim}})
		_, err = forgedReq.Inputs(ctx)
		require.ErrorContains(t, err, "expected [1] owner signers for transfer [0] but got [2]")
		require.ErrorContains(t, forgedReq.IsValid(ctx), "expected [1] owner signers for transfer [0] but got [2]")

		// Substituted victim identity in OwnerSigners is rejected.
		subReq := newSameOwnerReq(resTS, []driver.AuditableIdentity{{Identity: victim}})
		_, err = subReq.Inputs(ctx)
		require.ErrorContains(t, err, "owner signer [0] of transfer [0] does not match action owner signer")

		// Honest OwnerSigners matching resolver succeeds.
		honestReq := newSameOwnerReq(resTS, []driver.AuditableIdentity{{Identity: combined}})
		ins, err := honestReq.Inputs(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, ins.Count())
	})

	t.Run("rejects nil Actions or nil Metadata without panicking", func(t *testing.T) {
		base := newReq(false, &driver.TransferInputMetadata{})
		for _, tc := range []struct {
			name    string
			actions *driver.TokenRequest
			meta    *driver.TokenRequestMetadata
			wantErr string
		}{
			{
				name:    "nil actions",
				actions: nil,
				meta:    &driver.TokenRequestMetadata{},
				wantErr: "invalid actions in request",
			},
			{
				name: "nil metadata",
				actions: &driver.TokenRequest{
					Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("t")}},
				},
				meta:    nil,
				wantErr: "invalid metadata in request",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := &Request{
					Actions:      tc.actions,
					Metadata:     tc.meta,
					TokenService: base.TokenService,
				}
				require.NotPanics(t, func() {
					_, err := req.Inputs(ctx)
					require.ErrorContains(t, err, tc.wantErr)
					_, err = req.Outputs(ctx)
					require.ErrorContains(t, err, tc.wantErr)
					_, _, _, err = req.InputsAndOutputs(ctx)
					require.ErrorContains(t, err, tc.wantErr)
				})
			})
		}
	})

	t.Run("rejects output recipient audit info mismatch via Deserializer.MatchIdentity", func(t *testing.T) {
		recipient := Identity("recipient")
		issuer := Identity("issuer")
		outTok := &token.Token{Owner: recipient, Type: "USD", Quantity: "10"}

		newOutputReq := func(matchErr error) (*Request, *driver2.IssueService, *driver2.TransferService) {
			ws := &driver2.WalletService{}
			ws.GetEIDAndRHReturns("eid", "rh", nil)

			req := newTestRequestForInputEID(t, nil, ws)
			drvTMS := req.TokenService.tms.(*driver2.TokenManagerService)

			tokSvc := &driver2.TokensService{}
			tokSvc.DeobfuscateReturns(outTok, issuer, []driver.Identity{recipient}, "fmt", nil)
			drvTMS.TokensServiceReturns(tokSvc)

			des := &driver2.Deserializer{}
			des.MatchIdentityReturns(matchErr)
			drvTMS.DeserializerReturns(des)

			is := &driver2.IssueService{}
			drvTMS.IssueServiceReturns(is)

			ts := &driver2.TransferService{}
			drvTMS.TransferServiceReturns(ts)

			return req, is, ts
		}

		// Issue output recipient mismatch.
		issueReq, is, _ := newOutputReq(errors.New("recipient audit info mismatch"))
		outStub := &stubDriverOutput{raw: []byte("raw-out")}
		ia := &driver2.IssueAction{}
		ia.GetIssuerReturns(issuer)
		ia.NumOutputsReturns(1)
		ia.GetOutputsReturns([]driver.Output{outStub})
		is.DeserializeIssueActionReturns(ia, nil)

		issueReq.Actions = &driver.TokenRequest{
			Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("i")}},
		}
		issueReq.Metadata = &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{{
				IssueMetadata: &driver.IssueMetadata{
					Issuer: driver.AuditableIdentity{Identity: issuer},
					Outputs: []*driver.IssueOutputMetadata{{
						OutputMetadata: []byte("meta"),
						Receivers:      []*driver.AuditableIdentity{{Identity: recipient, AuditInfo: []byte("forged-ai")}},
					}},
				},
			}},
		}
		_, err := issueReq.Outputs(ctx)
		require.ErrorContains(t, err, "recipient audit info does not match identity")
		_, _, _, err = issueReq.InputsAndOutputs(ctx)
		require.ErrorContains(t, err, "recipient audit info does not match identity")
		require.ErrorContains(t, issueReq.IsValid(ctx), "recipient audit info does not match identity")

		// Transfer output recipient mismatch.
		transferReq, _, ts := newOutputReq(errors.New("recipient audit info mismatch"))
		ta := &driver2.TransferAction{}
		ta.NumInputsReturns(1)
		ta.NumOutputsReturns(1)
		ta.GetInputsReturns([]*token.ID{id0})
		ta.GetOutputsReturns([]driver.Output{outStub})
		ts.DeserializeTransferActionReturns(ta, nil)

		transferReq.Actions = &driver.TokenRequest{
			Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("t")}},
		}
		transferReq.Metadata = &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{{
				TransferMetadata: &driver.TransferMetadata{
					Inputs: []*driver.TransferInputMetadata{{}},
					Outputs: []*driver.TransferOutputMetadata{{
						OutputMetadata: []byte("meta"),
						Receivers:      []*driver.AuditableIdentity{{Identity: recipient, AuditInfo: []byte("forged-ai")}},
					}},
				},
			}},
		}
		_, err = transferReq.Outputs(ctx)
		require.ErrorContains(t, err, "recipient audit info does not match identity")
		_, _, _, err = transferReq.InputsAndOutputs(ctx)
		require.ErrorContains(t, err, "recipient audit info does not match identity")
		require.ErrorContains(t, transferReq.IsValid(ctx), "recipient audit info does not match identity")
	})
}

type stubDriverOutput struct {
	driver.Output
	raw []byte
}

func (s *stubDriverOutput) Serialize() ([]byte, error) { return s.raw, nil }
func (s *stubDriverOutput) IsRedeem() bool             { return false }

type sameOwnerStubTransferAction struct {
	driver.TransferAction
	sameOwner bool
}

func (a *sameOwnerStubTransferAction) IsSameOwnerSigned() bool { return a.sameOwner }
