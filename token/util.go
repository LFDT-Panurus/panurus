/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import "reflect"

// isNil returns true for nil values and interfaces containing typed nil values.
// It copies token/services/utils.IsNil, which the token API cannot import; keep them in sync.
func isNil(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}

// ignoreErrorWithOneArg calls fn(t) and discards the returned error.
func ignoreErrorWithOneArg[T any](fn func(t T) error, t T) {
	_ = fn(t)
}
