/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"testing"

	drivermock "github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	tokenmock "github.com/LFDT-Panurus/panurus/internal/mock/token/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/ttx/dep"
	fsclogging "github.com/hyperledger-labs/fabric-smart-client/pkg/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type derivingIP struct {
	*drivermock.IdentityProvider
	signer driver.Signer
	err    error
}

func (d *derivingIP) DeriveSigner(context.Context, driver.Identity, []byte) (driver.Signer, error) {
	return d.signer, d.err
}

type sigServiceTMS struct {
	dep.TokenManagementServiceWithExtensions
	ss *token.SignatureService
}

func (f *sigServiceTMS) SigService() *token.SignatureService { return f.ss }

// confirmingTS is a transfer service whose actions have the passed owner signers.
type confirmingTS struct {
	*drivermock.TransferService
	signers []driver.Identity
}

func (c *confirmingTS) OwnerSigners(context.Context, driver.TransferAction) ([]driver.Identity, error) {
	return c.signers, nil
}

// newDerivedView returns a view whose request lists signers as the owner signers of one transfer.
// The transfer action confirms the confirmed identities, or signers if confirmed is nil.
func newDerivedView(t *testing.T, ip driver.IdentityProvider, signers []driver.AuditableIdentity, confirmed ...driver.Identity) (*CollectEndorsementsView, *fakeViewContext) {
	t.Helper()
	if confirmed == nil {
		for _, s := range signers {
			confirmed = append(confirmed, s.Identity)
		}
	}
	ts := &confirmingTS{TransferService: &drivermock.TransferService{}, signers: confirmed}
	ts.DeserializeTransferActionReturns(&drivermock.TransferAction{}, nil)
	tms := &drivermock.TokenManagerService{}
	tms.TransferServiceReturns(ts)
	tms.WalletServiceReturns(&drivermock.WalletService{})
	ppm := &drivermock.PublicParamsManager{}
	ppm.PublicParametersReturns(&drivermock.PublicParameters{})
	tms.PublicParamsManagerReturns(ppm)
	vault := &drivermock.Vault{}
	vault.QueryEngineReturns(&drivermock.QueryEngine{})
	vp := &tokenmock.VaultProvider{}
	vp.VaultReturns(vault, nil)
	logger, _ := fsclogging.NewTestLogger(t)
	ms, err := token.NewManagementService(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}, tms, logger, vp, nil, nil)
	require.NoError(t, err)

	req := token.NewRequest(ms, "anchor")
	req.Actions.Actions = []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("transfer")}}
	req.Metadata.Actions = []*driver.ActionMetadataEntry{
		{TransferMetadata: &driver.TransferMetadata{OwnerSigners: signers}},
	}
	tx := &Transaction{
		Payload: &Payload{TokenRequest: req},
		TMS:     &sigServiceTMS{ss: token.NewSignatureService(&drivermock.Deserializer{}, ip)},
	}

	return &CollectEndorsementsView{tx: tx}, &fakeViewContext{t: t}
}

func TestTryDerivedSignature(t *testing.T) {
	id := driver.Identity("owner")
	raw := []byte("raw")
	listed := []driver.AuditableIdentity{{Identity: id, AuditInfo: []byte("ai")}}

	t.Run("signer not listed", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		v, ctx := newDerivedView(t, ip, listed)
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity("other"), raw)
		require.NoError(t, err)
		assert.False(t, handled)
		assert.Nil(t, sigma)
	})

	t.Run("empty audit info", func(t *testing.T) {
		s := &drivermock.Signer{}
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, []driver.AuditableIdentity{{Identity: id}})
		_, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.False(t, handled)
		assert.Equal(t, 0, s.SignCallCount())
	})

	t.Run("derivation unsupported", func(t *testing.T) {
		v, ctx := newDerivedView(t, &drivermock.IdentityProvider{}, listed)
		_, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.False(t, handled)
	})

	t.Run("derivation error", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no key")}
		v, ctx := newDerivedView(t, ip, listed)
		_, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.False(t, handled)
	})

	t.Run("owner signer not confirmed by the action", func(t *testing.T) {
		s := &drivermock.Signer{}
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, listed, driver.Identity("other"))
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.ErrorContains(t, err, "does not sign for the inputs")
		assert.True(t, handled)
		assert.Nil(t, sigma)
		assert.Zero(t, s.SignCallCount())
	})

	t.Run("success", func(t *testing.T) {
		s := &drivermock.Signer{}
		s.SignReturns([]byte("sigma"), nil)
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, listed)
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.NoError(t, err)
		assert.True(t, handled)
		assert.Equal(t, []byte("sigma"), sigma)
		assert.Equal(t, raw, s.SignArgsForCall(0))
	})

	t.Run("sign error", func(t *testing.T) {
		s := &drivermock.Signer{}
		s.SignReturns(nil, errors.New("sign failed"))
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: s}
		v, ctx := newDerivedView(t, ip, listed)
		sigma, handled, err := v.tryDerivedSignature(ctx, view.Identity(id), raw)
		require.ErrorContains(t, err, "sign failed")
		assert.True(t, handled)
		assert.Nil(t, sigma)
	})
}

func TestExtractDerivedSigners(t *testing.T) {
	id := token.Identity("owner")
	listed := []driver.AuditableIdentity{{Identity: id, AuditInfo: []byte("ai")}}
	newView := func(ip driver.IdentityProvider) *EndorseView {
		v, _ := newDerivedView(t, ip, listed)

		return &EndorseView{tx: v.tx}
	}

	t.Run("derivable owner signer", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		res, err := newView(ip).extractDerivedSigners(t.Context(), nil)
		require.NoError(t, err)
		assert.Equal(t, []token.Identity{id}, res)
	})
	t.Run("already known", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		res, err := newView(ip).extractDerivedSigners(t.Context(), []token.Identity{id})
		require.NoError(t, err)
		assert.Empty(t, res)
	})
	t.Run("no key to derive", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, err: errors.New("no key")}
		res, err := newView(ip).extractDerivedSigners(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, res)
	})
	t.Run("not confirmed by the action", func(t *testing.T) {
		ip := &derivingIP{IdentityProvider: &drivermock.IdentityProvider{}, signer: &drivermock.Signer{}}
		v, _ := newDerivedView(t, ip, listed, token.Identity("other"))
		_, err := (&EndorseView{tx: v.tx}).extractDerivedSigners(t.Context(), nil)
		require.ErrorContains(t, err, "does not sign for the inputs")
	})
}
