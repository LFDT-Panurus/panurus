/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	mathlib "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
)

// Transcript is a Fiat-Shamir transcript. Its hash function is chosen by Suite.
type Transcript struct {
	// Suite is the hash suite. A nil Suite means hashsuite.Default() (SHA2-256).
	Suite   hashsuite.Suite
	fsState []byte
	// scratch is a reused input buffer for Absorb's fsState||hashBytes
	// concatenation. Without it, every Absorb call would append into a
	// freshly grown slice (fsState's capacity never exceeds its length),
	// forcing a heap allocation per call across the many Absorb calls per
	// CSP/range-proof round.
	scratch []byte
	Curve   *mathlib.Curve
}

// NewTranscript returns a transcript over curve using suite.
// A nil suite selects hashsuite.Default().
func NewTranscript(curve *mathlib.Curve, suite hashsuite.Suite) *Transcript {
	return &Transcript{Curve: curve, Suite: suite}
}

func (tr *Transcript) suite() hashsuite.Suite { //nolint:ireturn // factory for the hash suite abstraction
	if tr.Suite == nil {
		return hashsuite.Default()
	}

	return tr.Suite
}

func (tr *Transcript) sum(data []byte) []byte {
	h := tr.suite().New()
	_, _ = h.Write(data)

	return h.Sum(nil)
}

// InitHasher initializes the Fiat-Shamir transcript with proper domain separation.
// The domain separator should be a protocol-specific label to prevent cross-protocol attacks.
func (tr *Transcript) InitHasher() {
	tr.InitHasherWithDomain("CSP-RangeProof-v1")
}

// InitHasherWithDomain initializes the transcript with a custom domain separator.
// This provides domain separation between different proof types and protocol versions.
func (tr *Transcript) InitHasherWithDomain(domainSeparator string) {
	tr.fsState = tr.sum([]byte(domainSeparator))
}

// Absorb the message from transcript
func (tr *Transcript) Absorb(hashBytes []byte) {
	need := len(tr.fsState) + len(hashBytes)
	if cap(tr.scratch) < need {
		tr.scratch = make([]byte, need)
	}
	buf := tr.scratch[:need]
	copy(buf, tr.fsState)
	copy(buf[len(tr.fsState):], hashBytes)

	newHash := tr.sum(buf)
	// fsState is replaced with a fresh array (not a view into scratch) so a
	// slice previously returned by State() is never mutated by later Absorb calls.
	tr.fsState = newHash
}

func (tr *Transcript) State() []byte {
	return tr.fsState
}

// SetState restores a previously saved transcript state (see State), or seeds the
// transcript with a caller-chosen header of any length (e.g. the CSP range proof's
// WithTranscriptHeader). Both uses are safe: fsState is only ever fed into Absorb's
// H(fsState||msg), which accepts any-length input.
func (tr *Transcript) SetState(state []byte) {
	tr.fsState = state
}

// Squeeze out a challenge
func (tr *Transcript) Squeeze() (*mathlib.Zr, error) {
	raw, err := asn1.MarshalStd(tr.fsState)
	if err != nil {
		return nil, err
	}
	x := tr.suite().HashToZr(tr.Curve, raw)
	tr.Absorb(x.Bytes())

	return x, nil
}
