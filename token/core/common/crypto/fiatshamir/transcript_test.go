/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fiatshamir

import (
	"sync"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/stretchr/testify/require"
)

func newTranscript(t *testing.T) *Transcript {
	t.Helper()
	require.NotEmpty(t, math.Curves)

	return &Transcript{Curve: math.Curves[0]}
}

func TestTranscriptInitHasherIsDeterministicAndDomainSeparated(t *testing.T) {
	tr1 := newTranscript(t)
	tr1.InitHasher()
	tr2 := newTranscript(t)
	tr2.InitHasher()
	require.Equal(t, tr1.State(), tr2.State())

	tr3 := newTranscript(t)
	tr3.InitHasherWithDomain("some-other-domain")
	require.NotEqual(t, tr1.State(), tr3.State())

	tr4 := newTranscript(t)
	tr4.InitHasherWithDomain("CSP-RangeProof-v1")
	require.Equal(t, tr1.State(), tr4.State(), "InitHasher must be equivalent to InitHasherWithDomain(\"CSP-RangeProof-v1\")")
}

func TestTranscriptAbsorbChangesStateAndIsOrderSensitive(t *testing.T) {
	tr := newTranscript(t)
	tr.InitHasher()
	initial := append([]byte{}, tr.State()...)

	tr.Absorb([]byte("message-1"))
	afterFirst := append([]byte{}, tr.State()...)
	require.NotEqual(t, initial, afterFirst)

	tr.Absorb([]byte("message-2"))
	afterSecond := tr.State()
	require.NotEqual(t, afterFirst, afterSecond)

	// Absorbing the same two messages in the opposite order must produce a
	// different final state: Absorb binds to a running transcript, not an
	// unordered set of inputs.
	trSwapped := newTranscript(t)
	trSwapped.InitHasher()
	trSwapped.Absorb([]byte("message-2"))
	trSwapped.Absorb([]byte("message-1"))
	require.NotEqual(t, afterSecond, trSwapped.State())
}

func TestTranscriptAbsorbIsDeterministic(t *testing.T) {
	tr1 := newTranscript(t)
	tr1.InitHasher()
	tr1.Absorb([]byte("same input"))

	tr2 := newTranscript(t)
	tr2.InitHasher()
	tr2.Absorb([]byte("same input"))

	require.Equal(t, tr1.State(), tr2.State())
}

// TestTranscriptStateSurvivesLaterAbsorb guards the invariant documented on
// Transcript.scratch: fsState is replaced with a fresh array on every Absorb,
// never a view into the reused scratch buffer, so a slice previously
// returned by State() must not be mutated by a later Absorb call.
func TestTranscriptStateSurvivesLaterAbsorb(t *testing.T) {
	tr := newTranscript(t)
	tr.InitHasher()
	tr.Absorb([]byte("first"))
	snapshot := tr.State()
	snapshotCopy := append([]byte{}, snapshot...)

	tr.Absorb([]byte("second"))
	tr.Absorb([]byte("third"))

	require.Equal(t, snapshotCopy, snapshot, "a slice returned by State() must not be mutated by later Absorb calls")
}

func TestTranscriptSetStateRoundTrips(t *testing.T) {
	tr := newTranscript(t)
	tr.InitHasher()
	tr.Absorb([]byte("header"))
	saved := append([]byte{}, tr.State()...)

	fresh := newTranscript(t)
	fresh.SetState(saved)
	require.Equal(t, saved, fresh.State())

	// Continuing from a restored state must match continuing the original.
	tr.Absorb([]byte("more"))
	fresh.Absorb([]byte("more"))
	require.Equal(t, tr.State(), fresh.State())
}

