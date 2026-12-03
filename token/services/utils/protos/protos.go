/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This file provides utilities for converting between domain objects and protobuf messages.
// ToProtosSlice and FromProtosSlice handle batch conversions with nil handling.
package protos

import (
	"github.com/LFDT-Panurus/panurus/token/internal/util"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
)

// ProtoSource is a type that converts itself to a protobuf message.
type ProtoSource[T any] = util.ProtoSource[T]

// ProtoDestination is a type that loads itself from a protobuf message.
type ProtoDestination[T any] = util.ProtoDestination[T]

// ToProtosSlice converts each element of s to its protobuf form. Nil elements map to nil.
func ToProtosSlice[T any, S ProtoSource[T]](s []S) ([]*T, error) {
	return util.ToProtosSlice[T](s)
}

func ToProtosSliceFunc[T any, S any](s []S, convert func(S) (*T, error)) ([]*T, error) {
	if len(s) == 0 {
		return nil, nil
	}
	res := make([]*T, len(s))
	var err error
	for i, x := range s {
		if utils.IsNil(x) {
			res[i] = nil

			continue
		}

		res[i], err = convert(x)
		if err != nil {
			return nil, err
		}
	}

	return res, nil
}

// FromProtosSlice loads each element of s from the matching protobuf message in t.
// Nil messages reset the element to its zero value.
func FromProtosSlice[T any, S ProtoDestination[T]](t []*T, s []S) error {
	return util.FromProtosSlice(t, s)
}

func FromProtosSliceFunc[T any, S any](s []S, convert func(S) (*T, error)) ([]*T, error) {
	var err error
	res := make([]*T, len(s))
	for i, x := range s {
		res[i], err = convert(x)
		if err != nil {
			return nil, err
		}
	}

	return res, nil
}

func FromProtosSliceFunc2[T any, S any](s []S, convert func(S) (T, error)) ([]T, error) {
	if len(s) == 0 {
		return nil, nil
	}
	var err error
	res := make([]T, len(s))
	for i, x := range s {
		res[i], err = convert(x)
		if err != nil {
			return nil, err
		}
	}

	return res, nil
}
