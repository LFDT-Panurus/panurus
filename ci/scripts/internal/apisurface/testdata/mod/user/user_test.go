/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package user

import (
	"testing"

	"example.com/m/pub"
)

func TestUse(t *testing.T) { pub.UsedByOtherTest() }
