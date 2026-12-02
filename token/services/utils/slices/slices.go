/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This file provides generic slice utility functions.
// Includes functions for getting elements and creating slices of pointers.
package slices

import "github.com/LFDT-Panurus/panurus/token/internal/util"

func GetUnique[V any](v []V) V {
	return v[0]
}

func GetAny[V any](v []V) V {
	return v[0]
}

func GetFirst[V any](v []V) V {
	return v[0]
}

// GenericSliceOfPointers returns a slice of size pointers to zero values of T.
func GenericSliceOfPointers[T any](size int) []*T {
	return util.GenericSliceOfPointers[T](size)
}
