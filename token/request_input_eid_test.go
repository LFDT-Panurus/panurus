/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestRequestForInputEID(t *testing.T, inputTokens []*token.Token, ws *mock.WalletService) *Request {
	t.Helper()

	qe := &mock.QueryEngine{}
	qe.GetTokensReturns(inputTokens, nil)

	vault := &mock.Vault{}
	vault.QueryEngineReturns(qe)

	pp := &mock.PublicParameters{}
	pp.PrecisionReturns(64)
	pp.MaxTokenValueReturns(1000)

	ppm := &mock.PublicParamsManager{}
	ppm.PublicParametersReturns(pp)

	tms := &mock.TokenManagerService{}
	tms.PublicParamsManagerReturns(ppm)
	if ws != nil {
		tms.WalletServiceReturns(ws)
	}

	ms := &ManagementService{
		logger:        logging.MustGetLogger(),
		tms:           tms,
		vault:         &Vault{v: vault, logger: logging.MustGetLogger()},
		walletManager: &WalletManager{walletService: ws},
		publicParametersManager: &PublicParametersManager{
			ppm: ppm,
			pp:  &PublicParameters{PublicParameters: pp},
		},
	}

	return NewRequest(ms, "test-anchor")
}

func TestParseInputIDs_SingleSenderEID(t *testing.T) {
	ctx := t.Context()
	ids := []*token.ID{
		{TxId: "tx1", Index: 0},
		{TxId: "tx2", Index: 0},
	}

	t.Run("rejects tokens belonging to different enrollment IDs", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			return string(id), "", nil
		}

		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "0x14"},
		}, ws)

		_, _, _, err := req.parseInputIDs(ctx, ids)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "multiple enrollment IDs")
		assert.Contains(t, err.Error(), "alice")
		assert.Contains(t, err.Error(), "bob")
	})

	t.Run("accepts tokens belonging to the same enrollment ID", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHReturns("alice", "rh", nil)

		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("alice-1"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("alice-2"), Type: "USD", Quantity: "0x14"},
		}, ws)

		gotIDs, sum, typ, err := req.parseInputIDs(ctx, ids)
		require.NoError(t, err)
		assert.Equal(t, ids, gotIDs)
		assert.Equal(t, token.Type("USD"), typ)
		assert.Equal(t, "30", sum.Decimal())
	})

	t.Run("accepts single token without resolving enrollment ID", func(t *testing.T) {
		ws := &mock.WalletService{}
		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("composite-or-htlc"), Type: "USD", Quantity: "0x0a"},
		}, ws)

		gotIDs, sum, typ, err := req.parseInputIDs(ctx, ids[:1])
		require.NoError(t, err)
		assert.Equal(t, ids[:1], gotIDs)
		assert.Equal(t, token.Type("USD"), typ)
		assert.Equal(t, "10", sum.Decimal())
		assert.Zero(t, ws.GetAuditInfoCallCount())
		assert.Zero(t, ws.GetEIDAndRHCallCount())
	})

	t.Run("skips tokens with empty enrollment ID or missing local audit info", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			if string(id) == "no-audit" {
				return nil, nil
			}

			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			if string(id) == "composite-cross-eid" {
				return "", "", nil
			}

			return "alice", "", nil
		}

		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("no-audit"), Type: "USD", Quantity: "0x05"},
			{Owner: []byte("composite-cross-eid"), Type: "USD", Quantity: "0x05"},
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x0a"},
		}, ws)

		threeIDs := []*token.ID{
			{TxId: "tx1", Index: 0},
			{TxId: "tx2", Index: 0},
			{TxId: "tx3", Index: 0},
		}
		_, sum, typ, err := req.parseInputIDs(ctx, threeIDs)
		require.NoError(t, err)
		assert.Equal(t, token.Type("USD"), typ)
		assert.Equal(t, "20", sum.Decimal())
	})

	t.Run("skips unresolvable identity when context is live and propagates when canceled", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			if string(id) == "legacy" {
				return "", "", errors.Join(driver.ErrUnresolvableIdentity, errors.New("no deserializer"))
			}

			return "alice", "", nil
		}

		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("legacy"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x14"},
		}, ws)

		_, sum, typ, err := req.parseInputIDs(ctx, ids)
		require.NoError(t, err)
		assert.Equal(t, token.Type("USD"), typ)
		assert.Equal(t, "30", sum.Decimal())

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		wsCanceled := &mock.WalletService{}
		wsCanceled.GetAuditInfoReturns([]byte("audit"), nil)
		wsCanceled.GetEIDAndRHReturns("", "", errors.Join(driver.ErrUnresolvableIdentity, context.Canceled))

		reqCanceled := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "0x14"},
		}, wsCanceled)

		_, _, _, err = reqCanceled.parseInputIDs(canceledCtx, ids)
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})

	t.Run("propagates wallet service errors", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns(nil, errors.New("db unavailable"))

		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "0x14"},
		}, ws)

		_, _, _, err := req.parseInputIDs(ctx, ids)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "db unavailable")
	})
}