func TestTranscriptSqueezeIsDeterministicAndAbsorbsChallenge(t *testing.T) {
	tr1 := newTranscript(t)
	tr1.InitHasher()
	tr1.Absorb([]byte("statement"))

	tr2 := newTranscript(t)
	tr2.InitHasher()
	tr2.Absorb([]byte("statement"))

	x1, err := tr1.Squeeze()
	require.NoError(t, err)
	require.NotNil(t, x1)

	x2, err := tr2.Squeeze()
	require.NoError(t, err)
	require.True(t, x1.Equals(x2), "Squeeze must be deterministic given an identical prior transcript")

	// Squeeze absorbs its own output, so the transcript state advances and a
	// second Squeeze call yields a different challenge from the first.
	x1Again, err := tr1.Squeeze()
	require.NoError(t, err)
	require.False(t, x1.Equals(x1Again), "consecutive Squeeze calls must yield different challenges")
}

func TestTranscriptSqueezeDependsOnPriorAbsorb(t *testing.T) {
	tr1 := newTranscript(t)
	tr1.InitHasher()
	tr1.Absorb([]byte("commitment-A"))
	x1, err := tr1.Squeeze()
	require.NoError(t, err)

	tr2 := newTranscript(t)
	tr2.InitHasher()
	tr2.Absorb([]byte("commitment-B"))
	x2, err := tr2.Squeeze()
	require.NoError(t, err)

	require.False(t, x1.Equals(x2), "challenges derived from different absorbed statements must differ")
}

var testPPHash = []byte("pp-hash-A")

func newSystemTranscript(t *testing.T, ppHash []byte) *Transcript {
	t.Helper()
	require.NotEmpty(t, math.Curves)
	tr, err := NewSystemTranscript(math.Curves[0], ppHash)
	require.NoError(t, err)

	return tr
}

func squeezeBytes(t *testing.T, tr *Transcript) []byte {
	t.Helper()
	x, err := tr.Squeeze()
	require.NoError(t, err)

	return x.Bytes()
}

func TestNewSystemTranscriptRejectsBadInput(t *testing.T) {
	_, err := NewSystemTranscript(nil, testPPHash)
	require.ErrorIs(t, err, ErrNilCurve)

	_, err = NewSystemTranscript(math.Curves[0], nil)
	require.ErrorIs(t, err, ErrEmptyPPHash)
}

func TestNewSystemTranscriptBindsPPHash(t *testing.T) {
	a1 := squeezeBytes(t, newSystemTranscript(t, testPPHash))
	a2 := squeezeBytes(t, newSystemTranscript(t, testPPHash))
	b := squeezeBytes(t, newSystemTranscript(t, []byte("pp-hash-B")))

	require.Equal(t, a1, a2, "same pp hash must give the same challenge")
	require.NotEqual(t, a1, b, "different pp hash must give a different challenge")

	plain := newTranscript(t)
	plain.InitHasherWithDomain(SystemDomain)
	plain.Absorb(testPPHash)
	require.NotEqual(t, a1, squeezeBytes(t, plain), "pp hash must be absorbed labelled, not raw")
}

func TestAbsorbLabeledIsUnambiguous(t *testing.T) {
	cases := []struct {
		label string
		parts [][]byte
	}{
		{"ab", [][]byte{[]byte("c")}},
		{"a", [][]byte{[]byte("bc")}},
		{"abc", nil},
		{"a", [][]byte{[]byte("b"), []byte("c")}},
		{"a", [][]byte{{}, []byte("bc")}},
		{"a", [][]byte{[]byte("bc"), {}}},
		{"", [][]byte{[]byte("abc")}},
	}
	seen := map[string]int{}
	for i, c := range cases {
		tr := newSystemTranscript(t, testPPHash)
		tr.AbsorbLabeled(c.label, c.parts...)
		key := string(tr.State())
		if j, ok := seen[key]; ok {
			t.Fatalf("cases %d and %d absorb to the same state", j, i)
		}
		seen[key] = i
	}
}

