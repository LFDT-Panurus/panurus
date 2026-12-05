/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package dbtest

import (
	"reflect"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// QueryTimeoutOf returns the query timeout a SQL store was built with. It reads the store's
// timeout field by reflection, so it needs no accessor on the store.
func QueryTimeoutOf(t *testing.T, store any) time.Duration {
	t.Helper()

	v := reflect.ValueOf(store)
	require.Equal(t, reflect.Pointer, v.Kind(), "store [%T] must be a pointer", store)
	for _, name := range []string{"timeout", "Timeout"} {
		f := v.Elem().FieldByName(name)
		if f.IsValid() {
			return time.Duration(f.Int())
		}
	}
	require.FailNow(t, "store has no query timeout field", "%T", store)

	return 0
}

// QueryTimeoutTest checks that the query timeout of the persistence behind d reaches every store
// the driver builds. d must be configured with queryTimeout want.
func QueryTimeoutTest(t *testing.T, d driver.Driver, want time.Duration) {
	t.Helper()

	// The audit store takes a "aud" table-name parameter of its own, so it needs no distinct
	// name here.
	params := []string{"n", "c", "ns"}
	// The token store comes first: the token lock schema references the tokens table.
	tokens, err := d.NewToken("", params...)
	require.NoError(t, err)
	tokenLock, err := d.NewTokenLock("", params...)
	require.NoError(t, err)
	wallet, err := d.NewWallet("", params...)
	require.NoError(t, err)
	identity, err := d.NewIdentity("", params...)
	require.NoError(t, err)
	keyStore, err := d.NewKeyStore("", params...)
	require.NoError(t, err)
	audit, err := d.NewAuditTransaction("", params...)
	require.NoError(t, err)
	owner, err := d.NewOwnerTransaction("", params...)
	require.NoError(t, err)
	endorser, err := d.NewEndorser("", params...)
	require.NoError(t, err)

	for name, store := range map[string]any{
		"TokenLock":        tokenLock,
		"Wallet":           wallet,
		"Identity":         identity,
		"KeyStore":         keyStore,
		"Token":            tokens,
		"AuditTransaction": audit,
		"OwnerTransaction": owner,
		"Endorser":         endorser,
	} {
		assert.Equal(t, want, QueryTimeoutOf(t, store), "query timeout of the %s store", name)
	}
}