func TestRequest_TransferAndRedeem_RejectMultiEIDWithTokenIDs(t *testing.T) {
	ctx := t.Context()
	ids := []*token.ID{
		{TxId: "tx1", Index: 0},
		{TxId: "tx2", Index: 0},
	}

	newMultiEIDReq := func() *Request {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			return string(id), "", nil
		}

		return newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("alice"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "0x14"},
		}, ws)
	}

	t.Run("Transfer fails fast", func(t *testing.T) {
		req := newMultiEIDReq()
		_, err := req.Transfer(ctx, &OwnerWallet{}, "USD", []uint64{30}, []Identity{Identity("carol")}, WithTokenIDs(ids...))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "multiple enrollment IDs")
	})

	t.Run("Redeem fails fast", func(t *testing.T) {
		req := newMultiEIDReq()
		_, err := req.Redeem(ctx, &OwnerWallet{}, "USD", 30, WithTokenIDs(ids...))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "multiple enrollment IDs")
	})
}

func TestRequest_TransferAndRedeem_RejectCompositeAndRegularDifferentEID(t *testing.T) {
	ctx := t.Context()
	ids := []*token.ID{
		{TxId: "tx1", Index: 0},
		{TxId: "tx2", Index: 0},
	}

	newCompositeMixReq := func() *Request {
		ws := &mock.WalletService{}
		// Composite owner has no direct audit-info entry in WalletService, so
		// parseInputIDs skips it; TransferService.Transfer synthesizes its audit info.
		ws.GetAuditInfoStub = func(_ context.Context, id driver.Identity) ([]byte, error) {
			if string(id) == "composite-alice" {
				return nil, nil
			}

			return []byte("audit-" + string(id)), nil
		}
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, auditInfo []byte) (string, string, error) {
			if string(id) == "composite-alice" && len(auditInfo) > 0 {
				return "alice", "", nil
			}
			if string(id) == "bob" {
				return "bob", "", nil
			}

			return "", "", nil
		}

		req := newTestRequestForInputEID(t, []*token.Token{
			{Owner: []byte("composite-alice"), Type: "USD", Quantity: "0x0a"},
			{Owner: []byte("bob"), Type: "USD", Quantity: "0x14"},
		}, ws)

		ts := &mock.TransferService{}
		action := &mock.TransferAction{}
		action.SerializeReturns([]byte("raw-action"), nil)
		ts.TransferReturns(action, &driver.TransferMetadata{
			Inputs: []*driver.TransferInputMetadata{
				{
					TokenID: ids[0],
					Senders: []*driver.AuditableIdentity{
						{Identity: driver.Identity("composite-alice"), AuditInfo: []byte("synthesized-alice-audit")},
					},
				},
				{
					TokenID: ids[1],
					Senders: []*driver.AuditableIdentity{
						{Identity: driver.Identity("bob"), AuditInfo: []byte("audit-bob")},
					},
				},
			},
		}, nil)

		tms := req.TokenService.tms.(*mock.TokenManagerService)
		tms.TransferServiceReturns(ts)
		tms.CertificationServiceReturns(nil)

		return req
	}

	t.Run("Transfer rejects synthesized composite+regular EID mismatch without mutating request", func(t *testing.T) {
		req := newCompositeMixReq()
		_, err := req.Transfer(ctx, &OwnerWallet{}, "USD", []uint64{30}, []Identity{Identity("carol")}, WithTokenIDs(ids...))
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.Empty(t, req.Actions.Actions)
		assert.Empty(t, req.Metadata.Actions)
	})

	t.Run("Redeem rejects synthesized composite+regular EID mismatch without mutating request", func(t *testing.T) {
		req := newCompositeMixReq()
		_, err := req.Redeem(ctx, &OwnerWallet{}, "USD", 30, WithTokenIDs(ids...))
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.Empty(t, req.Actions.Actions)
		assert.Empty(t, req.Metadata.Actions)
	})
}
