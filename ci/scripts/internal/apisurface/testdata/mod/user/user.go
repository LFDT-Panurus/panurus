/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package user uses pub.
package user

import "example.com/m/pub"

// Call calls pub.
func Call() {
	pub.Used()
	_ = pub.ViaAlias()
	var _ pub.Doer
	_ = pub.Var
	_ = pub.Field{}
	_ = pub.Method{}
	var _ pub.Iface
	_ = pub.Embeds{}
	pub.Param(pub.A{})
	_ = pub.AliasArg()
	var _ pub.L[int]
}
