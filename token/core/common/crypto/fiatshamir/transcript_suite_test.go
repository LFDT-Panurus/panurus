/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fiatshamir_test

import (
	"crypto/sha256"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/hashsuite"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var suiteMsgs = [][]byte{[]byte("a"), {}, make([]byte, 100)}

// sha2Challenges recomputes the transcript with plain SHA2-256:
// state = sha256(domain); absorb: state = sha256(state||msg); squeeze: curve.HashToZr(asn1(state)).
// The root's labelled pp message is absorbed like any other message.
func sha2Challenges(t *testing.T, c *math.Curve, root *fiatshamir.Transcript) []*math.Zr {
	t.Helper()
	state := root.State()
	var out []*math.Zr
	for _, m := range suiteMsgs {
		h := sha256.Sum256(append(append([]byte{}, state...), m...))
		state = h[:]
		raw, err := asn1.MarshalStd(state)
		require.NoError(t, err)
		x := c.HashToZr(raw)
		h = sha256.Sum256(append(append([]byte{}, state...), x.Bytes()...))
		state = h[:]
		out = append(out, x)
	}

	return out
}

func squeezeAll(t *testing.T, tr *fiatshamir.Transcript) []*math.Zr {
	t.Helper()
	var out []*math.Zr
	for _, m := range suiteMsgs {
		tr.Absorb(m)
		x, err := tr.Squeeze()
		require.NoError(t, err)
		out = append(out, x)
	}

	return out
}

func newRoot(t *testing.T, s hashsuite.Suite) *fiatshamir.Transcript {
	t.Helper()
	tr, err := fiatshamir.NewSystemTranscript(math.Curves[math.BN254], []byte("pp"), s)
	require.NoError(t, err)

	return tr
}

func TestTranscriptSuites(t *testing.T) {
	c := math.Curves[math.BN254]
	nilRoot, sha2Root, sha3Root := newRoot(t, nil), newRoot(t, hashsuite.SHA2_256()), newRoot(t, hashsuite.SHA3_256())
	require.Equal(t, nilRoot.State(), sha2Root.State(), "nil suite selects SHA2-256")
	require.NotEqual(t, sha2Root.State(), sha3Root.State(), "the suite hashes the seed")

	want := sha2Challenges(t, c, sha2Root)
	for name, tr := range map[string]*fiatshamir.Transcript{"nil": nilRoot, "sha2": sha2Root} {
		got := squeezeAll(t, tr)
		for i := range want {
			assert.True(t, want[i].Equals(got[i]), "%s: challenge %d differs from plain SHA2-256", name, i)
		}
	}

	sha3 := squeezeAll(t, sha3Root)
	for i := range want {
		assert.False(t, want[i].Equals(sha3[i]), "sha3 challenge %d equals sha2", i)
	}
}

func TestCloneKeepsSuite(t *testing.T) {
	root := newRoot(t, hashsuite.SHA3_256())
	clone := root.Clone()
	assert.Equal(t, squeezeAll(t, root), squeezeAll(t, clone))
	idx := newRoot(t, hashsuite.SHA3_256()).CloneWithIndex("output", 0)
	sha2Idx := newRoot(t, nil).CloneWithIndex("output", 0)
	assert.NotEqual(t, idx.State(), sha2Idx.State())
}
