/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package auditdb

import (
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// closableLocker is a locker that runs background work, such as the Postgres heartbeats. The embedded
// interface is never called.
type closableLocker struct {
	Locker
	closes int
	err    error
}

func (l *closableLocker) Close() error {
	l.closes++

	return l.err
}

func TestStoreServiceStopClosesTheLocker(t *testing.T) {
	l := &closableLocker{err: errors.New("close_err")}
	s := &StoreService{locker: l}

	require.ErrorContains(t, s.Stop(), "close_err")
	require.Equal(t, 1, l.closes)
}

func TestStoreServiceStopWithoutBackgroundWork(t *testing.T) {
	require.NoError(t, (&StoreService{locker: struct{ Locker }{}}).Stop())
	require.NoError(t, (&StoreService{}).Stop())
}

func TestAuditManagerStopStopsTheServicesItBuilt(t *testing.T) {
	m := &auditManager{}
	l1, l2 := &closableLocker{}, &closableLocker{}
	m.track(&StoreService{locker: l1})
	m.track(&StoreService{locker: l2})

	require.NoError(t, m.Stop())
	require.NoError(t, m.Stop())
	require.Equal(t, 1, l1.closes)
	require.Equal(t, 1, l2.closes)
}
