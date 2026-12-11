/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1_test

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/core"
	encoding "github.com/LFDT-Panurus/panurus/token/core/common/encoding/pp"
	fabactions "github.com/LFDT-Panurus/panurus/token/core/fabtoken/protos-go/v1/actions"
	fabpp "github.com/LFDT-Panurus/panurus/token/core/fabtoken/protos-go/v1/pp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	ppproto "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubTypedPPM struct {
	pp *setup.PublicParams
}

func (f *stubTypedPPM) PublicParameters() driver.PublicParameters    { return f.pp }
func (f *stubTypedPPM) PublicParams() *setup.PublicParams            { return f.pp }
func (f *stubTypedPPM) NewCertifierKeyPair() ([]byte, []byte, error) { return nil, nil, nil }
func (f *stubTypedPPM) PublicParamsHash() driver.PPHash              { return nil }

type stubTokenLoader struct {
	tokens []*token.Token
}

func (f *stubTokenLoader) GetTokens(_ context.Context, _ []*token.ID) ([]*token.Token, error) {
	return f.tokens, nil
}

func TestReviewRegressions_IssueService(t *testing.T) {
	ctx := context.Background()
	pp, err := setup.Setup(64)
	require.NoError(t, err)
	ppm := &mock.PublicParamsManager{}
	ppm.PublicParametersReturns(pp)
	des := &mock.Deserializer{}
	des.RecipientsCalls(func(raw driver.Identity) ([]driver.Identity, error) {
		return []driver.Identity{raw}, nil
	})
	is := v1.NewIssueService(ppm, nil, des)

	t.Run("mismatched values and owners lengths return error without panic", func(t *testing.T) {
		_, _, err := is.Issue(ctx, []byte("issuer"), "USD", []uint64{10, 20}, [][]byte{[]byte("owner1")}, nil)
		require.ErrorContains(t, err, "number of values [2] does not match number of owners [1]")
	})

	t.Run("individually empty issuer, tokenType, or values are rejected", func(t *testing.T) {
		_, _, err := is.Issue(ctx, nil, "USD", []uint64{10}, [][]byte{[]byte("o")}, nil)
		require.ErrorContains(t, err, "issuer identity should be defined")

		_, _, err = is.Issue(ctx, []byte("issuer"), "", []uint64{10}, [][]byte{[]byte("o")}, nil)
		require.ErrorContains(t, err, "token type should be defined")

		_, _, err = is.Issue(ctx, []byte("issuer"), "USD", []uint64{}, [][]byte{}, nil)
		require.ErrorContains(t, err, "values should be defined")
	})

	t.Run("VerifyIssue rejects spoofed receiver and nil receiver", func(t *testing.T) {
		omRaw, err := (&actions.OutputMetadata{Issuer: []byte("issuer")}).Serialize()
		require.NoError(t, err)
		ia := &actions.IssueAction{
			Issuer:  []byte("issuer"),
			Outputs: []*actions.Output{{Owner: []byte("mallory"), Type: "USD", Quantity: "0x1"}},
		}
		err = is.VerifyIssue(ctx, ia, []*driver.IssueOutputMetadata{{
			OutputMetadata: omRaw,
			Receivers:      []*driver.AuditableIdentity{{Identity: []byte("bob"), AuditInfo: []byte("bob-ai")}},
		}})
		require.ErrorContains(t, err, "does not match output owner recipient")

		err = is.VerifyIssue(ctx, ia, []*driver.IssueOutputMetadata{{
			OutputMetadata: omRaw,
			Receivers:      []*driver.AuditableIdentity{nil},
		}})
		require.ErrorContains(t, err, "nil receiver")
	})

	t.Run("DeserializeIssueAction respects configured Limits", func(t *testing.T) {
		limits := utils.DefaultResourceLimits()
		limits.MaxOutputs = 1
		isLimited := v1.NewIssueService(ppm, nil, des)
		isLimited.Limits = &limits

		ia := &actions.IssueAction{
			Issuer: []byte("issuer"),
			Outputs: []*actions.Output{
				{Owner: []byte("a"), Type: "USD", Quantity: "0x1"},
				{Owner: []byte("b"), Type: "USD", Quantity: "0x1"},
			},
		}
		raw, err := ia.Serialize()
		require.NoError(t, err)
		_, err = isLimited.DeserializeIssueAction(raw)
		require.ErrorIs(t, err, actions.ErrTooManyOutputs)
	})
}

