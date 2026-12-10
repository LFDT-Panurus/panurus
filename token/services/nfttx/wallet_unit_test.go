/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package nfttx_test

import (
	"errors"
	"testing"

	driver_mock "github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	token_mock "github.com/LFDT-Panurus/panurus/token/mock"
	"github.com/LFDT-Panurus/panurus/token/services/nfttx"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockTMSProvider struct{}

func (m *mockTMSProvider) GetManagementService(opts ...token.ServiceOption) (*token.ManagementService, error) {
	return &token.ManagementService{}, nil
}

func getFakeCtx() *Context {
	fakeCtx := &Context{}
	fakeCtx.GetServiceCalls(func(v any) (any, error) {
		if _, ok := v.(*token.ManagementServiceProvider); ok {
			return &mockTMSProvider{}, nil
		}

		return nil, nil
	})

	return fakeCtx
}

type dummyNormalizer struct{}

func (d *dummyNormalizer) Normalize(opt *token.ServiceOptions) (*token.ServiceOptions, error) {
	return opt, nil
}

type dummyTMSProvider struct{}

func (d *dummyTMSProvider) GetTokenManagerService(opts driver.ServiceOptions) (driver.TokenManagerService, error) {
	return nil, errors.New("dummy tms provider error")
}
func (d *dummyTMSProvider) Update(opts driver.ServiceOptions) error {
	return nil
}

func (d *dummyTMSProvider) ConfigurationFor(network, channel, namespace string) (driver.Configuration, error) {
	return nil, errors.New("dummy tms provider error")
}

type dummyTMSProviderSuccess struct{}

func (d *dummyTMSProviderSuccess) GetTokenManagerService(opts driver.ServiceOptions) (driver.TokenManagerService, error) {
	mockTMS := &driver_mock.TokenManagerService{}
	mockTMS.WalletServiceReturns(&driver_mock.WalletService{})
	mockTMS.ValidatorReturns(&driver_mock.Validator{}, nil)
	mockAuth := &driver_mock.Authorization{}
	mockTMS.AuthorizationReturns(mockAuth)
	mockPPM := &driver_mock.PublicParamsManager{}
	mockPP := &driver_mock.PublicParameters{}
	mockPP.PrecisionReturns(64)
	mockPPM.PublicParametersReturns(mockPP)
	mockTMS.PublicParamsManagerReturns(mockPPM)

	return mockTMS, nil
}
func (d *dummyTMSProviderSuccess) Update(opts driver.ServiceOptions) error {
	return nil
}

func (d *dummyTMSProviderSuccess) ConfigurationFor(network, channel, namespace string) (driver.Configuration, error) {
	return nil, errors.New("not implemented")
}

func getErrorCtx() *Context {
	fakeCtx := &Context{}
	p := token.NewManagementServiceProvider(nil, &dummyTMSProvider{}, &dummyNormalizer{}, nil, nil, nil)
	fakeCtx.GetServiceCalls(func(v any) (any, error) {
		if _, ok := v.(*token.ManagementServiceProvider); ok {
			return p, nil
		}

		return nil, nil
	})

	return fakeCtx
}

func getSuccessCtx() *Context {
	fakeCtx := &Context{}
	mockVP := &token_mock.VaultProvider{}
	mockVP.VaultReturns(&driver_mock.Vault{}, nil)

	p := token.NewManagementServiceProvider(nil, &dummyTMSProviderSuccess{}, &dummyNormalizer{}, mockVP, nil, nil)
	fakeCtx.GetServiceCalls(func(v any) (any, error) {
		if _, ok := v.(*token.ManagementServiceProvider); ok {
			return p, nil
		}

		return nil, nil
	})

	return fakeCtx
}

func TestMyWallet(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.MyWallet(nil)
	})
	// This will panic inside because the WalletManager is nil
	assert.Panics(t, func() {
		nfttx.MyWallet(getFakeCtx())
	})
	assert.Nil(t, nfttx.MyWallet(getErrorCtx()))
	assert.NotNil(t, nfttx.MyWallet(getSuccessCtx()))
}

func TestMyWalletFromTx(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.MyWalletFromTx(nil, &nfttx.Transaction{Transaction: &ttx.Transaction{}})
	})
}

func TestGetWallet(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.GetWallet(nil, "my-owner")
	})
	assert.Panics(t, func() {
		nfttx.GetWallet(getFakeCtx(), "my-owner")
	})
	assert.Nil(t, nfttx.GetWallet(getErrorCtx(), "my-owner"))
	assert.NotNil(t, nfttx.GetWallet(getSuccessCtx(), "my-owner"))
}

func TestGetWalletForChannel(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.GetWalletForChannel(nil, "my-channel", "my-owner")
	})
	assert.Panics(t, func() {
		nfttx.GetWalletForChannel(getFakeCtx(), "my-channel", "my-owner")
	})
	assert.Nil(t, nfttx.GetWalletForChannel(getErrorCtx(), "my-channel", "my-owner"))
	assert.NotNil(t, nfttx.GetWalletForChannel(getSuccessCtx(), "my-channel", "my-owner"))
}

func TestMyIssuerWallet(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.MyIssuerWallet(nil)
	})
	assert.Panics(t, func() {
		nfttx.MyIssuerWallet(getFakeCtx())
	})
	assert.Nil(t, nfttx.MyIssuerWallet(getErrorCtx()))
	assert.NotNil(t, nfttx.MyIssuerWallet(getSuccessCtx()))
}

