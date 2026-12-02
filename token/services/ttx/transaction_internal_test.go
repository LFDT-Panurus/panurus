/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This white-box (package ttx) file covers appendPayload, mergeTokenRequest, and
// mergeTransient, which are unexported.
package ttx

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRequestWithActions(actions ...*driver.TypedAction) *token.Request {
	r := token.NewRequest(nil, "anchor")
	r.Actions.Actions = actions

	return r
}

func typedAction(actionType request.ActionType, raw string) *driver.TypedAction {
	return &driver.TypedAction{Type: actionType, Raw: []byte(raw)}
}

func TestTransaction_MergeTokenRequest_FirstWrite(t *testing.T) {
	tx := &Transaction{Payload: &Payload{TokenRequest: newRequestWithActions()}}
	incoming := newRequestWithActions(typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A"))

	err := tx.mergeTokenRequest(incoming)

	require.NoError(t, err)
	assert.Same(t, incoming, tx.TokenRequest)
}

func TestTransaction_MergeTokenRequest_SupersetExtension(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	actionB := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "B")
	tx := &Transaction{Payload: &Payload{TokenRequest: newRequestWithActions(actionA)}}
	incoming := newRequestWithActions(actionA, actionB)

	err := tx.mergeTokenRequest(incoming)

	require.NoError(t, err)
	assert.Same(t, incoming, tx.TokenRequest)
	assert.Len(t, tx.TokenRequest.Actions.Actions, 2)
}

func TestTransaction_MergeTokenRequest_ViolationShorter(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	actionB := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "B")
	existing := newRequestWithActions(actionA, actionB)
	tx := &Transaction{Payload: &Payload{TokenRequest: existing}}
	incoming := newRequestWithActions(actionA)

	err := tx.mergeTokenRequest(incoming)

	require.Error(t, err)
	assert.Same(t, existing, tx.TokenRequest, "existing request must not be replaced on violation")
}

func TestTransaction_MergeTokenRequest_ViolationDivergentPrefix(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	actionX := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "X")
	actionB := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "B")
	existing := newRequestWithActions(actionA)
	tx := &Transaction{Payload: &Payload{TokenRequest: existing}}
	incoming := newRequestWithActions(actionX, actionB)

	err := tx.mergeTokenRequest(incoming)

	require.Error(t, err)
	assert.Same(t, existing, tx.TokenRequest, "existing request must not be replaced on violation")
}

func withTransferMeta(r *token.Request, id uint32, out string) *token.Request {
	r.Metadata = &driver.TokenRequestMetadata{Actions: []*driver.ActionMetadataEntry{{
		ActionID: id,
		TransferMetadata: &driver.TransferMetadata{
			Outputs: []*driver.TransferOutputMetadata{{OutputMetadata: []byte(out)}},
		},
	}}}

	return r
}

func TestTransaction_MergeTokenRequest_ViolationChangedMetadata(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	actionB := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "B")
	existing := withTransferMeta(newRequestWithActions(actionA), 0, "m")
	tx := &Transaction{Payload: &Payload{TokenRequest: existing}}
	incoming := withTransferMeta(newRequestWithActions(actionA, actionB), 0, "evil")

	err := tx.mergeTokenRequest(incoming)

	require.Error(t, err)
	assert.Same(t, existing, tx.TokenRequest)
}

func TestTransaction_MergeTokenRequest_ViolationDroppedMetadata(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	actionB := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "B")
	tx := &Transaction{Payload: &Payload{TokenRequest: withTransferMeta(newRequestWithActions(actionA), 0, "m")}}

	require.Error(t, tx.mergeTokenRequest(newRequestWithActions(actionA, actionB)))
}

func TestTransaction_MergeTokenRequest_SameMetadataAndNewActionMetadata(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	actionB := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "B")
	tx := &Transaction{Payload: &Payload{TokenRequest: withTransferMeta(newRequestWithActions(actionA), 0, "m")}}
	incoming := withTransferMeta(newRequestWithActions(actionA, actionB), 0, "m")
	incoming.Metadata.Actions = append(incoming.Metadata.Actions, &driver.ActionMetadataEntry{
		ActionID:         1,
		TransferMetadata: &driver.TransferMetadata{},
	})

	require.NoError(t, tx.mergeTokenRequest(incoming))
	assert.Same(t, incoming, tx.TokenRequest)
}

func TestTransaction_MergeTransient_NewKeys(t *testing.T) {
	tx := &Transaction{Payload: &Payload{Transient: network.TransientMap{"k": []byte("v1")}}}
	incoming := network.TransientMap{"k2": []byte("v3")}

	err := tx.mergeTransient(incoming)

	require.NoError(t, err)
	assert.Equal(t, []byte("v1"), tx.Transient["k"])
	assert.Equal(t, []byte("v3"), tx.Transient["k2"])
}

