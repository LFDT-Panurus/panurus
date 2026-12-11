/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package audit

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

func buildHonestIssueAuditContext(t *testing.T) (*AuditContext, *mock.Deserializer) {
	t.Helper()

	issuer := driver.Identity("issuer1")
	owner := driver.Identity("bob")
	des := &mock.Deserializer{}
	des.RecipientsCalls(func(raw driver.Identity) ([]driver.Identity, error) {
		return []driver.Identity{raw}, nil
	})
	omRaw, err := (&actions.OutputMetadata{Issuer: issuer}).Serialize()
	require.NoError(t, err)

	action := &actions.IssueAction{
		Issuer:  issuer,
		Outputs: []*actions.Output{{Owner: owner, Type: "USD", Quantity: "0x64"}},
	}
	metadata := &driver.IssueMetadata{
		Issuer: driver.AuditableIdentity{Identity: issuer, AuditInfo: []byte("issuer-audit")},
		Outputs: []*driver.IssueOutputMetadata{
			{
				OutputMetadata:  omRaw,
				OutputAuditInfo: []byte("bob-audit"),
				Receivers:       []*driver.AuditableIdentity{{Identity: owner, AuditInfo: []byte("bob-audit")}},
			},
		},
	}
	pp := &setup.PublicParams{QuantityPrecision: 64}
	pp.AddIssuer(issuer)

	return &AuditContext{
		PP:                   pp,
		TokenRequestMetadata: &driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{{IssueMetadata: metadata}}},
		Deserializer:         des,
		AuditTokens:          map[string]*token.Token{},
		IssueAction:          action,
	}, des
}

func TestIssueAuditValidate_IssuerAndOutputBinding(t *testing.T) {
	validate := IssueAuditValidate()

	t.Run("honest issue is accepted", func(t *testing.T) {
		ctx, _ := buildHonestIssueAuditContext(t)
		require.NoError(t, validate(t.Context(), ctx))
	})

	t.Run("unauthorized issuer is rejected", func(t *testing.T) {
		ctx, _ := buildHonestIssueAuditContext(t)
		unauthorized := driver.Identity("mallory-issuer")
		ctx.IssueAction.Issuer = unauthorized
		ctx.TokenRequestMetadata.Actions[0].IssueMetadata.Issuer.Identity = unauthorized
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "is not a recognized issuer")
	})

	t.Run("empty issuer audit info is rejected", func(t *testing.T) {
		ctx, _ := buildHonestIssueAuditContext(t)
		ctx.TokenRequestMetadata.Actions[0].IssueMetadata.Issuer.AuditInfo = nil
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "issuer has empty audit info")
	})

	t.Run("mismatched issuer audit info is rejected", func(t *testing.T) {
		ctx, des := buildHonestIssueAuditContext(t)
		des.MatchIdentityReturns(errors.New("mismatch"))
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "issuer audit info does not match")
	})

	t.Run("spoofed output receiver is rejected", func(t *testing.T) {
		ctx, _ := buildHonestIssueAuditContext(t)
		// On-chain owner is Mallory, metadata claims receiver is Bob.
		ctx.IssueAction.Outputs[0].Owner = []byte("mallory")
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "does not match receiver identity")
	})

	t.Run("empty output audit info is rejected", func(t *testing.T) {
		ctx, _ := buildHonestIssueAuditContext(t)
		ctx.TokenRequestMetadata.Actions[0].IssueMetadata.Outputs[0].OutputAuditInfo = nil
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "has empty audit info")
	})

	t.Run("nil receiver is rejected", func(t *testing.T) {
		ctx, _ := buildHonestIssueAuditContext(t)
		ctx.TokenRequestMetadata.Actions[0].IssueMetadata.Outputs[0].Receivers[0] = nil
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "receiver at index [0] for output [0] is nil")
	})

	t.Run("mismatched output metadata issuer is rejected", func(t *testing.T) {
		ctx, _ := buildHonestIssueAuditContext(t)
		badOM, err := (&actions.OutputMetadata{Issuer: []byte("other-issuer")}).Serialize()
		require.NoError(t, err)
		ctx.TokenRequestMetadata.Actions[0].IssueMetadata.Outputs[0].OutputMetadata = badOM
		err = validate(t.Context(), ctx)
		require.ErrorContains(t, err, "issuer in metadata for output [0] does not match issuer in action")
	})
}

func TestTransferAuditValidate_OutputReceiverBinding(t *testing.T) {
	validate := TransferAuditValidate()

	t.Run("spoofed output receiver is rejected", func(t *testing.T) {
		ctx, _ := buildInputSenderAuditContext(t)
		// On-chain output goes to Mallory while metadata claims Carol.
		ctx.TransferAction.Outputs[0].Owner = []byte("mallory")
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "does not match receiver identity")
	})

	t.Run("empty output audit info is rejected", func(t *testing.T) {
		ctx, _ := buildInputSenderAuditContext(t)
		ctx.TokenRequestMetadata.Actions[0].TransferMetadata.Outputs[0].OutputAuditInfo = nil
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "has empty audit info")
	})

	t.Run("nil receiver in output metadata is rejected", func(t *testing.T) {
		ctx, _ := buildInputSenderAuditContext(t)
		ctx.TokenRequestMetadata.Actions[0].TransferMetadata.Outputs[0].Receivers[0] = nil
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "receiver at index [0] for output [0] is nil")
	})

	t.Run("receiver count mismatch is rejected", func(t *testing.T) {
		ctx, _ := buildInputSenderAuditContext(t)
		ctx.TokenRequestMetadata.Actions[0].TransferMetadata.Outputs[0].Receivers = nil
		err := validate(t.Context(), ctx)
		require.ErrorContains(t, err, "has [1] recipients but metadata has [0] receivers")
	})
}
