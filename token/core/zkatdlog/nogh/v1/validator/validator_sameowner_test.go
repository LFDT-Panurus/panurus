/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package validator

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	zktoken "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// combinedDeserializer adds GetCombinedOwnerVerifier to the driver.Deserializer mock.
type combinedDeserializer struct {
	*mock.Deserializer

	combined driver.Identity
	verifier driver.Verifier
	err      error

	calls  int
	owners []driver.Identity
	bind   []byte
}

func (d *combinedDeserializer) GetCombinedOwnerVerifier(_ context.Context, owners []driver.Identity, bind []byte) (driver.Identity, driver.Verifier, error) {
	d.calls++
	d.owners = owners
	d.bind = bind

	return d.combined, d.verifier, d.err
}

type sameOwnerCtx struct {
	pp     *setup.PublicParams
	des    *combinedDeserializer
	sigs   *mock.SignatureProvider
	action *transfer.Action
}

func newSameOwnerCtx() *sameOwnerCtx {
	des := &combinedDeserializer{
		Deserializer: &mock.Deserializer{},
		combined:     driver.Identity("combined"),
		verifier:     &mock.Verifier{},
	}
	sigs := &mock.SignatureProvider{}
	sigs.HasBeenSignedByReturns([]byte("sigma"), nil)

	return &sameOwnerCtx{
		pp:   &setup.PublicParams{ExtraData: map[string][]byte{setup.SameOwnerSignatureKey: []byte("true")}},
		des:  des,
		sigs: sigs,
		action: &transfer.Action{
			SameOwnerSignature: true,
			Inputs: []*transfer.ActionInput{
				{ID: &token.ID{TxId: "tx1", Index: 0}, Token: &zktoken.Token{Owner: []byte("o1")}},
				{ID: &token.ID{TxId: "tx2", Index: 3}, Token: &zktoken.Token{Owner: []byte("o2")}},
			},
		},
	}
}

func (c *sameOwnerCtx) ctx(des driver.Deserializer) *Context {
	return &Context{
		Logger:            logging.MustGetLogger(),
		PP:                c.pp,
		Deserializer:      des,
		SignatureProvider: c.sigs,
		TransferAction:    c.action,
	}
}

