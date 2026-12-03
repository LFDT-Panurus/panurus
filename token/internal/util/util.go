/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package util holds the small generic helpers shared by the token API and
// token/services. It lives under token so that every package below token can import
// it, and imports only the standard library so that the token API stays self-contained.
package util

import (
	"fmt"
	"reflect"
)

// ProtoSource is a type that converts itself to a protobuf message.
type ProtoSource[T any] interface {
	ToProtos() (*T, error)
}

// ProtoDestination is a type that loads itself from a protobuf message.
type ProtoDestination[T any] interface {
	FromProtos(*T) error
}

// IsNil returns true for nil values and interfaces containing typed nil values.
func IsNil(value any) bool {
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

// GenericSliceOfPointers returns a slice of size pointers to zero values of T.
func GenericSliceOfPointers[T any](size int) []*T {
	slice := make([]*T, size)
	for i := range slice {
		var zero T
		slice[i] = &zero
	}

	return slice
}

// ToProtosSlice converts each element of s to its protobuf form. Nil elements map to nil.
func ToProtosSlice[T any, S ProtoSource[T]](s []S) ([]*T, error) {
	if len(s) == 0 {
		return nil, nil
	}
	res := make([]*T, len(s))
	var err error
	for i, x := range s {
		if IsNil(x) {
			res[i] = nil

			continue
		}

		res[i], err = x.ToProtos()
		if err != nil {
			return nil, err
		}
	}

	return res, nil
}

// FromProtosSlice loads each element of s from the matching protobuf message in t.
// Nil messages reset the element to its zero value.
func FromProtosSlice[T any, S ProtoDestination[T]](t []*T, s []S) error {
	if len(t) != len(s) {
		return fmt.Errorf("mismatched slice lengths: expected [%d], got [%d]", len(s), len(t))
	}
	var err error
	for i, x := range s {
		if t[i] == nil {
			var a S
			s[i] = a

			continue
		}
		err = x.FromProtos(t[i])
		if err != nil {
			return err
		}
	}

	return nil
}
