/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package v1

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// fakeCombiner adds CombineOwners to the driver.Deserializer mock.
type fakeCombiner struct {
	*mock.Deserializer

	result *driver.AuditableIdentity
	err    error

	calls  int
	owners []driver.Identity
	audits [][]byte
	bind   []byte
}

func (f *fakeCombiner) CombineOwners(_ context.Context, owners []driver.Identity, auditInfos [][]byte, bind []byte) (*driver.AuditableIdentity, error) {
	f.calls++
	f.owners = owners
	f.audits = auditInfos
	f.bind = bind

	return f.result, f.err
}

func TestAddSameOwnerSignature(t *testing.T) {
	enabledPP := func() *setup.PublicParams {
		return &setup.PublicParams{ExtraData: map[string][]byte{setup.SameOwnerSignatureKey: []byte("true")}}
	}
	optsOn := func() *driver.TransferOptions {
		return &driver.TransferOptions{Attributes: map[string]any{driver.SameOwnerSignatureAttribute: true}}
	}
	sender := func(a string) *driver.AuditableIdentity {
		return &driver.AuditableIdentity{Identity: driver.Identity("s-" + a), AuditInfo: []byte(a)}
	}
	validMeta := func() *driver.TransferMetadata {
		return &driver.TransferMetadata{Inputs: []*driver.TransferInputMetadata{
			{Senders: []*driver.AuditableIdentity{sender("a1")}},
			{Senders: []*driver.AuditableIdentity{sender("a2")}},
		}}
	}
	mutate := func(m *driver.TransferMetadata, f func(*driver.TransferMetadata)) *driver.TransferMetadata {
		f(m)

		return m
	}
	combined := &driver.AuditableIdentity{Identity: driver.Identity("combined"), AuditInfo: []byte("ca")}

	tests := []struct {
		name       string
		pp         func() *setup.PublicParams
		opts       func() *driver.TransferOptions
		tokens     []*token.Token
		meta       func() *driver.TransferMetadata
		ids        []*token2.ID
		plainDe    bool
		combineErr error
		wantErr    string
		wantSet    bool
		wantCalls  int
	}{
		{name: "success", wantSet: true, wantCalls: 1},
		{name: "nil opts", opts: func() *driver.TransferOptions { return nil }},
		{name: "no attribute", opts: func() *driver.TransferOptions { return &driver.TransferOptions{} }},
		{
			name: "nil attribute value",
			opts: func() *driver.TransferOptions {
				return &driver.TransferOptions{Attributes: map[string]any{driver.SameOwnerSignatureAttribute: nil}}
			},
		},
		{
			name: "false attribute value",
			opts: func() *driver.TransferOptions {
				return &driver.TransferOptions{Attributes: map[string]any{driver.SameOwnerSignatureAttribute: false}}
			},
		},
		{
			name: "non-bool attribute value",
			opts: func() *driver.TransferOptions {
				return &driver.TransferOptions{Attributes: map[string]any{driver.SameOwnerSignatureAttribute: "true"}}
			},
		},
		{name: "pp flag off", pp: func() *setup.PublicParams { return &setup.PublicParams{} }},
		{name: "single token", tokens: []*token.Token{{Owner: []byte("o1")}}},
		{name: "deserializer not a combiner", plainDe: true},
		{
			name: "metadata inputs mismatch",
			meta: func() *driver.TransferMetadata {
				return mutate(validMeta(), func(m *driver.TransferMetadata) { m.Inputs = m.Inputs[:1] })
			},
			wantErr: "expected [2] inputs metadata, got [1]",
		},
		{
			name: "nil input metadata",
			meta: func() *driver.TransferMetadata {
				return mutate(validMeta(), func(m *driver.TransferMetadata) { m.Inputs[1] = nil })
			},
			wantErr: "invalid metadata for input [1]",
		},
		{
			name: "no senders",
			meta: func() *driver.TransferMetadata {
				return mutate(validMeta(), func(m *driver.TransferMetadata) { m.Inputs[0].Senders = nil })
			},
			wantErr: "invalid metadata for input [0]",
		},
		{
			name: "two senders",
			meta: func() *driver.TransferMetadata {
				m := validMeta()
				m.Inputs[0].Senders = append(m.Inputs[0].Senders, sender("x"))

				return m
			},
			wantErr: "invalid metadata for input [0]",
		},
		{
			name: "nil sender",
			meta: func() *driver.TransferMetadata {
				m := validMeta()
				m.Inputs[0].Senders = []*driver.AuditableIdentity{nil}

				return m
			},
			wantErr: "invalid metadata for input [0]",
		},
		{
			name:    "nil id",
			ids:     []*token2.ID{{TxId: "tx1"}, nil},
			wantErr: transfer.ErrEmptyInputID.Error(),
		},
		{name: "combine error falls back", combineErr: errors.New("boom"), wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pp := enabledPP()
			if tt.pp != nil {
				pp = tt.pp()
			}
			opts := optsOn()
			if tt.opts != nil {
				opts = tt.opts()
			}
			tokens := tt.tokens
			if tokens == nil {
				tokens = []*token.Token{{Owner: []byte("o1")}, {Owner: []byte("o2")}}
			}
			meta := validMeta()
			if tt.meta != nil {
				meta = tt.meta()
			}
			ids := tt.ids
			if ids == nil {
				ids = []*token2.ID{{TxId: "tx1", Index: 0}, {TxId: "tx2", Index: 3}}
			}
			comb := &fakeCombiner{Deserializer: &mock.Deserializer{}, result: combined, err: tt.combineErr}
			s := &TransferService{Logger: logging.MustGetLogger(), IdentityDeserializer: comb}
			if tt.plainDe {
				s.IdentityDeserializer = comb.Deserializer
			}
			action := &transfer.Action{}
			before := *meta

			err := s.addSameOwnerSignature(t.Context(), pp, opts, action, ids, tokens, meta)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.False(t, action.SameOwnerSignature)
				require.Empty(t, meta.OwnerSigners)

				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantCalls, comb.calls)
			require.Equal(t, tt.wantSet, action.SameOwnerSignature)
			if !tt.wantSet {
				require.Equal(t, before.OwnerSigners, meta.OwnerSigners)
				require.Empty(t, meta.OwnerSigners)

				return
			}
			require.Equal(t, []driver.AuditableIdentity{*combined}, meta.OwnerSigners)
			require.Equal(t, []driver.Identity{[]byte("o1"), []byte("o2")}, comb.owners)
			require.Equal(t, [][]byte{[]byte("a1"), []byte("a2")}, comb.audits)
			bind, err := transfer.SameOwnerBinding(ids)
			require.NoError(t, err)
			require.Equal(t, bind, comb.bind)
		})
	}
}

