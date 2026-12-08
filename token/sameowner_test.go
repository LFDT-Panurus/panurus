/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"context"
	"errors"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/driver/sameowner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// derivingIdentityProvider is an identity provider that also implements sameowner.SignerDeriver.
type derivingIdentityProvider struct {
	*mock.IdentityProvider
	signer    driver.Signer
	err       error
	gotID     driver.Identity
	gotAudit  []byte
	callCount int
}

func (d *derivingIdentityProvider) DeriveSigner(_ context.Context, id driver.Identity, auditInfo []byte) (driver.Signer, error) {
	d.callCount++
	d.gotID = id
	d.gotAudit = auditInfo

	return d.signer, d.err
}

func TestSignatureService_DeriveSigner(t *testing.T) {
	id := Identity("id")
	audit := []byte("audit")

	t.Run("unsupported", func(t *testing.T) {
		s := NewSignatureService(&mock.Deserializer{}, &mock.IdentityProvider{})
		signer, err := s.DeriveSigner(t.Context(), id, audit)
		require.Error(t, err)
		assert.Nil(t, signer)
		assert.Contains(t, err.Error(), "not supported")
	})

	t.Run("forwards success", func(t *testing.T) {
		expected := &mock.Signer{}
		ip := &derivingIdentityProvider{IdentityProvider: &mock.IdentityProvider{}, signer: expected}
		s := NewSignatureService(&mock.Deserializer{}, ip)
		signer, err := s.DeriveSigner(t.Context(), id, audit)
		require.NoError(t, err)
		assert.Equal(t, expected, signer)
		assert.Equal(t, 1, ip.callCount)
		assert.Equal(t, id, ip.gotID)
		assert.Equal(t, audit, ip.gotAudit)
	})

	t.Run("forwards error", func(t *testing.T) {
		ip := &derivingIdentityProvider{IdentityProvider: &mock.IdentityProvider{}, err: errors.New("boom")}
		s := NewSignatureService(&mock.Deserializer{}, ip)
		signer, err := s.DeriveSigner(t.Context(), id, audit)
		require.ErrorContains(t, err, "boom")
		assert.Nil(t, signer)
	})
}

func TestWithSameOwnerSignature(t *testing.T) {
	opts := &TransferOptions{}
	require.NoError(t, WithSameOwnerSignature()(opts))
	assert.Equal(t, true, opts.Attributes[sameowner.SignatureAttribute])
}

// resolvingTransferService is a transfer service that also implements sameowner.OwnerSignersResolver.
type resolvingTransferService struct {
	*mock.TransferService
	signers []driver.Identity
	err     error
}

func (r *resolvingTransferService) OwnerSigners(context.Context, driver.TransferAction) ([]driver.Identity, error) {
	return r.signers, r.err
}

func TestRequest_OwnerSignerAuditInfo(t *testing.T) {
	a, b := Identity("a"), Identity("b")

	var nilReq *Request
	info, err := nilReq.OwnerSignerAuditInfo(t.Context(), a)
	require.NoError(t, err)
	assert.Nil(t, info)

	info, err = (&Request{}).OwnerSignerAuditInfo(t.Context(), a)
	require.NoError(t, err)
	assert.Nil(t, info)

	newRequest := func(ts driver.TransferService) *Request {
		tms := &mock.TokenManagerService{}
		tms.TransferServiceReturns(ts)

		return &Request{
			TokenService: &ManagementService{tms: tms},
			Actions: &driver.TokenRequest{Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer0")},
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer1")},
			}},
			Metadata: &driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{
				{IssueMetadata: &driver.IssueMetadata{}},
				{TransferMetadata: &driver.TransferMetadata{}},
				{TransferMetadata: &driver.TransferMetadata{OwnerSigners: []driver.AuditableIdentity{
					{Identity: a, AuditInfo: []byte("ai-a")},
				}}},
			}},
		}
	}
	newResolver := func(signers []driver.Identity, err error) *resolvingTransferService {
		ts := &mock.TransferService{}
		ts.DeserializeTransferActionReturns(&mock.TransferAction{}, nil)

		return &resolvingTransferService{TransferService: ts, signers: signers, err: err}
	}

	t.Run("confirmed by the action", func(t *testing.T) {
		ts := newResolver([]driver.Identity{a}, nil)
		info, err := newRequest(ts).OwnerSignerAuditInfo(t.Context(), a)
		require.NoError(t, err)
		assert.Equal(t, []byte("ai-a"), info)
		require.Equal(t, 1, ts.DeserializeTransferActionCallCount())
		assert.Equal(t, []byte("transfer1"), ts.DeserializeTransferActionArgsForCall(0))
	})
	t.Run("transfer without metadata", func(t *testing.T) {
		ts := newResolver([]driver.Identity{a}, nil)
		r := newRequest(ts)
		r.Metadata.Actions = r.Metadata.Actions[:1] // the transfers have no metadata
		info, err := r.OwnerSignerAuditInfo(t.Context(), a)
		require.NoError(t, err)
		assert.Nil(t, info)
	})
	t.Run("not listed", func(t *testing.T) {
		ts := newResolver([]driver.Identity{a}, nil)
		info, err := newRequest(ts).OwnerSignerAuditInfo(t.Context(), b)
		require.NoError(t, err)
		assert.Nil(t, info)
		assert.Zero(t, ts.DeserializeTransferActionCallCount())
	})
	t.Run("listed but not confirmed by the action", func(t *testing.T) {
		info, err := newRequest(newResolver([]driver.Identity{b}, nil)).OwnerSignerAuditInfo(t.Context(), a)
		require.ErrorContains(t, err, "does not sign for the inputs")
		assert.Nil(t, info)
	})
	t.Run("action without owner signers", func(t *testing.T) {
		_, err := newRequest(newResolver(nil, nil)).OwnerSignerAuditInfo(t.Context(), a)
		require.ErrorContains(t, err, "does not sign for the inputs")
	})
	t.Run("resolver error", func(t *testing.T) {
		_, err := newRequest(newResolver(nil, errors.New("boom"))).OwnerSignerAuditInfo(t.Context(), a)
		require.ErrorContains(t, err, "boom")
	})
	t.Run("deserialization error", func(t *testing.T) {
		ts := newResolver([]driver.Identity{a}, nil)
		ts.DeserializeTransferActionReturns(nil, errors.New("bad action"))
		_, err := newRequest(ts).OwnerSignerAuditInfo(t.Context(), a)
		require.ErrorContains(t, err, "bad action")
	})
	t.Run("driver without resolver", func(t *testing.T) {
		_, err := newRequest(&mock.TransferService{}).OwnerSignerAuditInfo(t.Context(), a)
		require.ErrorContains(t, err, "does not support them")
	})
	t.Run("no token service", func(t *testing.T) {
		r := newRequest(nil)
		r.TokenService = nil
		_, err := r.OwnerSignerAuditInfo(t.Context(), a)
		require.ErrorContains(t, err, "invalid token service")
	})
}
