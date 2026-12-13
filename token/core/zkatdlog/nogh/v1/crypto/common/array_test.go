/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"crypto/sha256"
	"hash"
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

func randomG1(t *testing.T, c *math.Curve) *math.G1 {
	t.Helper()
	randReader, err := c.Rand()
	require.NoError(t, err)

	zr := c.NewRandomZr(randReader)
	g := c.NewG1()
	g.Add(c.GenG1.Mul(zr))

	return g
}

func TestGetG1ArrayAndBytes(t *testing.T) {
	require.NotEmpty(t, math.Curves)
	curve := math.Curves[0]

	g1 := randomG1(t, curve)
	g2 := randomG1(t, curve)

	a := GetG1Array([]*math.G1{g1}, []*math.G1{g2})
	b, err := a.Bytes()
	require.NoError(t, err)

	raw := [][]byte{g1.Bytes(), g2.Bytes()}
	expected := crypto.AppendFixed32([]byte{}, raw)
	require.Equal(t, expected, b)
}

func TestBytesToAndReuseBuffer(t *testing.T) {
	require.NotEmpty(t, math.Curves)
	curve := math.Curves[0]

	g1 := randomG1(t, curve)
	g2 := randomG1(t, curve)
	a := GetG1Array([]*math.G1{g1, g2})

	// produce canonical bytes
	canonical, err := a.Bytes()
	require.NoError(t, err)

	// provide a non-empty buffer (should be cleared by BytesTo)
	buf := []byte("prefix-data")
	out, err := a.BytesTo(buf)
	require.NoError(t, err)
	require.Equal(t, canonical, out)
}

func TestBytesWithNilElementErrors(t *testing.T) {
	require.NotEmpty(t, math.Curves)
	curve := math.Curves[0]

	g1 := randomG1(t, curve)
	a := GetG1Array([]*math.G1{g1, nil})
	_, err := a.Bytes()
	require.Error(t, err)

	_, err = a.BytesTo(nil)
	require.Error(t, err)
}

func TestHashG1Array(t *testing.T) {
	require.NotEmpty(t, math.Curves)
	curve := math.Curves[0]

	g1 := randomG1(t, curve)
	g2 := randomG1(t, curve)

	h := sha256.New()
	hRes, err := hashG1Array(h, g1, g2)
	require.NoError(t, err)

	// compute expected by hand
	h2 := sha256.New()
	h2.Reset()
	_, _ = h2.Write(g1.Bytes())
	_, _ = h2.Write(g2.Bytes())
	exp := h2.Sum(nil)
	require.Equal(t, exp, hRes)
}

// TestHashG1ArrayWithNilElementErrors is T-GAP-C14. hashG1Array called
// e.Bytes() on every element without checking for nil first. A nil *math.G1
// in the slice (e.g. a caller passing through a partially-deserialized or
// corrupted commitment) caused a nil-pointer-dereference panic instead of a
// clean error.
func TestHashG1ArrayWithNilElementErrors(t *testing.T) {
	require.NotEmpty(t, math.Curves)
	curve := math.Curves[0]

	g1 := randomG1(t, curve)
	h := sha256.New()

	var err error
	require.NotPanics(t, func() {
		_, err = hashG1Array(h, g1, nil)
	})
	require.Error(t, err)
}

// hashG1Array computes and returns the digest of the provided G1 elements
// using the supplied hash.Hash. The hash is reset before use.
// It returns an error if any element is nil.
func hashG1Array(h hash.Hash, elements ...*math.G1) ([]byte, error) {
	h.Reset()

	for _, e := range elements {
		if e == nil {
			return nil, errors.Errorf("failed to hash array of G1: nil element")
		}
		_, _ = h.Write(e.Bytes())
	}

	return h.Sum(nil), nil
}
