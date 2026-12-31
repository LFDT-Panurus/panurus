/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package audit

import (
	"bytes"
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/require"
)

type pqSpendDeserializer struct {
	*mock.Deserializer
	validSig bool
}

func (d *pqSpendDeserializer) GetOwnerVerifier(_ context.Context, _ driver.Identity) (driver.Verifier, error) {
	v := &mock.Verifier{}
	if !d.validSig {
		v.VerifyReturns(errors.New("forged signature"))
	}

	return v, nil
}

func (d *pqSpendDeserializer) MatchIdentity(_ context.Context, id driver.Identity, ai []byte) error {
	parts := bytes.Split(ai, []byte(":"))
	if len(parts) != 2 || !bytes.Equal(id, parts[0]) {
		return errors.New("identity mismatch")
	}

	return nil
}

func (d *pqSpendDeserializer) MatchSpendIdentity(_ context.Context, id driver.Identity, ai, sig []byte) error {
	if len(sig) == 0 {
		return errors.New("spend signature required")
	}
	parts := bytes.Split(ai, []byte(":"))
	if len(parts) != 2 || !bytes.Equal(id, parts[0]) {
		return errors.New("identity mismatch")
	}
	if !bytes.Equal(sig, append([]byte("sig:"), parts[1]...)) {
		return errors.Errorf("revocation handle mismatch: sig=%s ai=%s", sig, ai)
	}

	return nil
}

func TestTransferAuditValidate_SpendAuditMatcherAndRecovery(t *testing.T) {
	ctx := t.Context()
	pp := &setup.PublicParams{QuantityPrecision: 64}
	owner := driver.Identity("nymEID-alice")
	tokID := &token.ID{TxId: "tx1", Index: 0}
	outOwner := driver.Identity("bob")

	buildCtx := func(des driver.Deserializer, senderAI, spendAI []byte, sigs []*driver.RequestSignature) *AuditContext {
		action := &actions.TransferAction{
			Inputs: []*actions.TransferActionInput{
				{
					ID:    tokID,
					Input: &actions.Output{Owner: owner, Type: "USD", Quantity: "0x0a"},
				},
			},
			Outputs: []*actions.Output{
				{Owner: outOwner, Type: "USD", Quantity: "0x0a"},
			},
		}
		tr := &driver.TokenRequest{
			Version: driver.ProtocolV1,
			Actions: []*driver.TypedAction{
				{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: []byte("raw-transfer")},
			},
			Signatures: sigs,
		}
		md := &driver.TokenRequestMetadata{
			Actions: []*driver.ActionMetadataEntry{
				{
					ActionID: 0,
					TransferMetadata: &driver.TransferMetadata{
						Inputs: []*driver.TransferInputMetadata{
							{
								TokenID:        tokID,
								Senders:        []*driver.AuditableIdentity{{Identity: owner, AuditInfo: senderAI}},
								SpendAuditInfo: spendAI,
							},
						},
						Outputs: []*driver.TransferOutputMetadata{
							{
								OutputAuditInfo: []byte("bob:rh-bob"),
								Receivers:       []*driver.AuditableIdentity{{Identity: outOwner, AuditInfo: []byte("bob:rh-bob")}},
							},
						},
					},
				},
			},
		}
		auditTokens := map[string]*token.Token{
			tokID.String(): {Owner: owner, Type: "USD", Quantity: "0x0a"},
		}

		return &AuditContext{
			PP:                   pp,
			Anchor:               "anchor-1",
			TokenRequest:         tr,
			TokenRequestMetadata: md,
			Deserializer:         des,
			TransferAction:       action,
			AuditTokens:          auditTokens,
			ActionIndex:          0,
		}
	}

	validate := TransferAuditValidate()

	newDes := func(validSig bool) *pqSpendDeserializer {
		m := &mock.Deserializer{}
		m.RecipientsReturns([]driver.Identity{outOwner}, nil)

		return &pqSpendDeserializer{Deserializer: m, validSig: validSig}
	}

	t.Run("accepts valid spend with matching sig.NymRH", func(t *testing.T) {
		ac := buildCtx(newDes(true), []byte("nymEID-alice:rh2"), nil, []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("sig:rh2")}},
		})
		require.NoError(t, validate(ctx, ac))
	})

	t.Run("rejects revocation bypass (sig.NymRH != auditInfo.NymRH)", func(t *testing.T) {
		ac := buildCtx(newDes(true), []byte("nymEID-alice:rh2"), nil, []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("sig:rh1-revoked")}},
		})
		require.ErrorContains(t, validate(ctx, ac), "revocation handle mismatch")
	})

	t.Run("rejects forged signature swap attack (Verifier.Verify fails)", func(t *testing.T) {
		ac := buildCtx(newDes(false), []byte("nymEID-alice:rh2"), nil, []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("sig:rh2")}},
		})
		require.ErrorContains(t, validate(ctx, ac), "failed verification")
	})

	t.Run("fails closed when spend signature is missing", func(t *testing.T) {
		ac := buildCtx(newDes(true), []byte("nymEID-alice:rh2"), nil, nil)
		require.ErrorContains(t, validate(ctx, ac), "spend signature required")
	})

	t.Run("rejects out-of-range ActionID in signatures", func(t *testing.T) {
		ac := buildCtx(newDes(true), []byte("nymEID-alice:rh2"), nil, []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 5, Signature: []byte("sig:rh2")}},
		})
		require.ErrorContains(t, validate(ctx, ac), "out-of-range action ID")
	})

	t.Run("accepts recovered UTXO with fresh SpendAuditInfo bound to sig.NymRH'", func(t *testing.T) {
		ac := buildCtx(newDes(true), []byte("nymEID-alice:rh1-revoked"), []byte("nymEID-alice:rh2-recovered"), []*driver.RequestSignature{
			{Action: &driver.ActionSignature{ActionID: 0, Signature: []byte("sig:rh2-recovered")}},
		})
		require.NoError(t, validate(ctx, ac))
	})
}
