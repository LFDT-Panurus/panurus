/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This file provides generic utility functions.
// IsNil checks if a value is nil using reflection for pointer-like types.

package utils

import "github.com/LFDT-Panurus/panurus/token/internal/util"

// IsNil returns true for nil values and interfaces containing typed nil values.
func IsNil(value any) bool {
	return util.IsNil(value)
}