func TestReviewRegressions_TransferService(t *testing.T) {
	ctx := context.Background()
	des := &mock.Deserializer{}
	des.GetAuditInfoReturns([]byte("ai"), nil)
	des.RecipientsCalls(func(raw driver.Identity) ([]driver.Identity, error) {
		return []driver.Identity{raw}, nil
	})
	loader := &stubTokenLoader{tokens: []*token.Token{{Owner: []byte("alice"), Type: "USD", Quantity: "0x64"}}}

	t.Run("open-policy redeem round-trip succeeds", func(t *testing.T) {
		ppOpen, err := setup.Setup(64)
		require.NoError(t, err)
		ts := v1.NewTransferService(logging.MustGetLogger("test"), &stubTypedPPM{pp: ppOpen}, nil, loader, des)

		act, meta, err := ts.Transfer(ctx, "anchor", nil, []*token.ID{{TxId: "tx1"}}, []*token.Token{{Owner: nil, Type: "USD", Quantity: "0x64"}}, nil)
		require.NoError(t, err)
		require.Nil(t, act.GetIssuer())
		require.NoError(t, ts.VerifyTransfer(ctx, act, meta.Outputs))
	})

	t.Run("redeem with nil opts and configured issuers does not panic", func(t *testing.T) {
		ppClosed, err := setup.Setup(64)
		require.NoError(t, err)
		ppClosed.AddIssuer([]byte("issuer1"))
		ts := v1.NewTransferService(logging.MustGetLogger("test"), &stubTypedPPM{pp: ppClosed}, nil, loader, des)

		act, meta, err := ts.Transfer(ctx, "anchor", nil, []*token.ID{{TxId: "tx1"}}, []*token.Token{{Owner: nil, Type: "USD", Quantity: "0x64"}}, nil)
		require.NoError(t, err)
		assert.Equal(t, driver.Identity("issuer1"), act.GetIssuer())
		require.NoError(t, ts.VerifyTransfer(ctx, act, meta.Outputs))
	})

	t.Run("VerifyTransfer rejects spoofed receiver and nil receiver", func(t *testing.T) {
		pp, err := setup.Setup(64)
		require.NoError(t, err)
		ts := v1.NewTransferService(logging.MustGetLogger("test"), &stubTypedPPM{pp: pp}, nil, loader, des)
		ta := &actions.TransferAction{
			Inputs:  []*actions.TransferActionInput{{ID: &token.ID{TxId: "tx1"}, Input: &actions.Output{Owner: []byte("alice"), Type: "USD", Quantity: "0x1"}}},
			Outputs: []*actions.Output{{Owner: []byte("mallory"), Type: "USD", Quantity: "0x1"}},
		}
		err = ts.VerifyTransfer(ctx, ta, []*driver.TransferOutputMetadata{{
			Receivers: []*driver.AuditableIdentity{{Identity: []byte("bob"), AuditInfo: []byte("bob-ai")}},
		}})
		require.ErrorContains(t, err, "does not match output owner recipient")

		err = ts.VerifyTransfer(ctx, ta, []*driver.TransferOutputMetadata{{
			Receivers: []*driver.AuditableIdentity{nil},
		}})
		require.ErrorContains(t, err, "nil receiver")
	})

	t.Run("DeserializeTransferAction respects configured Limits", func(t *testing.T) {
		pp, err := setup.Setup(64)
		require.NoError(t, err)
		limits := utils.DefaultResourceLimits()
		limits.MaxOutputs = 1
		ts := v1.NewTransferService(logging.MustGetLogger("test"), &stubTypedPPM{pp: pp}, nil, loader, des)
		ts.Limits = &limits

		ta := &actions.TransferAction{
			Outputs: []*actions.Output{
				{Owner: []byte("a"), Type: "USD", Quantity: "0x1"},
				{Owner: []byte("b"), Type: "USD", Quantity: "0x1"},
			},
		}
		raw, err := ta.Serialize()
		require.NoError(t, err)
		_, err = ts.DeserializeTransferAction(raw)
		require.ErrorIs(t, err, actions.ErrTooManyOutputs)
	})
}

