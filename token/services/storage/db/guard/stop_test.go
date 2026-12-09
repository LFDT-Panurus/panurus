/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard_test

import (
	"testing"

	driver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/guard"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

type stopCounter struct {
	stops int
	err   error
}

func (s *stopCounter) Stop() error {
	s.stops++

	return s.err
}

// The embedded interfaces are never called.
type stoppableTokenStore struct {
	driver.TokenStore
	*stopCounter
}

type stoppableIdentityStore struct {
	driver.IdentityStore
	*stopCounter
}

type stoppableOwnerStore struct {
	driver.TokenTransactionStore
	*stopCounter
}

type stopper interface{ Stop() error }

// TestWrappersForwardStop checks that the guard wrappers pass Stop on to the store they wrap, so that
// the notifier listener of a Postgres store can be ended through the wrapper the driver hands out.
func TestWrappersForwardStop(t *testing.T) {
	policy := guard.DefaultPolicy()
	for name, wrap := range map[string]func(c *stopCounter) any{
		"token":    func(c *stopCounter) any { return guard.WrapToken(stoppableTokenStore{stopCounter: c}, policy) },
		"identity": func(c *stopCounter) any { return guard.WrapIdentity(stoppableIdentityStore{stopCounter: c}, policy) },
		"owner": func(c *stopCounter) any {
			return guard.WrapOwnerTransaction(stoppableOwnerStore{stopCounter: c}, policy)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := &stopCounter{err: errors.New("stop_err")}

			s, ok := wrap(c).(stopper)
			require.True(t, ok, "the wrapper must expose Stop")
			require.ErrorContains(t, s.Stop(), "stop_err")
			require.Equal(t, 1, c.stops)
		})
	}
}

// TestWrappersStopWithoutBackgroundWork checks that Stop does nothing for a store that has none.
func TestWrappersStopWithoutBackgroundWork(t *testing.T) {
	s, ok := guard.WrapToken(&struct{ driver.TokenStore }{}, guard.DefaultPolicy()).(stopper)
	require.True(t, ok)
	require.NoError(t, s.Stop())
}
