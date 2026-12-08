/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package pub is a public package of the fixture.
package pub

import "example.com/m/internal/in"

//go:generate counterfeiter -o mock/doer.go -fake-name Doer . Doer
//go:generate counterfeiter -o ../internal/mocks/doer.go -fake-name Doer . Doer
//go:generate counterfeiter -o doer_fake_test.go -fake-name Doer . Doer
//go:generate go run github.com/maxbrunsfeld/counterfeiter/v6 -o=fakes/doer.go . Doer

// Doer does.
type Doer interface{ Do() }

// A re-exports in.T on purpose.
type A = in.T

// Param names in.T in a parameter: a violation.
func Param(in.T) {}

// L is a public generic alias.
type L[X any] = []X

// AliasArg names in.T as a type argument of the public alias L: a violation.
func AliasArg() L[in.T] { return nil }

// ViaAlias names in.T through the public alias A: fine.
func ViaAlias() A { return A{} }

// Field has an exported field of an internal type: a violation.
type Field struct {
	X      in.T
	hidden in.T
}

// Method has an exported method that returns an internal type: a violation.
type Method struct{}

// Get returns an internal type.
func (Method) Get() *in.T { return nil }

func (Method) get() *in.T { return nil }

// Iface has a method that takes an internal generic type: a violation.
type Iface interface {
	Take(map[string][]in.G[int])
}

// Embeds embeds in.I, which makes I an exported field of an internal type: a violation.
type Embeds struct{ in.I }

// Var has an internal type: a violation.
var Var in.I

// Used is named by package user.
func Used() {}

// UsedByOtherTest is named only by a test of package user.
func UsedByOtherTest() {}

// OnlyOwnTest is named only by this package's own external test.
func OnlyOwnTest() {}

// Lonely is named by nobody.
const Lonely = 1

func use() { _ = Param; _ = hiddenUse }

var hiddenUse = Lonely