func TestGetIssuerWallet(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.GetIssuerWallet(nil, "issuer-id")
	})
	assert.Panics(t, func() {
		nfttx.GetIssuerWallet(getFakeCtx(), "issuer-id")
	})
	assert.Nil(t, nfttx.GetIssuerWallet(getErrorCtx(), "issuer-id"))
	assert.NotNil(t, nfttx.GetIssuerWallet(getSuccessCtx(), "issuer-id"))
}

func TestGetIssuerWalletForChannel(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.GetIssuerWalletForChannel(nil, "my-channel", "issuer-id")
	})
	assert.Panics(t, func() {
		nfttx.GetIssuerWalletForChannel(getFakeCtx(), "my-channel", "issuer-id")
	})
	assert.Nil(t, nfttx.GetIssuerWalletForChannel(getErrorCtx(), "my-channel", "issuer-id"))
	assert.NotNil(t, nfttx.GetIssuerWalletForChannel(getSuccessCtx(), "my-channel", "issuer-id"))
}

func TestMyAuditorWallet(t *testing.T) {
	assert.Panics(t, func() {
		nfttx.MyAuditorWallet(nil)
	})
	assert.Panics(t, func() {
		nfttx.MyAuditorWallet(getFakeCtx())
	})
	assert.Nil(t, nfttx.MyAuditorWallet(getErrorCtx()))
	assert.NotNil(t, nfttx.MyAuditorWallet(getSuccessCtx()))
}

func TestWithType(t *testing.T) {
	opts := &token.ListTokensOptions{}
	optFunc := nfttx.WithType(token2.Type("my-type"))
	err := optFunc(opts)
	require.NoError(t, err)
	assert.Equal(t, token2.Type("my-type"), opts.TokenType)
}

func TestOwnerWallet_QueryByKey(t *testing.T) {
	ow := &nfttx.OwnerWallet{
		ServiceProvider: nil,
		Precision:       64,
	}
	assert.Panics(t, func() {
		_ = ow.QueryByKey(t.Context(), &House{}, "LinearID", "123")
	})
}

// QueryByKey must search the vault of the wallet's TMS, not the vault of the default TMS.
func TestOwnerWallet_QueryByKey_UsesWalletTMS(t *testing.T) {
	// one query engine per channel, created with the TMS of that channel
	engines := map[string]*driver_mock.QueryEngine{}
	vp := &token_mock.VaultProvider{}
	vp.VaultCalls(func(_ string, channel string, _ string) (driver.Vault, error) {
		qe, ok := engines[channel]
		if !ok {
			qe = &driver_mock.QueryEngine{}
			qe.UnspentTokensIteratorByReturns(&driver_mock.UnspentTokensIterator{}, nil)
			engines[channel] = qe
		}
		v := &driver_mock.Vault{}
		v.QueryEngineReturns(qe)

		return v, nil
	})
	ow := &driver_mock.OwnerWallet{}
	ow.IDReturns("alice")
	ws := &driver_mock.WalletService{}
	ws.OwnerWalletReturns(ow, nil)
	pp := &driver_mock.PublicParameters{}
	pp.PrecisionReturns(64)
	ppm := &driver_mock.PublicParamsManager{}
	ppm.PublicParametersReturns(pp)
	tms := &driver_mock.TokenManagerService{}
	tms.WalletServiceReturns(ws)
	tms.ValidatorReturns(&driver_mock.Validator{}, nil)
	tms.AuthorizationReturns(&driver_mock.Authorization{})
	tms.PublicParamsManagerReturns(ppm)
	tp := &driver_mock.TokenManagerServiceProvider{}
	tp.GetTokenManagerServiceReturns(tms, nil)
	p := token.NewManagementServiceProvider(nil, tp, &dummyNormalizer{}, vp, nil, nil)
	viewCtx := &Context{}
	viewCtx.ContextReturns(t.Context())
	viewCtx.GetServiceCalls(func(v any) (any, error) {
		if _, ok := v.(*token.ManagementServiceProvider); ok {
			return p, nil
		}

		return nil, nil
	})

	w := nfttx.GetWalletForChannel(viewCtx, "ch2", "alice")
	require.NotNil(t, w)
	require.Equal(t, "ch2", w.TMS().Channel())

	// the wallet holds no NFT, so nothing is found
	err := w.QueryByKey(t.Context(), &House{}, "LinearID", "123")
	require.ErrorIs(t, err, nfttx.ErrNoResults)

	for channel, qe := range engines {
		t.Logf("vault of channel [%s]: %d unspent token queries", channel, qe.UnspentTokensIteratorByCallCount())
	}
	require.Contains(t, engines, "ch2")
	require.Equal(t, 1, engines["ch2"].UnspentTokensIteratorByCallCount(), "QueryByKey did not search the wallet's TMS")
	_, wallet, _ := engines["ch2"].UnspentTokensIteratorByArgsForCall(0)
	require.Equal(t, "alice", wallet)
	if qe, ok := engines[""]; ok {
		require.Zero(t, qe.UnspentTokensIteratorByCallCount(), "QueryByKey searched the default TMS")
	}
}

// QueryByKey returns an error, and does not fall back to the default TMS, when the wallet has no TMS.
func TestOwnerWallet_QueryByKey_NoTMS(t *testing.T) {
	// a wallet manager built from a wallet service alone has no TMS
	dw := &driver_mock.OwnerWallet{}
	dw.IDReturns("alice")
	ws := &driver_mock.WalletService{}
	ws.OwnerWalletReturns(dw, nil)
	w, err := token.NewWalletManager(ws).OwnerWallet(t.Context(), "alice")
	require.NoError(t, err)
	require.Nil(t, w.TMS())

	ow := &nfttx.OwnerWallet{OwnerWallet: w}
	err = ow.QueryByKey(t.Context(), &House{}, "LinearID", "123")
	require.EqualError(t, err, "wallet has no token management service")
}