// fakeCombinedVerifier adds GetCombinedOwnerVerifier to the driver.Deserializer mock.
type fakeCombinedVerifier struct {
	*mock.Deserializer

	combined driver.Identity
	err      error

	owners []driver.Identity
	bind   []byte
}

func (f *fakeCombinedVerifier) GetCombinedOwnerVerifier(_ context.Context, owners []driver.Identity, bind []byte) (driver.Identity, driver.Verifier, error) {
	f.owners = owners
	f.bind = bind

	return f.combined, &mock.Verifier{}, f.err
}

func TestTransferServiceOwnerSigners(t *testing.T) {
	newAction := func() *transfer.Action {
		return &transfer.Action{
			SameOwnerSignature: true,
			Inputs: []*transfer.ActionInput{
				{ID: &token2.ID{TxId: "tx1", Index: 0}, Token: &token.Token{Owner: []byte("o1")}},
				{ID: &token2.ID{TxId: "tx2", Index: 3}, Token: &token.Token{Owner: []byte("o2")}},
			},
		}
	}
	newService := func(err error) (*TransferService, *fakeCombinedVerifier) {
		des := &fakeCombinedVerifier{Deserializer: &mock.Deserializer{}, combined: driver.Identity("combined"), err: err}

		return &TransferService{Logger: logging.MustGetLogger(), IdentityDeserializer: des}, des
	}

	t.Run("same-owner action", func(t *testing.T) {
		s, des := newService(nil)
		action := newAction()
		signers, err := s.OwnerSigners(t.Context(), action)
		require.NoError(t, err)
		require.Equal(t, []driver.Identity{driver.Identity("combined")}, signers)
		// the statement is the one the validator combines
		owners, bind, err := action.SameOwnerStatement()
		require.NoError(t, err)
		require.Equal(t, owners, des.owners)
		require.Equal(t, bind, des.bind)
	})
	t.Run("per-input action", func(t *testing.T) {
		s, _ := newService(nil)
		action := newAction()
		action.SameOwnerSignature = false
		signers, err := s.OwnerSigners(t.Context(), action)
		require.NoError(t, err)
		require.Nil(t, signers)
	})
	t.Run("other action type", func(t *testing.T) {
		s, _ := newService(nil)
		_, err := s.OwnerSigners(t.Context(), &mock.TransferAction{})
		require.ErrorContains(t, err, "invalid transfer action type")
	})
	t.Run("deserializer without combination", func(t *testing.T) {
		s := &TransferService{Logger: logging.MustGetLogger(), IdentityDeserializer: &mock.Deserializer{}}
		_, err := s.OwnerSigners(t.Context(), newAction())
		require.ErrorContains(t, err, "does not support same-owner signatures")
	})
	t.Run("invalid input", func(t *testing.T) {
		s, _ := newService(nil)
		action := newAction()
		action.Inputs[1].Token = nil
		_, err := s.OwnerSigners(t.Context(), action)
		require.ErrorContains(t, err, "nil input or nil token")
	})
	t.Run("combination error", func(t *testing.T) {
		s, _ := newService(errors.New("boom"))
		_, err := s.OwnerSigners(t.Context(), newAction())
		require.ErrorContains(t, err, "boom")
	})
}
