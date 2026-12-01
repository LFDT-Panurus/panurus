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

func senderMetadata(senders ...*driver.AuditableIdentity) *driver.TransferMetadata {
	meta := &driver.TransferMetadata{}
	for i, s := range senders {
		meta.Inputs = append(meta.Inputs, &driver.TransferInputMetadata{
			TokenID: &token.ID{TxId: "tx", Index: uint64(i)},
			Senders: []*driver.AuditableIdentity{s},
		})
	}

	return meta
}

func sender(id string) *driver.AuditableIdentity {
	return &driver.AuditableIdentity{Identity: driver.Identity(id)}
}

func TestCheckSingleTransferMetadataEID(t *testing.T) {
	ctx := t.Context()

	auditInfoPerID := func(_ context.Context, id driver.Identity) ([]byte, error) {
		return []byte("audit-" + string(id)), nil
	}

	t.Run("rejects senders belonging to different enrollment IDs without leaking them", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = auditInfoPerID
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			return string(id), "", nil
		}
		req := newTestRequestForInputEID(t, nil, ws)

		err := req.checkSingleTransferMetadataEID(ctx, senderMetadata(sender("alice"), sender("bob")))
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")
	})

	t.Run("accepts senders belonging to the same enrollment ID", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = auditInfoPerID
		ws.GetEIDAndRHReturns("alice", "rh", nil)
		req := newTestRequestForInputEID(t, nil, ws)

		require.NoError(t, req.checkSingleTransferMetadataEID(ctx, senderMetadata(sender("alice-1"), sender("alice-2"))))
		assert.Equal(t, 2, ws.GetEIDAndRHCallCount())
	})

	t.Run("accepts a single sender without resolving its enrollment ID", func(t *testing.T) {
		ws := &mock.WalletService{}
		req := newTestRequestForInputEID(t, nil, ws)

		require.NoError(t, req.checkSingleTransferMetadataEID(ctx, senderMetadata(sender("composite-or-htlc"))))
		assert.Zero(t, ws.GetAuditInfoCallCount())
		assert.Zero(t, ws.GetEIDAndRHCallCount())
	})

	t.Run("skips senders with empty enrollment ID or missing local audit info", func(t *testing.T) {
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

			return string(id), "", nil
		}
		req := newTestRequestForInputEID(t, nil, ws)

		require.NoError(t, req.checkSingleTransferMetadataEID(ctx, senderMetadata(sender("no-audit"), sender("composite-cross-eid"), sender("alice"))))
	})

	t.Run("skips unresolvable identity when context is live and propagates when canceled", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoStub = auditInfoPerID
		ws.GetEIDAndRHStub = func(_ context.Context, id driver.Identity, _ []byte) (string, string, error) {
			if string(id) == "legacy" {
				return "", "", errors.Join(driver.ErrUnresolvableIdentity, errors.New("no deserializer"))
			}

			return "alice", "", nil
		}
		req := newTestRequestForInputEID(t, nil, ws)
		require.NoError(t, req.checkSingleTransferMetadataEID(ctx, senderMetadata(sender("legacy"), sender("alice"))))

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		wsCanceled := &mock.WalletService{}
		wsCanceled.GetAuditInfoReturns([]byte("audit"), nil)
		wsCanceled.GetEIDAndRHReturns("", "", errors.Join(driver.ErrUnresolvableIdentity, context.Canceled))
		reqCanceled := newTestRequestForInputEID(t, nil, wsCanceled)

		err := reqCanceled.checkSingleTransferMetadataEID(canceledCtx, senderMetadata(sender("alice"), sender("bob")))
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("propagates wallet service errors", func(t *testing.T) {
		ws := &mock.WalletService{}
		ws.GetAuditInfoReturns(nil, errors.New("db unavailable"))
		req := newTestRequestForInputEID(t, nil, ws)

		err := req.checkSingleTransferMetadataEID(ctx, senderMetadata(sender("alice"), sender("bob")))
		require.ErrorContains(t, err, "db unavailable")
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
