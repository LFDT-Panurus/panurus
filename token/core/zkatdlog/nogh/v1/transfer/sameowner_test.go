/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer_test

import (
	"testing"

	math "github.com/IBM/mathlib"
	token2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/sameowner"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/require"
)

func twoInputsTransferAction() *transfer.Action {
	a := baseValidTransferAction()
	a.Inputs = append(a.Inputs, &transfer.ActionInput{
		ID:    &token.ID{TxId: "txid2", Index: 1},
		Token: &token2.Token{Owner: []byte("owner1"), Data: math.Curves[math.BN254].GenG1},
	})

	return a
}

func TestAction_SameOwnerSignature_Validate(t *testing.T) {
	a := twoInputsTransferAction()
	a.SameOwnerSignature = true
	require.NoError(t, a.Validate())

	one := baseValidTransferAction()
	one.SameOwnerSignature = true
	require.ErrorIs(t, one.Validate(), transfer.ErrInvalidSameOwner)
	one.SameOwnerSignature = false
	require.NoError(t, one.Validate())
}

func TestAction_SameOwnerSignature_Serialization(t *testing.T) {
	for _, flag := range []bool{true, false} {
		a := twoInputsTransferAction()
		a.SameOwnerSignature = flag
		raw, err := a.Serialize()
		require.NoError(t, err)
		b := &transfer.Action{}
		require.NoError(t, b.Deserialize(raw, math.BN254))
		require.Equal(t, flag, b.SameOwnerSignature)
	}
	// Deserialize resets the flag of a reused action
	a := twoInputsTransferAction()
	raw, err := a.Serialize()
	require.NoError(t, err)
	b := &transfer.Action{SameOwnerSignature: true}
	require.NoError(t, b.Deserialize(raw, math.BN254))
	require.False(t, b.SameOwnerSignature)
}

// TestAction_SameOwnerSignature_Match checks that the metadata of a deserialized action must list
// owner signers exactly when the action carries the flag.
func TestAction_SameOwnerSignature_Match(t *testing.T) {
	for _, flag := range []bool{true, false} {
		a := twoInputsTransferAction()
		a.SameOwnerSignature = flag
		raw, err := a.Serialize()
		require.NoError(t, err)
		b := &transfer.Action{}
		require.NoError(t, b.Deserialize(raw, math.BN254))
		var action driver.TransferAction = b
		so, ok := action.(sameowner.SignedAction)
		require.True(t, ok)
		require.Equal(t, flag, so.IsSameOwnerSigned())

		meta := &driver.TransferMetadata{
			Inputs:  make([]*driver.TransferInputMetadata, b.NumInputs()),
			Outputs: make([]*driver.TransferOutputMetadata, b.NumOutputs()),
		}
		for _, signers := range [][]driver.AuditableIdentity{nil, {{Identity: driver.Identity("C")}}} {
			meta.OwnerSigners = signers
			err := meta.Match(action)
			if flag == (len(signers) != 0) {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "same-owner signature")
			}
		}
	}
}

func TestSameOwnerBinding(t *testing.T) {
	ids := []*token.ID{{TxId: "a", Index: 1}, {TxId: "b", Index: 2}}
	b1, err := transfer.SameOwnerBinding(ids)
	require.NoError(t, err)
	b2, err := transfer.SameOwnerBinding([]*token.ID{{TxId: "a", Index: 1}, {TxId: "b", Index: 2}})
	require.NoError(t, err)
	require.Equal(t, b1, b2)

	for _, other := range [][]*token.ID{
		{{TxId: "b", Index: 2}, {TxId: "a", Index: 1}},
		{{TxId: "a", Index: 1}, {TxId: "b", Index: 3}},
		{{TxId: "a", Index: 1}, {TxId: "c", Index: 2}},
		{{TxId: "a", Index: 1}},
		// no ambiguity between the fields of consecutive IDs
		{{TxId: "a", Index: 1}, {TxId: "", Index: 0}, {TxId: "b", Index: 2}},
	} {
		b, err := transfer.SameOwnerBinding(other)
		require.NoError(t, err)
		require.NotEqual(t, b1, b)
	}

	_, err = transfer.SameOwnerBinding([]*token.ID{{TxId: "a"}, nil})
	require.ErrorIs(t, err, transfer.ErrEmptyInputID)
}