func TestTransaction_MergeTransient_IdenticalValueNoConflict(t *testing.T) {
	tx := &Transaction{Payload: &Payload{Transient: network.TransientMap{"k": []byte("v1")}}}
	incoming := network.TransientMap{"k": []byte("v1")}

	err := tx.mergeTransient(incoming)

	require.NoError(t, err)
	assert.Equal(t, []byte("v1"), tx.Transient["k"])
}

func TestTransaction_MergeTransient_ConflictingValueErrors(t *testing.T) {
	tx := &Transaction{Payload: &Payload{Transient: network.TransientMap{"k": []byte("v1")}}}
	incoming := network.TransientMap{"k": []byte("v2")}

	err := tx.mergeTransient(incoming)

	require.Error(t, err)
	assert.Equal(t, []byte("v1"), tx.Transient["k"], "existing value must not be overwritten on conflict")
}

func TestTransaction_MergeTransient_NilTarget(t *testing.T) {
	tx := &Transaction{Payload: &Payload{Transient: nil}}
	incoming := network.TransientMap{"k": []byte("v")}

	err := tx.mergeTransient(incoming)

	require.NoError(t, err)
	require.NotNil(t, tx.Transient)
	assert.Equal(t, []byte("v"), tx.Transient["k"])
}

func TestTransaction_AppendPayload_MergesBoth(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	actionB := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "B")
	tx := &Transaction{Payload: &Payload{
		TokenRequest: newRequestWithActions(actionA),
		Transient:    network.TransientMap{"k": []byte("v1")},
	}}
	payload := &Payload{
		TokenRequest: newRequestWithActions(actionA, actionB),
		Transient:    network.TransientMap{"k": []byte("v1"), "k2": []byte("v3")},
	}

	err := tx.appendPayload(payload)

	require.NoError(t, err)
	assert.Len(t, tx.TokenRequest.Actions.Actions, 2)
	assert.Equal(t, []byte("v1"), tx.Transient["k"])
	assert.Equal(t, []byte("v3"), tx.Transient["k2"])
}

func TestTransaction_AppendPayload_TransientConflictErrors(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	tx := &Transaction{Payload: &Payload{
		TokenRequest: newRequestWithActions(actionA),
		Transient:    network.TransientMap{"k": []byte("v1")},
	}}
	payload := &Payload{
		TokenRequest: newRequestWithActions(actionA),
		Transient:    network.TransientMap{"k": []byte("v2")},
	}

	err := tx.appendPayload(payload)

	require.Error(t, err)
}

func TestTransaction_MergeTokenRequest_ViolationMetadataTricks(t *testing.T) {
	actionA := typedAction(request.ActionType_ACTION_TYPE_TRANSFER, "A")
	newTx := func() *Transaction {
		r := newRequestWithActions(actionA)
		r.Metadata = &driver.TokenRequestMetadata{
			Application: map[string][]byte{"k": []byte("v")},
			Actions:     []*driver.ActionMetadataEntry{{ActionID: 0, IssueMetadata: &driver.IssueMetadata{}}},
		}

		return &Transaction{Payload: &Payload{TokenRequest: r}}
	}
	mk := func(app map[string][]byte, entries ...*driver.ActionMetadataEntry) *token.Request {
		r := newRequestWithActions(actionA)
		r.Metadata = &driver.TokenRequestMetadata{Application: app, Actions: entries}

		return r
	}
	issue := &driver.ActionMetadataEntry{ActionID: 0, IssueMetadata: &driver.IssueMetadata{}}
	app := map[string][]byte{"k": []byte("v")}

	t.Run("add application key", func(t *testing.T) {
		require.NoError(t, newTx().mergeTokenRequest(mk(map[string][]byte{"k": []byte("v"), "n": []byte("x")}, issue)))
	})
	t.Run("application changed", func(t *testing.T) {
		require.Error(t, newTx().mergeTokenRequest(mk(map[string][]byte{"k": []byte("evil")}, issue)))
	})
	t.Run("type swap", func(t *testing.T) {
		require.Error(t, newTx().mergeTokenRequest(mk(app, &driver.ActionMetadataEntry{ActionID: 0, TransferMetadata: &driver.TransferMetadata{}})))
	})
	t.Run("duplicate id", func(t *testing.T) {
		require.Error(t, newTx().mergeTokenRequest(mk(app, &driver.ActionMetadataEntry{ActionID: 0, IssueMetadata: &driver.IssueMetadata{}}, issue)))
	})
	t.Run("out of range id", func(t *testing.T) {
		require.Error(t, newTx().mergeTokenRequest(mk(app, issue, &driver.ActionMetadataEntry{ActionID: 7, IssueMetadata: &driver.IssueMetadata{}})))
	})
	t.Run("empty existing, out of range id", func(t *testing.T) {
		tx := &Transaction{Payload: &Payload{TokenRequest: newRequestWithActions()}}
		require.Error(t, tx.mergeTokenRequest(mk(app, &driver.ActionMetadataEntry{ActionID: 9, IssueMetadata: &driver.IssueMetadata{}})))
	})
}
