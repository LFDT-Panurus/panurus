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
	zktoken "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/driver"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/require"
)

type zkPQSpendDeserializer struct {
	*mock.Deserializer
	validSig         bool
	combinedID       driver.Identity
	validCombinedSig bool
}

func (d *zkPQSpendDeserializer) GetOwnerVerifier(_ context.Context, _ driver.Identity) (driver.Verifier, error) {
	v := &mock.Verifier{}
	if !d.validSig {
		v.VerifyReturns(errors.New("forged signature"))
	}

	return v, nil
}

func (d *zkPQSpendDeserializer) GetCombinedOwnerVerifier(_ context.Context, _ []driver.Identity, _ []byte) (driver.Identity, driver.Verifier, error) {
	v := &mock.Verifier{}
	if !d.validCombinedSig {
		v.VerifyReturns(errors.New("forged combined signature"))
	}

	return d.combinedID, v, nil
}

func (d *zkPQSpendDeserializer) MatchIdentity(_ context.Context, id driver.Identity, ai []byte) error {
	parts := bytes.Split(ai, []byte(":"))
	if len(parts) != 2 || !bytes.Equal(id, parts[0]) {
		return errors.New("identity mismatch")
	}

	return nil
}

func (d *zkPQSpendDeserializer) MatchSpendIdentity(_ context.Context, id driver.Identity, ai, sig []byte) error {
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

func TestZKValidateTransferInputs_SpendAuditMatcherAndRecovery(t *testing.T) {
	ctx := t.Context()
	owner := driver.Identity("nymEID-alice")
	tokID := &token2.ID{TxId: "tx1", Index: 0}
	auditTokens := map[string]*token2.Token{
		tokID.String(): {Owner: owner, Type: "USD", Quantity: "10"},
	}

	buildActionAndMeta := func(senderAI, spendAI []byte) (*transfer.Action, *driver.TransferMetadata) {
		action := &transfer.Action{
			Inputs: []*transfer.ActionInput{
				{ID: tokID, Token: &zktoken.Token{Owner: owner}},
			},
		}
		md := &driver.TransferMetadata{
			Inputs: []*driver.TransferInputMetadata{
				{
					TokenID:        tokID,
					Senders:        []*driver.AuditableIdentity{{Identity: owner, AuditInfo: senderAI}},
					SpendAuditInfo: spendAI,
				},
			},
		}

		return action, md
	}

	t.Run("accepts valid spend with matching sig.NymRH", func(t *testing.T) {
		des := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, validSig: true}
		action, md := buildActionAndMeta([]byte("nymEID-alice:rh2"), nil)
		require.NoError(t, validateTransferInputs(ctx, des, des, action, md, auditTokens, [][]byte{[]byte("sig:rh2")}, []byte("msg")))
	})

	t.Run("rejects revocation bypass", func(t *testing.T) {
		des := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, validSig: true}
		action, md := buildActionAndMeta([]byte("nymEID-alice:rh2"), nil)
		err := validateTransferInputs(ctx, des, des, action, md, auditTokens, [][]byte{[]byte("sig:rh1-revoked")}, []byte("msg"))
		require.ErrorContains(t, err, "revocation handle mismatch")
	})

	t.Run("rejects forged signature swap attack", func(t *testing.T) {
		des := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, validSig: false}
		action, md := buildActionAndMeta([]byte("nymEID-alice:rh2"), nil)
		err := validateTransferInputs(ctx, des, des, action, md, auditTokens, [][]byte{[]byte("sig:rh2")}, []byte("msg"))
		require.ErrorContains(t, err, "failed verification")
	})

	t.Run("fails closed when spend signature is missing", func(t *testing.T) {
		des := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, validSig: true}
		action, md := buildActionAndMeta([]byte("nymEID-alice:rh2"), nil)
		err := validateTransferInputs(ctx, des, des, action, md, auditTokens, nil, nil)
		require.ErrorContains(t, err, "spend signature required")
	})

	t.Run("rejects partial signatures", func(t *testing.T) {
		des := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, validSig: true}
		tokID2 := &token2.ID{TxId: "tx2", Index: 0}
		action := &transfer.Action{
			Inputs: []*transfer.ActionInput{
				{ID: tokID, Token: &zktoken.Token{Owner: owner}},
				{ID: tokID2, Token: &zktoken.Token{Owner: owner}},
			},
		}
		md := &driver.TransferMetadata{
			Inputs: []*driver.TransferInputMetadata{
				{TokenID: tokID, Senders: []*driver.AuditableIdentity{{Identity: owner, AuditInfo: []byte("nymEID-alice:rh2")}}},
				{TokenID: tokID2, Senders: []*driver.AuditableIdentity{{Identity: owner, AuditInfo: []byte("nymEID-alice:rh2")}}},
			},
		}
		err := validateTransferInputs(ctx, des, des, action, md, auditTokens, [][]byte{[]byte("sig:rh2")}, []byte("msg"))
		require.ErrorContains(t, err, "expected at least [2] input signatures, got [1]")
	})

	t.Run("accepts recovered UTXO with fresh SpendAuditInfo bound to sig.NymRH'", func(t *testing.T) {
		des := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, validSig: true}
		action, md := buildActionAndMeta([]byte("nymEID-alice:rh1-revoked"), []byte("nymEID-alice:rh2-recovered"))
		require.NoError(t, validateTransferInputs(ctx, des, des, action, md, auditTokens, [][]byte{[]byte("sig:rh2-recovered")}, []byte("msg")))
	})

	t.Run("rejects action input owner mismatch against stored auditToken owner", func(t *testing.T) {
		des := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, validSig: true}
		action, md := buildActionAndMeta([]byte("nymEID-alice:rh2"), nil)
		wrongStored := map[string]*token2.Token{
			tokID.String(): {Owner: driver.Identity("nymEID-victim"), Type: "USD", Quantity: "10"},
		}
		err := validateTransferInputs(ctx, des, des, action, md, wrongStored, [][]byte{[]byte("sig:rh2")}, []byte("msg"))
		require.ErrorContains(t, err, "does not match the stored token owner")
	})

	t.Run("SameOwnerSignature verifies combined verifier and MatchSpendIdentity", func(t *testing.T) {
		tokID2 := &token2.ID{TxId: "tx2", Index: 0}
		combined := driver.Identity("combined-alice")
		twoAuditTokens := map[string]*token2.Token{
			tokID.String():  {Owner: owner, Type: "USD", Quantity: "10"},
			tokID2.String(): {Owner: owner, Type: "USD", Quantity: "5"},
		}
		action := &transfer.Action{
			SameOwnerSignature: true,
			Inputs: []*transfer.ActionInput{
				{ID: tokID, Token: &zktoken.Token{Owner: owner}},
				{ID: tokID2, Token: &zktoken.Token{Owner: owner}},
			},
		}
		md := &driver.TransferMetadata{
			Inputs: []*driver.TransferInputMetadata{
				{TokenID: tokID, Senders: []*driver.AuditableIdentity{{Identity: owner, AuditInfo: []byte("nymEID-alice:rh2")}}},
				{TokenID: tokID2, Senders: []*driver.AuditableIdentity{{Identity: owner, AuditInfo: []byte("nymEID-alice:rh2")}}},
			},
			OwnerSigners: []driver.AuditableIdentity{
				{Identity: combined, AuditInfo: []byte("combined-alice:rh2")},
			},
		}

		desOK := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, combinedID: combined, validCombinedSig: true}
		require.NoError(t, validateTransferInputs(ctx, desOK, desOK, action, md, twoAuditTokens, [][]byte{[]byte("sig:rh2")}, []byte("msg")))

		// Revocation bypass on combined signature is rejected.
		err := validateTransferInputs(ctx, desOK, desOK, action, md, twoAuditTokens, [][]byte{[]byte("sig:rh1-revoked")}, []byte("msg"))
		require.ErrorContains(t, err, "revocation handle mismatch")

		// Forged combined signature is rejected.
		desBad := &zkPQSpendDeserializer{Deserializer: &mock.Deserializer{}, combinedID: combined, validCombinedSig: false}
		err = validateTransferInputs(ctx, desBad, desBad, action, md, twoAuditTokens, [][]byte{[]byte("sig:rh2")}, []byte("msg"))
		require.ErrorContains(t, err, "same-owner spend signature failed verification")

		// Unsigned same-owner request with forged OwnerSigners[0].Identity is rejected.
		forgedMD := &driver.TransferMetadata{
			Inputs:       md.Inputs,
			OwnerSigners: []driver.AuditableIdentity{{Identity: driver.Identity("forged-x509"), AuditInfo: []byte("forged-x509:rh2")}},
		}
		err = validateTransferInputs(ctx, desOK, desOK, action, forgedMD, twoAuditTokens, nil, nil)
		require.ErrorContains(t, err, "does not match derived combined owner")

		// Signed request with nil deserializer fails closed instead of skipping verification.
		err = validateTransferInputs(ctx, desOK, nil, action, md, twoAuditTokens, [][]byte{[]byte("sig:rh2")}, []byte("msg"))
		require.ErrorContains(t, err, "deserializer is nil")
	})
}
