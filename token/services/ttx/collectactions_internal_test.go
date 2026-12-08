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
	fsclogging "github.com/hyperledger-labs/fabric-smart-client/pkg/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingBinder struct{ bound map[string]string }

func (b *recordingBinder) Bind(_ context.Context, longTerm token.Identity, ephemeral ...token.Identity) error {
	for _, e := range ephemeral {
		b.bound[string(e)] = string(longTerm)
	}

	return nil
}

// newBindTMS returns a TMS with no local wallet, so every identity is external.
func newBindTMS(t *testing.T) *token.ManagementService {
	t.Helper()
	tms := &drivermock.TokenManagerService{}
	tms.WalletServiceReturns(&drivermock.WalletService{})
	ppm := &drivermock.PublicParamsManager{}
	ppm.PublicParametersReturns(&drivermock.PublicParameters{})
	tms.PublicParamsManagerReturns(ppm)
	vp := &tokenmock.VaultProvider{}
	vault := &drivermock.Vault{}
	vault.QueryEngineReturns(&drivermock.QueryEngine{})
	vp.VaultReturns(vault, nil)
	logger, _ := fsclogging.NewTestLogger(t)
	ms, err := token.NewManagementService(token.TMSID{Network: "n", Channel: "c", Namespace: "ns"}, tms, logger, vp, nil, nil)
	require.NoError(t, err)

	return ms
}

func transferEntry(sender, receiver string) *driver.ActionMetadataEntry {
	return &driver.ActionMetadataEntry{TransferMetadata: &driver.TransferMetadata{
		Inputs:  []*driver.TransferInputMetadata{{Senders: []*driver.AuditableIdentity{{Identity: token.Identity(sender)}}}},
		Outputs: []*driver.TransferOutputMetadata{{Receivers: []*driver.AuditableIdentity{{Identity: token.Identity(receiver)}}}},
	}}
}

// merged returns a request with the actions of base followed by extra, as appendPayload leaves tx.TokenRequest.
func merged(ms *token.ManagementService, base *token.Request, extra ...*driver.ActionMetadataEntry) *token.Request {
	r := token.NewRequest(ms, "anchor")
	r.Metadata.Actions = append(append([]*driver.ActionMetadataEntry{}, base.Metadata.Actions...), extra...)

	return r
}

// Regression test for #2867: each counterparty's identities are bound to that counterparty only,
// even though add replaces tx.TokenRequest.
func TestBindNewActions(t *testing.T) {
	ms := newBindTMS(t)
	tx := &Transaction{Payload: &Payload{TokenRequest: token.NewRequest(ms, "anchor")}}
	tx.TokenRequest.Metadata.Actions = []*driver.ActionMetadataEntry{transferEntry("alice-eph", "carol-remote")}
	b := &recordingBinder{bound: map[string]string{}}

	require.NoError(t, bindNewActions(t.Context(), tx, b, token.Identity("bob-lt"), func() error {
		tx.TokenRequest = merged(ms, tx.TokenRequest, transferEntry("bob-eph", "alice-eph"))

		return nil
	}))
	require.NoError(t, bindNewActions(t.Context(), tx, b, token.Identity("charlie-lt"), func() error {
		tx.TokenRequest = merged(ms, tx.TokenRequest, transferEntry("charlie-eph", "alice-eph"))

		return nil
	}))

	assert.Equal(t, "bob-lt", b.bound["bob-eph"], "earlier counterparty must keep its binding")
	assert.Equal(t, "charlie-lt", b.bound["charlie-eph"])
	assert.NotContains(t, b.bound, "carol-remote", "the initiator's own actions are not bound to a counterparty")
}

func TestBindNewActions_AddFails(t *testing.T) {
	ms := newBindTMS(t)
	tx := &Transaction{Payload: &Payload{TokenRequest: token.NewRequest(ms, "anchor")}}
	b := &recordingBinder{bound: map[string]string{}}

	err := bindNewActions(t.Context(), tx, b, token.Identity("bob-lt"), func() error { return errors.New("boom") })
	require.ErrorContains(t, err, "boom")
	assert.Empty(t, b.bound)
}
