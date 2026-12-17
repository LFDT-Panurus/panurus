/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExtractIssueInputs_NilEntry checks that a nil input metadata entry, which a decoded
// message can carry, yields an input without an ID instead of a panic.
func TestExtractIssueInputs_NilEntry(t *testing.T) {
	req := newTestRequestForInputEID(t, nil, nil)
	id := &token.ID{TxId: "tx", Index: 1}
	meta := &IssueMetadata{IssueMetadata: &driver.IssueMetadata{
		Inputs: []*driver.IssueInputMetadata{nil, {TokenID: id}},
	}}

	var inputs []*Input
	var err error
	require.NotPanics(t, func() { inputs, err = req.extractIssueInputs(0, &mock.IssueAction{}, meta, false) })
	require.NoError(t, err)
	require.Len(t, inputs, 2)
	assert.Nil(t, inputs[0].Id)
	assert.Equal(t, id, inputs[1].Id)
}
