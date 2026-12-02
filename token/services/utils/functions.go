/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This file provides generic utility functions including identity functions and nil checking.
// IdentityFunc returns a function that returns its input unchanged.
// IsNil checks if a value is nil using reflection for pointer-like types.

package utils

import "github.com/LFDT-Panurus/panurus/token/internal/util"

func IdentityFunc[T any]() func(T) T {
	return func(t T) T { return t }
}

// IsNil returns true for nil values and interfaces containing typed nil values.
func IsNil(value any) bool {
	return util.IsNil(value)
}
