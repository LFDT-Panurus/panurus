/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc_test

import (
	"context"
	"encoding/json"
	"testing"

	mock2 "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/internal/tokenapi"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/endorsement/fsc/mock"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	fabricdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/endorser"
	sdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockSignedProposal implements fabricdriver.SignedProposal for testing
type mockSignedProposal struct {
	proposalBytes []byte
	signature     []byte
}

func (m *mockSignedProposal) ProposalBytes() []byte    { return m.proposalBytes }
func (m *mockSignedProposal) Signature() []byte        { return m.signature }
func (m *mockSignedProposal) ProposalHash() []byte     { return nil }
func (m *mockSignedProposal) ChaincodeName() string    { return "" }
func (m *mockSignedProposal) ChaincodeVersion() string { return "" }
func (m *mockSignedProposal) Internal() any            { return nil }

// mockProposal implements fabricdriver.Proposal for testing
type mockProposal struct {
	header  []byte
	payload []byte
}

func (m *mockProposal) Header() []byte  { return m.header }
func (m *mockProposal) Payload() []byte { return m.payload }

var (
	_ fabricdriver.SignedProposal = &mockSignedProposal{}
	_ fabricdriver.Proposal       = &mockProposal{}
)

// alwaysValidVerifier is a test verifier that always returns nil (valid)
type alwaysValidVerifier struct{}

func (v *alwaysValidVerifier) Verify(message, sigma []byte) error {
	return nil
}

// rejectingVerifier is a test verifier that always rejects signatures
type rejectingVerifier struct{}

func (v *rejectingVerifier) Verify(message, sigma []byte) error {
	return errors.New("invalid signature")
}

type MockNewRequestApprovalResponderView struct {
	view            *fsc.ResponderView
	ctx             *mock.Context
	fabricTx        *mock.FabricTransaction
	tmsIDRaw        []byte
	validator       *mock2.Validator
	rws             *mock.FabricRWSet
	es              *mock.EndorserService
	tmsp            *mock.TokenManagementSystemProvider
	channelProvider *mock.ChannelProvider
	mspManager      *mock.MSPManager
	storage         *mock.Storage
}

func mockNewRequestApprovalResponderView(t *testing.T, overrideTMSID *token.TMSID) *MockNewRequestApprovalResponderView {
	t.Helper()

	ctx := &mock.Context{}
	ctx.ContextReturns(t.Context())
	es := &mock.EndorserService{}
	fabricTx := &mock.FabricTransaction{}
	fabricTx.IDReturns("a_tx_id")
	fabricTx.CreatorReturns([]byte("creator_identity"))
	fabricTx.SignedProposalReturns(&mockSignedProposal{
		proposalBytes: []byte("proposal_bytes"),
		signature:     []byte("proposal_signature"),
	})
	fabricTx.ProposalReturns(&mockProposal{
		header:  []byte("proposal_header"),
		payload: []byte("proposal_payload"),
	})

	tmsID := token.TMSID{
		Network:   "a_network",
		Channel:   "a_channel",
		Namespace: "a_namespace",
	}
	if overrideTMSID != nil {
		tmsID = *overrideTMSID
	}
	tmsIDRaw, err := json.Marshal(tmsID)
	require.NoError(t, err)
	fabricTx.TransientReturns(map[string][]byte{
		fsc.TransientTMSIDKey:        tmsIDRaw,
		fsc.TransientTokenRequestKey: []byte("a_token_request"),
	})
	rws := &mock.FabricRWSet{}
	fabricTx.GetRWSetReturns(rws, nil)
	fabricTx.NetworkReturns(tmsID.Network)
	fabricTx.ChannelReturns(tmsID.Channel)
	fabricTx.ChaincodeReturns("a_namespace")
	fabricTx.ChaincodeVersionReturns(fsc.ChaincodeVersion)
	fabricTx.FunctionReturns(fsc.InvokeFunction)

	es.ReceiveTxReturns(&endorser.Transaction{
		ServiceProvider: ctx,
		Transaction:     fabric.NewTransaction(nil, fabricTx),
	}, nil)
	tmsp := &mock.TokenManagementSystemProvider{}
	tms, validator := tokenapi.NewMockedManagementServiceWithValidation(t, tmsID)
	validator.VerifyTokenRequestFromRawReturns(nil, nil, nil)
	tmsp.GetManagementServiceReturns(tms, nil)

	storage := &mock.Storage{}
	storageProvider := &mock.StorageProvider{}
	storageProvider.GetStorageReturns(storage, nil)
	storage.AppendValidationRecordReturns(nil)

	mspManager := &mock.MSPManager{}
	mspManager.IsValidReturns(nil)
	mspManager.GetVerifierReturns(&alwaysValidVerifier{}, nil)

	aclProvider := &mock.ACLProvider{}
	aclProvider.CheckACLReturns(nil)

	channelProvider := &mock.ChannelProvider{}
	channelProvider.GetMSPManagerReturns(mspManager, nil)
	channelProvider.GetACLProviderReturns(aclProvider, nil)

	view := fsc.NewResponderView(
		nil,
		func(_ token.TMSID, txID string, rws *fabric.RWSet) (fsc.Translator, error) {
			return &mock.Translator{}, nil
		},
		es,
		tmsp,
		storageProvider,
		channelProvider,
		&mock.PublicParamsValidator{},
		nil,
	)

	return &MockNewRequestApprovalResponderView{
		view:            view,
		ctx:             ctx,
		fabricTx:        fabricTx,
		tmsIDRaw:        tmsIDRaw,
		validator:       validator,
		rws:             rws,
		es:              es,
		tmsp:            tmsp,
		channelProvider: channelProvider,
		mspManager:      mspManager,
		storage:         storage,
	}
}

func TestRequestApprovalResponderView(t *testing.T) {
	type testCase struct {
		name             string
		setup            func() *MockNewRequestApprovalResponderView
		verify           func(m *MockNewRequestApprovalResponderView, res any)
		expectError      bool
		expectErrorType  error
		expectErrContain string
	}

	testCases := []testCase{
		{
			name: "failed to receive proposal",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.es.ReceiveTxReturns(nil, errors.New("pineapple"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "pineapple",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "invalid number of transient fields",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.TransientReturns(map[string][]byte{
					"transient": []byte("transient"),
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "invalid number of transient fields, expected 2 or 3, got 1",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "missing TransientTMSIDKey",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.TransientReturns(map[string][]byte{
					"transient":  []byte("transient"),
					"transient2": []byte("transient2"),
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "transient map key [tmsID] does not exists",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "tms not enabled on this node",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.view = fsc.NewResponderView(
					nil,
					func(_ token.TMSID, _ string, _ *fabric.RWSet) (fsc.Translator, error) {
						return &mock.Translator{}, nil
					},
					m.es,
					m.tmsp,
					&mock.StorageProvider{},
					m.channelProvider,
					&mock.PublicParamsValidator{},
					func(token.TMSID) bool { return false },
				)

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "not an endorser for tms",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "tmsid network empty",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, &token.TMSID{})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "invalid tms id [,,]",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "tmsid channel empty",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, &token.TMSID{
					Network: "a_network",
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "invalid tms id [a_network,,]",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "tmsid namespace empty",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, &token.TMSID{
					Network: "a_network",
					Channel: "a_channel",
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "invalid tms id [a_network,a_channel,]",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "empty token request",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.TransientReturns(map[string][]byte{
					fsc.TransientTMSIDKey: m.tmsIDRaw,
					"transient2":          []byte("transient2"),
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "empty token request",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "a namespace is already there",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.rws.NamespacesReturns([]sdriver.Namespace{
					"a_namespace",
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrInvalidProposal,
			expectErrContain: "non empty namespaces",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "invalid function name",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.FunctionReturns("strawberry")

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrInvalidProposal,
			expectErrContain: "invalid function [strawberry]",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				// the function name is resolved to a behaviour before the RWSet is
				// fetched, so an unknown function is rejected without ever obtaining
				// (and thus without needing to release) the RWSet
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "empty creator",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.CreatorReturns([]byte{})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "creator is empty for tx",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "empty proposal bytes",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.SignedProposalReturns(&mockSignedProposal{
					proposalBytes: nil,
					signature:     []byte("proposal_signature"),
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "proposal bytes are empty for tx",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "empty proposal signature",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.SignedProposalReturns(&mockSignedProposal{
					proposalBytes: []byte("proposal_bytes"),
					signature:     nil,
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "proposal signature is empty for tx",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "empty proposal header",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.ProposalReturns(&mockProposal{
					header:  nil,
					payload: []byte("proposal_payload"),
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "proposal header is empty for tx",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "empty proposal payload",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.ProposalReturns(&mockProposal{
					header:  []byte("proposal_header"),
					payload: nil,
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "proposal payload is empty for tx",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "failed to get MSP manager",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.channelProvider.GetMSPManagerReturns(nil, errors.New("no msp manager available"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "failed to get MSP manager",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "failed to get verifier for creator",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.mspManager.GetVerifierReturns(nil, errors.New("no verifier for identity"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "failed to get verifier for creator",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "creator identity not valid (unknown to network)",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.mspManager.IsValidReturns(errors.New("identity not known to any MSP"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "creator identity is not valid",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "proposal signature verification failed",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.mspManager.GetVerifierReturns(&rejectingVerifier{}, nil)

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "proposal signature verification failed",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "tms not found",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.tmsp.GetManagementServiceReturns(nil, token.ErrTMSNotFound)

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "no tms found",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "tms ids do not match",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				otherTms, otherValidator := tokenapi.NewMockedManagementServiceWithValidation(t, token.TMSID{
					Network:   "a_network",
					Channel:   "a_channel",
					Namespace: "other_namespace",
				})
				otherValidator.VerifyTokenRequestFromRawReturns(nil, nil, nil)
				m.tmsp.GetManagementServiceReturns(otherTms, nil)

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "tms ids do not match",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "validator returns an error",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.validator.VerifyTokenRequestFromRawReturns(nil, nil, errors.New("pineapple"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "pineapple",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// the request failed content validation, so it is audited: a failure record
				// is written, but no validation record (which would gate re-evaluation).
				assert.Equal(t, 1, m.storage.RecordValidationFailureCallCount())
				assert.Equal(t, 0, m.storage.AppendValidationRecordCallCount())
				// the audited payload is the raw request, keyed by the anchor, with the pp hash
				// it was evaluated against and the validation error as the reason.
				_, txID, raw, _, reason := m.storage.RecordValidationFailureArgsForCall(0)
				assert.Equal(t, "a_tx_id", txID)
				assert.Equal(t, []byte("a_token_request"), raw)
				assert.Contains(t, reason, "pineapple")
			},
		},
		{
			name: "failed to get ACL provider",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.channelProvider.GetACLProviderReturns(nil, errors.New("no ACL provider available"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "failed to get ACL provider",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "ACL check failed",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				aclProvider := &mock.ACLProvider{}
				aclProvider.CheckACLReturns(errors.New("ACL check failed"))
				m.channelProvider.GetACLProviderReturns(aclProvider, nil)

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "failed to check ACL",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "failed to get RWSet",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.GetRWSetReturns(nil, errors.New("failed to get rwset"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "failed to get rws",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
		{
			name: "invalid chaincode name",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.ChaincodeReturns("wrong_namespace")

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrInvalidProposal,
			expectErrContain: "invalid chaincode",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "invalid chaincode version",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.ChaincodeVersionReturns("2.0")

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrInvalidProposal,
			expectErrContain: "invalid chaincode",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "invalid function parameters",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.ParametersReturns([][]byte{[]byte("param1")})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrInvalidProposal,
			expectErrContain: "invalid parameters",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "failed to get endorser ID",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.es.EndorserIDReturns(nil, errors.New("no endorser ID"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrEndorseProposal,
			expectErrContain: "no endorser ID",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// the record is written before endorsing; endorsement then failed, so it is
				// rolled back, leaving the anchor retryable instead of permanently rejected.
				assert.Equal(t, 1, m.storage.AppendValidationRecordCallCount())
				assert.Equal(t, 1, m.storage.DeleteValidationRecordCallCount())
			},
		},
		{
			name: "failed to endorse",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.es.EndorseReturns(nil, errors.New("endorse failed"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrEndorseProposal,
			expectErrContain: "endorse failed",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// the record is written before endorsing; endorsement then failed, so it is
				// rolled back, leaving the anchor retryable instead of permanently rejected.
				assert.Equal(t, 1, m.storage.AppendValidationRecordCallCount())
				assert.Equal(t, 1, m.storage.DeleteValidationRecordCallCount())
			},
		},
		{
			name: "failed to endorse and rollback fails",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.es.EndorseReturns(nil, errors.New("endorse failed"))
				m.storage.DeleteValidationRecordReturns(errors.New("delete failed"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrEndorseProposal,
			expectErrContain: "endorse failed",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// a rollback failure is logged, not returned: the endorsement error is still
				// surfaced and must not be masked by the failed cleanup.
				assert.Equal(t, 1, m.storage.AppendValidationRecordCallCount())
				assert.Equal(t, 1, m.storage.DeleteValidationRecordCallCount())
			},
		},
		{
			name: "failed to append validation record",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.storage.AppendValidationRecordReturns(errors.New("append failed"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "failed to append metadata",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// the record is written before endorsing, so a failure here aborts before the
				// endorsement signature is ever released, and nothing needs rolling back.
				assert.Equal(t, 0, m.es.EndorseCallCount())
				assert.Equal(t, 1, m.storage.AppendValidationRecordCallCount())
				assert.Equal(t, 0, m.storage.DeleteValidationRecordCallCount())
			},
		},
		{
			name: "success",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)

				return m
			},
			expectError: false,
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// the validation record is written exactly once, before endorsement, and is
				// not rolled back on success.
				assert.Equal(t, 1, m.storage.AppendValidationRecordCallCount())
				assert.Equal(t, 0, m.storage.DeleteValidationRecordCallCount())
			},
		},
		{
			name: "success with approval metadata",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				metadataRaw, err := json.Marshal(map[string][]byte{"info": []byte("extra")})
				require.NoError(t, err)
				m.fabricTx.TransientReturns(map[string][]byte{
					fsc.TransientTMSIDKey:            m.tmsIDRaw,
					fsc.TransientTokenRequestKey:     []byte("a_token_request"),
					fsc.TransientApprovalMetadataKey: metadataRaw,
				})

				return m
			},
			expectError: false,
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
			},
		},
		{
			name: "request already processed",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.storage.AlreadyProcessedReturns(true, nil)

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrAlreadyProcessed,
			expectErrContain: "was already processed",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// the request must be rejected before any verification or record append
				assert.Equal(t, 0, m.validator.VerifyTokenRequestFromRawCallCount())
				assert.Equal(t, 0, m.storage.AppendValidationRecordCallCount())
				// an already-processed replay is not a content failure and was already
				// recorded on its first evaluation, so nothing new is audited.
				assert.Equal(t, 0, m.storage.RecordValidationFailureCallCount())
			},
		},
		{
			name: "validation failure recording fails is logged not returned",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.validator.VerifyTokenRequestFromRawReturns(nil, nil, errors.New("pineapple"))
				m.storage.RecordValidationFailureReturns(errors.New("audit write failed"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "pineapple",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				// the audit write was attempted; its failure must not mask the validation
				// error nor surface as a different error.
				assert.Equal(t, 1, m.storage.RecordValidationFailureCallCount())
			},
		},
		{
			name: "failed to check whether request was already processed",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.storage.AlreadyProcessedReturns(false, errors.New("pineapple"))

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrValidateProposal,
			expectErrContain: "pineapple",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 1, m.rws.DoneCallCount())
				assert.Equal(t, 0, m.validator.VerifyTokenRequestFromRawCallCount())
				assert.Equal(t, 0, m.storage.AppendValidationRecordCallCount())
			},
		},
		{
			name: "invalid approval metadata encoding",
			setup: func() *MockNewRequestApprovalResponderView {
				m := mockNewRequestApprovalResponderView(t, nil)
				m.fabricTx.TransientReturns(map[string][]byte{
					fsc.TransientTMSIDKey:            m.tmsIDRaw,
					fsc.TransientTokenRequestKey:     []byte("a_token_request"),
					fsc.TransientApprovalMetadataKey: []byte("not-valid-json"),
				})

				return m
			},
			expectError:      true,
			expectErrorType:  fsc.ErrReceivedProposal,
			expectErrContain: "failed to unmarshal approval metadata",
			verify: func(m *MockNewRequestApprovalResponderView, res any) {
				assert.Equal(t, 0, m.rws.DoneCallCount())
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.setup()
			res, err := m.view.Call(m.ctx)
			if tc.expectError {
				require.Error(t, err)
				require.ErrorIs(t, err, tc.expectErrorType)
				assert.Contains(t, err.Error(), tc.expectErrContain)
			} else {
				require.NoError(t, err)
			}
			if tc.verify != nil {
				tc.verify(m, res)
			}
		})
	}
}

// TestRequestApprovalResponderView_RollbackDetachedFromRequestContext is a regression test:
// an endorsement most often fails because the request's context was cancelled (client
// disconnected or deadline fired). The compensating rollback that deletes the validation
// record must NOT run on that same cancelled context, or DeleteValidationRecord would fail
// immediately and leave the anchor permanently marked as processed — defeating the
// retryability the rollback exists to provide. See rollbackValidationRecord in responder.go.
func TestRequestApprovalResponderView_RollbackDetachedFromRequestContext(t *testing.T) {
	m := mockNewRequestApprovalResponderView(t, nil)

	// the request runs under an already-cancelled context, and endorsement fails as a result
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx.ContextReturns(canceledCtx)
	m.es.EndorseReturns(nil, errors.New("context canceled"))

	// capture whether the context handed to the rollback was live *at the moment the delete
	// ran* — inspecting it afterwards is useless, as rollbackValidationRecord cancels its own
	// bounded context on return.
	var rollbackCtxErr error
	m.storage.DeleteValidationRecordCalls(func(ctx context.Context, _ string) error {
		rollbackCtxErr = ctx.Err()

		return nil
	})

	_, err := m.view.Call(m.ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, fsc.ErrEndorseProposal)

	// the record was written before endorsing, then rolled back despite the dead request
	// context: the rollback must have received a live (non-cancelled) context.
	require.Equal(t, 1, m.storage.AppendValidationRecordCallCount())
	require.Equal(t, 1, m.storage.DeleteValidationRecordCallCount())
	assert.NoError(t, rollbackCtxErr, "rollback must not run on the cancelled request context")
}