func TestAbsorbLabeledIsDeterministicAndSequential(t *testing.T) {
	tr1 := newSystemTranscript(t, testPPHash)
	tr2 := newSystemTranscript(t, testPPHash)
	for _, tr := range []*Transcript{tr1, tr2} {
		tr.AbsorbLabeled("action", []byte("zkatdlog/transfer"))
		tr.AbsorbLabeled("TypeAndSum-v1", []byte("g"), []byte("h"))
	}

	// Swapping two labelled messages changes the state: the transcript is sequential.
	tr3 := newSystemTranscript(t, testPPHash)
	tr3.AbsorbLabeled("TypeAndSum-v1", []byte("g"), []byte("h"))
	tr3.AbsorbLabeled("action", []byte("zkatdlog/transfer"))
	require.NotEqual(t, tr1.State(), tr3.State())

	require.Equal(t, squeezeBytes(t, tr1), squeezeBytes(t, tr2))
}

func TestCloneStartsFromTheSameState(t *testing.T) {
	root, err := NewSystemTranscript(math.Curves[0], []byte("pp hash"))
	require.NoError(t, err)
	root.AbsorbLabeled("action", []byte("statement"))

	clone := root.Clone()
	require.Equal(t, root.State(), clone.State())
	require.Same(t, root.Curve, clone.Curve)

	// Same state, so the same challenge.
	c1, err := root.Squeeze()
	require.NoError(t, err)
	c2, err := clone.Squeeze()
	require.NoError(t, err)
	require.True(t, c1.Equals(c2))
}

func TestCloneIsIndependent(t *testing.T) {
	root := newTranscript(t)
	root.AbsorbLabeled("root")
	before := root.State()

	clone := root.Clone()
	clone.AbsorbLabeled("output", []byte{0, 0, 0, 1})
	_, err := clone.Squeeze()
	require.NoError(t, err)
	require.Equal(t, before, root.State(), "changing the clone must not change the original")

	clone2 := root.Clone()
	root.AbsorbLabeled("later")
	require.Equal(t, before, clone2.State(), "changing the original must not change a clone")
}

func TestClonesToldApartByIndexGiveDistinctChallenges(t *testing.T) {
	root := newTranscript(t)
	root.AbsorbLabeled("root")

	seen := map[string]bool{}
	for i := range byte(8) {
		c := root.Clone()
		c.AbsorbLabeled("output", []byte{0, 0, 0, i})
		x, err := c.Squeeze()
		require.NoError(t, err)
		require.False(t, seen[string(x.Bytes())], "index %d", i)
		seen[string(x.Bytes())] = true
	}
}

func TestCloneIsSafeForConcurrentUse(t *testing.T) {
	root := newTranscript(t)
	root.AbsorbLabeled("root")
	want := root.Clone()
	want.AbsorbLabeled("child")
	wantState := want.State()

	const n = 16
	states := make([][]byte, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			c := root.Clone()
			c.AbsorbLabeled("child")
			states[i] = c.State()
		})
	}
	wg.Wait()
	for i := range n {
		require.Equal(t, wantState, states[i])
	}
}

func TestCloneWithIndex(t *testing.T) {
	root := newTranscript(t)
	root.AbsorbLabeled("root")
	before := root.State()

	c0, c1 := root.CloneWithIndex("output", 0), root.CloneWithIndex("output", 1)
	require.Equal(t, before, root.State(), "the root must not change")
	require.NotEqual(t, c0.State(), c1.State())

	manual := root.Clone()
	manual.AbsorbLabeled("output", Uint32(1))
	require.Equal(t, manual.State(), c1.State())
	require.NotEqual(t, c1.State(), root.CloneWithIndex("other", 1).State(), "the label matters")

	require.Panics(t, func() { root.CloneWithIndex("output", -1) })
}

func TestIntegerEncodings(t *testing.T) {
	require.Equal(t, []byte{0x01, 0x02, 0x03, 0x04}, Uint32(0x01020304))
	require.Equal(t, []byte{0, 0, 0, 0, 0, 0, 0, 0x40}, Uint64(64))
}

func TestG1Bytes(t *testing.T) {
	c := math.Curves[0]
	p1, p2 := c.GenG1, c.GenG1.Mul(c.NewZrFromInt(2))
	got := G1Bytes(p1, p2)
	require.Equal(t, [][]byte{p1.Bytes(), p2.Bytes()}, got)
	require.Empty(t, G1Bytes())
}
