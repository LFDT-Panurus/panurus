/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver_test

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSingleEIDChecker_Observe(t *testing.T) {
	ctx := t.Context()

	t.Run("accepts same EID and empty or unresolvable inputs", func(t *testing.T) {
		var checker driver.SingleEIDChecker
		_, _, err := checker.Observe(ctx, "", nil)
		require.NoError(t, err)
		_, _, err = checker.Observe(ctx, "", errors.Wrap(driver.ErrUnresolvableIdentity, "legacy"))
		require.NoError(t, err)
		_, _, err = checker.Observe(ctx, "alice", nil)
		require.NoError(t, err)
		_, _, err = checker.Observe(ctx, "alice", nil)
		require.NoError(t, err)
	})

	t.Run("rejects distinct EIDs with both IDs and sentinel error", func(t *testing.T) {
		var checker driver.SingleEIDChecker
		_, _, err := checker.Observe(ctx, "alice", nil)
		require.NoError(t, err)

		first, second, err := checker.Observe(ctx, "bob", nil)
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.Equal(t, "alice", first)
		assert.Equal(t, "bob", second)
	})

	t.Run("fails on canceled context even when resolution succeeded", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()

		var checker driver.SingleEIDChecker
		_, _, err := checker.Observe(canceledCtx, "alice", nil)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("propagates error on canceled context when resolution returned ErrUnresolvableIdentity", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()

		var checker driver.SingleEIDChecker
		_, _, err := checker.Observe(canceledCtx, "", errors.Join(driver.ErrUnresolvableIdentity, context.Canceled))
		require.ErrorIs(t, err, context.Canceled)
	})
}
