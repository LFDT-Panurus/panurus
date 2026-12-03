/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common_test

import (
	"crypto/sha256"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/common"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// legacyChallenges recomputes the transcript with the pre-suite formula:
// state = sha256(domain); absorb: state = sha256(state||msg); squeeze: curve.HashToZr(asn1(state)).
func legacyChallenges(t *testing.T, c *math.Curve, domain string, msgs [][]byte) []*math.Zr {
	t.Helper()
	st := sha256.Sum256([]byte(domain))
	state := st[:]
	var out []*math.Zr
	for _, m := range msgs {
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

func squeezeAll(t *testing.T, tr *common.Transcript, msgs [][]byte) []*math.Zr {
	t.Helper()
	tr.InitHasherWithDomain("test-domain")
	var out []*math.Zr
	for _, m := range msgs {
		tr.Absorb(m)
		x, err := tr.Squeeze()
		require.NoError(t, err)
		out = append(out, x)
	}

	return out
}

func TestTranscriptSuites(t *testing.T) {
	c := math.Curves[math.BN254]
	msgs := [][]byte{[]byte("a"), {}, make([]byte, 100)}
	want := legacyChallenges(t, c, "test-domain", msgs)

	for name, tr := range map[string]*common.Transcript{
		"nil suite literal": {Curve: c},
		"nil suite ctor":    common.NewTranscript(c, nil),
		"sha2":              common.NewTranscript(c, hashsuite.SHA2_256()),
	} {
		t.Run(name, func(t *testing.T) {
			got := squeezeAll(t, tr, msgs)
			for i := range want {
				assert.True(t, want[i].Equals(got[i]), "challenge %d differs from legacy", i)
			}
		})
	}

	sha3 := squeezeAll(t, common.NewTranscript(c, hashsuite.SHA3_256()), msgs)
	for i := range want {
		assert.False(t, want[i].Equals(sha3[i]), "sha3 challenge %d equals sha2", i)
	}
}
