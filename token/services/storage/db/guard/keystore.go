/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package guard

import (
	"reflect"

	driver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
)

// WrapKeyStore wraps a keystore with the guard policy.
func WrapKeyStore(s driver.KeyStore, p Policy) driver.KeyStore {
	if s == nil {
		return s
	}

	return &guardedKeyStore{KeyStore: s, policy: p}
}

type guardedKeyStore struct {
	driver.KeyStore
	policy Policy
}

// Put bounds the key identifier and directly measurable value types ([]byte,
// string, named byte-slice/string types such as json.RawMessage, and pointers
// to them) against MaxPayloadSize without forcing JSON marshaling on opaque
// backend-specific key values (and without double-marshaling secret keys that
// SQL KeystoreStore already bounds and scrubs on serialization).
func (g *guardedKeyStore) Put(id string, key any) error {
	if g.policy.MaxPayloadSize > 0 {
		size := len(id) + directKeyValueSize(key)
		if err := CheckPayload("Put", size, g.policy.MaxPayloadSize); err != nil {
			return err
		}
	}

	return g.KeyStore.Put(id, key)
}

func directKeyValueSize(key any) int {
	if key == nil {
		return 0
	}
	switch v := key.(type) {
	case []byte:
		return len(v)
	case string:
		return len(v)
	}
	rv := reflect.ValueOf(key)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return 0
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.String:
		return rv.Len()
	case reflect.Slice:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return rv.Len()
		}
	}

	return 0
}
