/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

// ignoreErrorWithOneArg calls fn(t) and discards the returned error.
func ignoreErrorWithOneArg[T any](fn func(t T) error, t T) {
	_ = fn(t)
}
