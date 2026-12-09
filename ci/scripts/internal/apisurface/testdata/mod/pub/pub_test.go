/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package pub_test

// a directive in a test file whose output is public: reported
//go:generate counterfeiter -o testmock/doer.go -fake-name Doer example.com/m/pub.Doer

// a directive in a test file whose output is a test file: not reported
//go:generate counterfeiter -o doer_ext_fake_test.go -fake-name Doer example.com/m/pub.Doer

import (
	"testing"

	"example.com/m/pub"
)

// TestDecl is declared in a test file and so is not part of the surface.
func TestDecl(t *testing.T) { pub.OnlyOwnTest() }
