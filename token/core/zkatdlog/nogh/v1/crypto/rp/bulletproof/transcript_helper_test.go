/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package bulletproof_test

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
)

// newTestRoot returns a fresh standalone root transcript, as a caller would give a range proof.
// Every Prove and Verify call needs its own.
func newTestRoot(c *math.Curve) *fiatshamir.Transcript {
	tr, err := fiatshamir.NewSystemTranscript(c, []byte("bulletproof-test-pp"), nil)
	if err != nil {
		panic(err)
	}

	return tr
}
