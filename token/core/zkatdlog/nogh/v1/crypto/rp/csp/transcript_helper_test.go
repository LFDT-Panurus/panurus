/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	mathlib "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
)

// testRoot returns a fresh standalone root transcript, as a caller would give a range proof (or
// the inner CSP argument in a test that runs it directly). Every Prove and Verify call needs its
// own: a transcript advances as it is used.
func testRoot(c *mathlib.Curve) *fiatshamir.Transcript {
	tr, err := fiatshamir.NewSystemTranscript(c, []byte("csp-test-pp"), nil)
	if err != nil {
		panic(err)
	}

	return tr
}