func TestReviewRegressions_ActionsAndSetup(t *testing.T) {
	t.Run("TransferAction nil and negative index safety", func(t *testing.T) {
		rawTA, err := proto.Marshal(&fabactions.TransferAction{
			Version: actions.ProtocolV1,
			Inputs:  []*fabactions.TransferActionInput{{}},
			Outputs: []*fabactions.TransferActionOutput{{}},
		})
		require.NoError(t, err)
		ta := &actions.TransferAction{}
		require.NoError(t, ta.Deserialize(rawTA))

		assert.False(t, ta.IsRedeem())
		assert.False(t, ta.IsRedeemAt(-1))
		assert.False(t, ta.IsRedeemAt(0))
		assert.False(t, ta.IsRedeemAt(99))
		_, err = ta.SerializeOutputAt(-1)
		require.Error(t, err)
		serIn, err := ta.GetSerializedInputs()
		require.NoError(t, err)
		require.Len(t, serIn, 1)
		assert.Nil(t, serIn[0])

		taNilIn := &actions.TransferAction{Inputs: []*actions.TransferActionInput{nil}}
		assert.Equal(t, []*token.ID{nil}, taNilIn.GetInputs())
	})

	t.Run("IssueAction.Deserialize clears stale Issuer and Validate rejects empty owner", func(t *testing.T) {
		ia := &actions.IssueAction{Issuer: []byte("old-issuer")}
		raw, err := proto.Marshal(&fabactions.IssueAction{Version: actions.ProtocolV1})
		require.NoError(t, err)
		require.NoError(t, ia.Deserialize(raw))
		assert.Nil(t, ia.Issuer)

		ownerless := &actions.IssueAction{
			Issuer:  []byte("issuer"),
			Outputs: []*actions.Output{{Owner: nil, Type: "USD", Quantity: "0xa"}},
		}
		require.ErrorContains(t, ownerless.Validate(), "output owner is empty")
	})

	t.Run("PublicParams FromBytes rejects mismatched inner metadata, clears stale Auditor, and Validate rejects MaxToken == 0", func(t *testing.T) {
		badNameRaw, err := proto.Marshal(&fabpp.PublicParameters{
			TokenDriverName:    "bogus",
			TokenDriverVersion: 1,
			QuantityPrecision:  64,
			MaxToken:           100,
		})
		require.NoError(t, err)
		outerBadName, err := encoding.Marshal(&ppproto.PublicParameters{
			Identifier: string(core.DriverIdentifier(setup.FabTokenDriverName, setup.ProtocolV1)),
			Raw:        badNameRaw,
		})
		require.NoError(t, err)
		_, err = setup.NewPublicParamsFromBytes(outerBadName, setup.FabTokenDriverName, setup.ProtocolV1)
		require.ErrorContains(t, err, "invalid driver name")

		badVerRaw, err := proto.Marshal(&fabpp.PublicParameters{
			TokenDriverName:    string(setup.FabTokenDriverName),
			TokenDriverVersion: 99,
			QuantityPrecision:  64,
			MaxToken:           100,
		})
		require.NoError(t, err)
		outerBadVer, err := encoding.Marshal(&ppproto.PublicParameters{
			Identifier: string(core.DriverIdentifier(setup.FabTokenDriverName, setup.ProtocolV1)),
			Raw:        badVerRaw,
		})
		require.NoError(t, err)
		_, err = setup.NewPublicParamsFromBytes(outerBadVer, setup.FabTokenDriverName, setup.ProtocolV1)
		require.ErrorContains(t, err, "invalid driver version")

		// Stale Auditor cleared on reuse
		validNoAuditor, err := proto.Marshal(&fabpp.PublicParameters{
			TokenDriverName:    string(setup.FabTokenDriverName),
			TokenDriverVersion: uint32(setup.ProtocolV1),
			QuantityPrecision:  64,
			MaxToken:           100,
		})
		require.NoError(t, err)
		ppReused, err := setup.Setup(64)
		require.NoError(t, err)
		ppReused.AddAuditor([]byte("old-auditor"))
		require.NoError(t, ppReused.FromBytes(validNoAuditor))
		assert.Nil(t, ppReused.Auditor)

		// MaxToken == 0 rejected
		ppZero := &setup.PublicParams{DriverName: setup.FabTokenDriverName, QuantityPrecision: 64, MaxToken: 0}
		require.ErrorContains(t, ppZero.Validate(), "max token value must be greater than 0")
	})
}
