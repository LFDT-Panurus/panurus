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

type resolution struct {
	eID string
	err error
}

func resolver(rs ...resolution) (int, func(int) (string, error)) {
	return len(rs), func(i int) (string, error) { return rs[i].eID, rs[i].err }
}

func TestCheckSingleSenderEID(t *testing.T) {
	ctx := t.Context()

	t.Run("accepts same EID and skips empty or unresolvable inputs", func(t *testing.T) {
		n, resolve := resolver(
			resolution{},
			resolution{err: errors.Wrap(driver.ErrUnresolvableIdentity, "legacy")},
			resolution{eID: "alice"},
			resolution{eID: "alice"},
		)
		require.NoError(t, driver.CheckSingleSenderEID(ctx, n, resolve))
	})

	t.Run("rejects distinct EIDs without leaking them", func(t *testing.T) {
		n, resolve := resolver(resolution{eID: "alice"}, resolution{eID: "bob"})
		err := driver.CheckSingleSenderEID(ctx, n, resolve)
		require.ErrorIs(t, err, driver.ErrMultipleSenderEIDs)
		assert.NotContains(t, err.Error(), "alice")
		assert.NotContains(t, err.Error(), "bob")
	})

	t.Run("propagates other errors", func(t *testing.T) {
		n, resolve := resolver(resolution{eID: "alice"}, resolution{err: errors.New("storage down")})
		err := driver.CheckSingleSenderEID(ctx, n, resolve)
		require.ErrorContains(t, err, "storage down")
		assert.NotErrorIs(t, err, driver.ErrMultipleSenderEIDs)
	})

	t.Run("fails on canceled context even when resolution succeeded", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		n, resolve := resolver(resolution{eID: "alice"})
		require.ErrorIs(t, driver.CheckSingleSenderEID(canceledCtx, n, resolve), context.Canceled)
	})

	t.Run("fails on canceled context when resolution returned ErrUnresolvableIdentity", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		n, resolve := resolver(resolution{err: errors.Join(driver.ErrUnresolvableIdentity, context.Canceled)})
		require.ErrorIs(t, driver.CheckSingleSenderEID(canceledCtx, n, resolve), context.Canceled)
	})
}
