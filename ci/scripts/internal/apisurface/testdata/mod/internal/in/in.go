/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package in is an internal package of the fixture.
package in

// T is an internal type.
type T struct{}

// I is an internal interface.
type I interface{ Do() }

// G is an internal generic type.
type G[X any] struct{ V X }