func TestTransferSignatureValidateSameOwner(t *testing.T) {
	issuer := driver.Identity("issuer")
	tests := []struct {
		name    string
		setup   func(c *sameOwnerCtx)
		plainDe bool
		wantErr error
		errMsg  string
		check   func(t *testing.T, c *sameOwnerCtx, ctx *Context)
	}{
		{
			name: "success",
			check: func(t *testing.T, c *sameOwnerCtx, ctx *Context) {
				t.Helper()
				require.Equal(t, 1, c.des.calls)
				require.Equal(t, 1, c.sigs.HasBeenSignedByCallCount())
				_, id, v := c.sigs.HasBeenSignedByArgsForCall(0)
				require.Equal(t, c.des.combined, id)
				require.Equal(t, c.des.verifier, v)
				require.Equal(t, []driver.Identity{[]byte("o1"), []byte("o2")}, c.des.owners)
				bind, err := transfer.SameOwnerBinding([]*token.ID{{TxId: "tx1", Index: 0}, {TxId: "tx2", Index: 3}})
				require.NoError(t, err)
				require.Equal(t, bind, c.des.bind)
				require.Equal(t, [][]byte{[]byte("sigma"), []byte("sigma")}, ctx.Signatures)
				require.Len(t, ctx.InputTokens, 2)
				require.Same(t, c.action.Inputs[0].Token, ctx.InputTokens[0])
				require.Same(t, c.action.Inputs[1].Token, ctx.InputTokens[1])
			},
		},
		{
			name:    "pp flag off",
			setup:   func(c *sameOwnerCtx) { c.pp.ExtraData = nil },
			wantErr: ErrSameOwnerNotEnabled,
		},
		{
			name:    "single input",
			setup:   func(c *sameOwnerCtx) { c.action.Inputs = c.action.Inputs[:1] },
			wantErr: transfer.ErrInvalidSameOwner,
		},
		{
			name:    "deserializer without combiner",
			plainDe: true,
			wantErr: ErrSameOwnerNotEnabled,
		},
		{
			name:   "nil input",
			setup:  func(c *sameOwnerCtx) { c.action.Inputs[1] = nil },
			errMsg: "nil input or nil token",
		},
		{
			name:   "nil token",
			setup:  func(c *sameOwnerCtx) { c.action.Inputs[0].Token = nil },
			errMsg: "nil input or nil token",
		},
		{
			name:    "nil input id",
			setup:   func(c *sameOwnerCtx) { c.action.Inputs[0].ID = nil },
			wantErr: transfer.ErrEmptyInputID,
		},
		{
			name:   "provider error",
			setup:  func(c *sameOwnerCtx) { c.des.err = errors.New("combine boom") },
			errMsg: "combine boom",
		},
		{
			name:   "signature error",
			setup:  func(c *sameOwnerCtx) { c.sigs.HasBeenSignedByReturns(nil, errors.New("sig boom")) },
			errMsg: "sig boom",
		},
		{
			name: "redeem with issuers requires issuer signature",
			setup: func(c *sameOwnerCtx) {
				c.pp.IssuerIDs = []driver.Identity{issuer}
				c.action.Outputs = []*zktoken.Token{{Owner: nil}}
			},
			wantErr: ErrMissingIssuer,
		},
		{
			name: "redeem with issuers and issuer signature",
			setup: func(c *sameOwnerCtx) {
				c.pp.IssuerIDs = []driver.Identity{issuer}
				c.action.Outputs = []*zktoken.Token{{Owner: nil}}
				c.action.Issuer = issuer
				c.des.GetIssuerVerifierReturns(&mock.Verifier{}, nil)
			},
			check: func(t *testing.T, c *sameOwnerCtx, ctx *Context) {
				t.Helper()
				require.Equal(t, 2, c.sigs.HasBeenSignedByCallCount())
				_, id, _ := c.sigs.HasBeenSignedByArgsForCall(1)
				require.Equal(t, issuer, id)
				require.Len(t, ctx.Signatures, 3)
			},
		},
		{
			name: "redeem with unauthorized issuer",
			setup: func(c *sameOwnerCtx) {
				c.pp.IssuerIDs = []driver.Identity{issuer}
				c.action.Outputs = []*zktoken.Token{{Owner: nil}}
				c.action.Issuer = driver.Identity("other")
			},
			wantErr: ErrIssuerNotAuthorized,
		},
		{
			name: "flag false keeps per-input path",
			setup: func(c *sameOwnerCtx) {
				c.action.SameOwnerSignature = false
				c.pp.ExtraData = nil
				c.des.GetOwnerVerifierReturns(&mock.Verifier{}, nil)
			},
			check: func(t *testing.T, c *sameOwnerCtx, ctx *Context) {
				t.Helper()
				require.Zero(t, c.des.calls)
				require.Equal(t, 2, c.sigs.HasBeenSignedByCallCount())
				require.Equal(t, 2, c.des.GetOwnerVerifierCallCount())
				require.Len(t, ctx.Signatures, 2)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newSameOwnerCtx()
			if tt.setup != nil {
				tt.setup(c)
			}
			var des driver.Deserializer = c.des
			if tt.plainDe {
				des = c.des.Deserializer
			}
			ctx := c.ctx(des)
			err := TransferSignatureValidate(context.Background(), ctx)
			switch {
			case tt.wantErr != nil:
				require.ErrorIs(t, err, tt.wantErr)
			case tt.errMsg != "":
				require.ErrorContains(t, err, tt.errMsg)
			default:
				require.NoError(t, err)
			}
			if tt.check != nil {
				tt.check(t, c, ctx)
			}
		})
	}
}

func TestTransferSignatureValidateSameOwnerNilSignatureProvider(t *testing.T) {
	c := newSameOwnerCtx()
	ctx := c.ctx(c.des)
	ctx.SignatureProvider = nil
	require.Error(t, TransferSignatureValidate(context.Background(), ctx))
}
