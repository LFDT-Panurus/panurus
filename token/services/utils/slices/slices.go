/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This file provides generic slice utility functions.
// Includes functions for getting elements and creating slices of pointers.
package slices

func GetUnique[V any](v []V) V {
	return v[0]
}

func GetAny[V any](v []V) V {
	return v[0]
}

func GetFirst[V any](v []V) V {
	return v[0]
}

// GenericSliceOfPointers is copied in token/driver/internal/util; keep the copies in sync.
func GenericSliceOfPointers[T any](size int) []*T {
	slice := make([]*T, size)
	for i := range slice {
		var zero T
		slice[i] = &zero
	}

	return slice
}
