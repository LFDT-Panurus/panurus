/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"testing"

	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// closeCounter stands for what a notifier holds, such as the Postgres LISTEN connection.
type closeCounter struct {
	closes int
	err    error
}

func (c *closeCounter) Close() error {
	c.closes++

	return c.err
}

// The embedded interfaces are never called.
type closableTokenNotifier struct {
	driver.TokenNotifier
	*closeCounter
}

type closableIdentityNotifier struct {
	idriver.IdentityConfigurationNotifier
	*closeCounter
}

type closableTransactionNotifier struct {
	driver.TransactionNotifier
	*closeCounter
}

func TestTokenStoreStopClosesTheNotifier(t *testing.T) {
	c := &closeCounter{err: errors.New("close_err")}
	s := &TokenStore{notifier: closableTokenNotifier{closeCounter: c}}

	require.ErrorContains(t, s.Stop(), "close_err")
	require.Equal(t, 1, c.closes)
}

func TestIdentityStoreStopClosesTheNotifier(t *testing.T) {
	c := &closeCounter{}
	s := &IdentityStore{notifier: closableIdentityNotifier{closeCounter: c}}

	require.NoError(t, s.Stop())
	require.Equal(t, 1, c.closes)
}

func TestTransactionStoreStopClosesTheNotifier(t *testing.T) {
	c := &closeCounter{}
	s := &TransactionStore{notifier: closableTransactionNotifier{closeCounter: c}}

	require.NoError(t, s.Stop())
	require.Equal(t, 1, c.closes)
}

func TestStoreStopWithoutNotifier(t *testing.T) {
	require.NoError(t, (&TokenStore{}).Stop())
	require.NoError(t, (&IdentityStore{}).Stop())
	require.NoError(t, (&TransactionStore{}).Stop())
}
