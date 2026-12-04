/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fiatshamir

import (
	"bytes"
	"encoding/binary"
	"math"

	mathlib "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/hashsuite"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// SystemDomain is the domain separator that seeds every root transcript created
// by NewSystemTranscript.
const SystemDomain = "panurus-fs-v1"

// labelPP is the label under which NewSystemTranscript absorbs the public-parameters hash.
const labelPP = "pp"

var (
	// ErrNilCurve is returned by NewSystemTranscript when no curve is given.
	ErrNilCurve = errors.New("fiatshamir: nil curve")
	// ErrEmptyPPHash is returned by NewSystemTranscript when the public-parameters hash is empty.
	ErrEmptyPPHash = errors.New("fiatshamir: empty public parameters hash")
	// ErrMissingTranscript is returned by a prover or verifier that was not given the
	// transcript its caller must provide. Protocols never fall back to seeding their own.
	ErrMissingTranscript = errors.New("missing Fiat-Shamir transcript")
	// ErrUnseededTranscript is returned by Squeeze on a transcript not created by
	// NewSystemTranscript (or cloned from one), such as the zero value.
	ErrUnseededTranscript = errors.New("fiatshamir: transcript not seeded by NewSystemTranscript")
)

// Transcript is a Fiat–Shamir transcript: a running hash state that
// absorbs prover messages and squeezes challenges in Curve's scalar field.
// Its hash suite is fixed by NewSystemTranscript.
// Create it with NewSystemTranscript: the zero value is not seeded, and its
// Squeeze fails with ErrUnseededTranscript.
type Transcript struct {
	fsState []byte
	// scratch is a reused input buffer for Absorb's fsState||hashBytes
	// concatenation. Without it, every Absorb call would append into a
	// freshly grown slice (fsState's capacity never exceeds its length),
	// forcing a heap allocation per call across the many Absorb calls per
	// CSP/range-proof round.
	scratch []byte
	// seeded is set by NewSystemTranscript and copied by Clone. Squeeze refuses
	// to draw a challenge without it.
	seeded bool
	// suite is the hash suite. Nil selects hashsuite.SHA2_256().
	suite hashsuite.Suite
	Curve *mathlib.Curve
}

// NewSystemTranscript returns a root transcript. It is seeded with the fixed
// SystemDomain and then absorbs ppHash, the hash of the components of the public
// parameters that the proofs use, under the label "pp". Every hash of the
// transcript, and of its clones, uses suite. A nil suite selects hashsuite.SHA2_256().
//
// It is the only constructor that seeds a transcript, and only the code that
// invokes a NIZK calls it, never the NIZK itself:
//   - a standalone NIZK is given a root created directly with NewSystemTranscript;
//   - an aggregator, a protocol whose proof bundles several NIZKs (such as a
//     transfer: TypeAndSum plus one range proof per output), gives each NIZK it
//     invokes its own fresh root: NewSystemTranscript followed by the
//     aggregator's own context (its label and statement). The NIZKs are
//     siblings: none continues another's transcript, so they can run in parallel.
//
// The NIZK then absorbs its own label and statement into the root it was given,
// and every sub-protocol it invokes (e.g. the inner-product argument of a range
// proof) continues that same transcript and never creates or seeds one itself.
// The same NIZK code therefore works standalone or inside any aggregator.
//
// Because the root binds ppHash, a protocol may leave out the parts of its
// statement that come from the public parameters (e.g. generators). By
// convention it must then name the omitted parts in a comment where it absorbs
// its statement.
func NewSystemTranscript(c *mathlib.Curve, ppHash []byte, suite hashsuite.Suite) (*Transcript, error) {
	if c == nil {
		return nil, ErrNilCurve
	}
	if len(ppHash) == 0 {
		return nil, ErrEmptyPPHash
	}
	tr := &Transcript{Curve: c, seeded: true, suite: suite}
	tr.fsState = tr.sum([]byte(SystemDomain))
	tr.AbsorbLabeled(labelPP, ppHash)

	return tr, nil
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

	// fsState is replaced with a fresh array (not a view into scratch) so a
	// slice previously returned by State() is never mutated by later Absorb calls.
	tr.fsState = tr.sum(buf)
}

func (tr *Transcript) sum(data []byte) []byte {
	h := hashsuite.OrDefault(tr.suite).New()
	_, _ = h.Write(data)

	return h.Sum(nil)
}

// AbsorbLabeled absorbs label and parts as a single message:
//
//	be32(len(label)) || label || be32(len(parts)) || be32(len(p0)) || p0 || ...
//
// where be32 is a 4-byte big-endian length. Because every field is length
// prefixed, different (label, parts) never encode to the same message. Use it
// for domain labels, statements and any message made of several variable-length
// fields; plain Absorb is enough for per-round messages at fixed positions.
// Labels should be non-empty and versioned (e.g. "TypeAndSum-v1").
//
// It panics if label, the number of parts or any part is longer than 2^32-1,
// which no proof can reach.
func (tr *Transcript) AbsorbLabeled(label string, parts ...[]byte) {
	tr.Absorb(encodeLabeled(label, parts))
}

// Uint32 returns the 4-byte big-endian encoding of v, the fixed-size encoding for small
// integers (indices, counts, proof types) passed as parts to AbsorbLabeled.
func Uint32(v uint32) []byte {
	return binary.BigEndian.AppendUint32(nil, v)
}

// Uint64 returns the 8-byte big-endian encoding of v (e.g. a bit length held in a uint64),
// for use as a part passed to AbsorbLabeled.
func Uint64(v uint64) []byte {
	return binary.BigEndian.AppendUint64(nil, v)
}

// G1Bytes returns the serialization of each point, in order, ready to be passed as the parts
// of AbsorbLabeled (which frames their count and lengths). The points must be non-nil: callers
// absorbing attacker-supplied points check them first.
func G1Bytes(points ...*mathlib.G1) [][]byte {
	out := make([][]byte, len(points))
	for i, p := range points {
		out[i] = p.Bytes()
	}

	return out
}

func encodeLabeled(label string, parts [][]byte) []byte {
	n := 4 + len(label) + 4
	for _, p := range parts {
		n += 4 + len(p)
	}
	buf := make([]byte, 0, n)
	buf = appendLen(buf, len(label))
	buf = append(buf, label...)
	buf = appendLen(buf, len(parts))
	for _, p := range parts {
		buf = appendLen(buf, len(p))
		buf = append(buf, p...)
	}

	return buf
}

func appendLen(dst []byte, n int) []byte {
	if int64(n) > math.MaxUint32 {
		panic("fiatshamir: message field longer than 2^32-1 bytes")
	}

	return binary.BigEndian.AppendUint32(dst, uint32(n)) // #nosec G115 -- bounded above
}

// State returns the current transcript state. The returned slice is never
// mutated by later Absorb calls.
func (tr *Transcript) State() []byte {
	return tr.fsState
}

// Clone returns an independent copy of the transcript: it has the same state and
// curve and hash suite, and absorbing into or squeezing from either one never affects the other.
//
// Prefer handing each NIZK a freshly built root (see NewSystemTranscript). Use Clone
// only where that is not possible, e.g. when a protocol must derive one transcript
// per independent sub-proof from a single root it was given, without knowing how that
// root was built. Each clone must then absorb something that tells it apart from its
// siblings (such as its index) before its first challenge, and the original must not
// be absorbed into or squeezed from after it has been cloned.
//
// Clone only reads tr, so several goroutines may clone the same transcript as long as
// none of them changes it.
func (tr *Transcript) Clone() *Transcript {
	return &Transcript{fsState: bytes.Clone(tr.fsState), Curve: tr.Curve, seeded: tr.seeded, suite: tr.suite}
}

// CloneWithIndex returns a clone of tr that absorbed (label, Uint32(i)). It derives the
// transcripts of independent sibling proofs (e.g. one range proof per output) from a single
// root: the index keeps the clones apart and pins each proof to its position, as Clone
// requires. tr itself is not changed.
//
// It panics if i is negative or does not fit in 32 bits, which no list of sibling proofs reaches.
func (tr *Transcript) CloneWithIndex(label string, i int) *Transcript {
	if i < 0 || int64(i) > math.MaxUint32 {
		panic("fiatshamir: clone index out of range")
	}
	c := tr.Clone()
	c.AbsorbLabeled(label, Uint32(uint32(i))) // #nosec G115 -- bounded above

	return c
}

// Squeeze out a challenge. It fails with ErrUnseededTranscript if tr was not
// created by NewSystemTranscript (or cloned from such a transcript).
func (tr *Transcript) Squeeze() (*mathlib.Zr, error) {
	if !tr.seeded {
		return nil, ErrUnseededTranscript
	}
	raw, err := asn1.MarshalStd(tr.fsState)
	if err != nil {
		return nil, err
	}
	x := hashsuite.OrDefault(tr.suite).HashToZr(tr.Curve, raw)
	tr.Absorb(x.Bytes())

	return x, nil
}
