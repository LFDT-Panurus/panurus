/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package multiplexed

import (
	"context"
	"testing"

	driver4 "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/guard"
	"github.com/LFDT-Panurus/panurus/token/services/utils/types/transaction"
	"github.com/LFDT-Panurus/panurus/token/token"
	driver3 "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubConfig struct {
	driverType string
	values     map[string]any
}

func (c *stubConfig) IsSet(key string) bool {
	if key == "fsc.persistences.default" || key == "fsc.persistences.default.type" {
		return c.driverType != ""
	}
	_, ok := c.values[key]

	return ok
}

func (c *stubConfig) UnmarshalKey(key string, rawVal any) error {
	if key == "fsc.persistences.default.type" {
		switch dst := rawVal.(type) {
		case *driver3.PersistenceType:
			*dst = driver3.PersistenceType(c.driverType)
		case *string:
			*dst = c.driverType
		}

		return nil
	}
	if v, ok := c.values[key]; ok {
		if ip, ok := rawVal.(*int); ok {
			*ip = v.(int)
		}
	}

	return nil
}

type fakeKeyStore struct {
	driver4.KeyStore
	putCalls int
}

func (f *fakeKeyStore) Put(string, any) error {
	f.putCalls++

	return nil
}

type fakeTokenLockStore struct {
	driver4.TokenLockStore
	lockCalls int
}

func (f *fakeTokenLockStore) Lock(context.Context, *token.ID, transaction.ID, string) error {
	f.lockCalls++

	return nil
}

type fakeDriver struct {
	driver4.Driver
	id string
	ks *fakeKeyStore
	tl *fakeTokenLockStore
}

func (f *fakeDriver) NewKeyStore(driver2.PersistenceName, ...string) (driver4.KeyStore, error) {
	return f.ks, nil
}

func (f *fakeDriver) NewTokenLock(driver2.PersistenceName, ...string) (driver4.TokenLockStore, error) {
	return f.tl, nil
}

func TestNewDriverIgnoresNilAndOverridesDuplicate(t *testing.T) {
	first := &fakeDriver{id: "first", ks: &fakeKeyStore{}}
	second := &fakeDriver{id: "second", ks: &fakeKeyStore{}}

	cfg := &stubConfig{driverType: "sql"}
	d := NewDriver(cfg,
		driver4.NamedDriver{Name: "nil-only", Driver: nil},
		driver4.NamedDriver{Name: "sql", Driver: first},
		driver4.NamedDriver{Name: "sql", Driver: nil},
		driver4.NamedDriver{Name: "sql", Driver: second},
	)

	// Nil-only registration must be ignored.
	_, ok := d.drivers["nil-only"]
	assert.False(t, ok)

	// Duplicate registration overrides previous non-nil driver (and nil does not overwrite it).
	dr, err := d.getDriver("default")
	require.NoError(t, err)
	assert.Equal(t, second, dr)

	// Defensive nil check in getDriver even if drivers map is mutated directly.
	d.drivers["sql"] = nil
	_, err = d.getDriver("default")
	require.Error(t, err)
}

func TestNewKeyStoreIsGuarded(t *testing.T) {
	ks := &fakeKeyStore{}
	fd := &fakeDriver{ks: ks}
	cfg := &stubConfig{
		driverType: "sql",
		values: map[string]any{
			guard.ConfigKeyMaxPayloadSize: 10,
		},
	}

	d := NewDriver(cfg, driver4.NamedDriver{Name: "sql", Driver: fd})
	wrapped, err := d.NewKeyStore("default")
	require.NoError(t, err)

	// Oversized payload is rejected by guard.WrapKeyStore before reaching ks.
	err = wrapped.Put("key", "0123456789abcdef")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum")
	assert.Zero(t, ks.putCalls)

	// Within limit reaches underlying ks.
	require.NoError(t, wrapped.Put("k", "ab"))
	assert.Equal(t, 1, ks.putCalls)
}

func TestNewTokenLockIsGuarded(t *testing.T) {
	tl := &fakeTokenLockStore{}
	fd := &fakeDriver{tl: tl}
	cfg := &stubConfig{
		driverType: "sql",
		values: map[string]any{
			guard.ConfigKeyMaxPayloadSize: 10,
		},
	}

	d := NewDriver(cfg, driver4.NamedDriver{Name: "sql", Driver: fd})
	wrapped, err := d.NewTokenLock("default")
	require.NoError(t, err)

	err = wrapped.Lock(t.Context(), &token.ID{TxId: "0123456789abcdef"}, "tx", "w")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum")
	assert.Zero(t, tl.lockCalls)

	require.NoError(t, wrapped.Lock(t.Context(), &token.ID{TxId: "t1"}, "c1", "w1"))
	assert.Equal(t, 1, tl.lockCalls)
}
