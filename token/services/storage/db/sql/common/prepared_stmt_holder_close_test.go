/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreparedStmtHolderGetOrPrepareAfterClose(t *testing.T) {
	h := newPreparedStmtHolder[string]()
	require.NoError(t, h.Close())

	stmt, err := h.getOrPrepare(context.Background(), nil, "k1", "SELECT 1")
	require.Nil(t, stmt)
	require.Error(t, err)
	require.Contains(t, err.Error(), "closed")
	require.Equal(t, 0, h.Count())

	// Execute after Close must fail closed without falling back to db.QueryContext (db is nil).
	rows, err := h.Execute(context.Background(), nil, "k1", func() (string, []any, error) {
		return "SELECT 1", nil, nil
	})
	if rows != nil {
		require.NoError(t, rows.Err())
		_ = rows.Close()
	}
	require.Nil(t, rows)
	require.ErrorIs(t, err, errPreparedStmtHolderClosed)
}
