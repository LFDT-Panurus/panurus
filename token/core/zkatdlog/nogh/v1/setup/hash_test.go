/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package setup

import (
	"bytes"
	"crypto/sha256"
	"sync"
	"testing"

	math3 "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	pp3 "github.com/LFDT-Panurus/panurus/token/core/common/encoding/pp"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sha(raw []byte) driver.PPHash {
	h := sha256.Sum256(raw)

	return h[:]
}

func newHashTestPP(t *testing.T) *PublicParams {
	t.Helper()
	pp, err := Setup(32, testingHelper(t), math3.BN254)
	require.NoError(t, err)

	return pp
}

// ppDeserializer adapts NewPublicParamsFromBytes to common.PublicParamsDeserializer.
type ppDeserializer struct{}

func (ppDeserializer) DeserializePublicParams(raw []byte, name driver.TokenDriverName, version driver.TokenDriverVersion) (*PublicParams, error) {
	return NewPublicParamsFromBytes(raw, name, version)
}

func TestHashOfDeserializedParamsIsHashOfRawBytes(t *testing.T) {
	raw, err := newHashTestPP(t).Serialize()
	require.NoError(t, err)

	pp, err := NewPublicParamsFromBytes(raw, DLogNoGHDriverName, ProtocolV1)
	require.NoError(t, err)
	h, err := pp.Hash()
	require.NoError(t, err)
	assert.Equal(t, sha(raw), h)

	// It is the same value the public parameters manager uses to identify them.
	ppm, err := common.NewPublicParamsManager[*PublicParams](ppDeserializer{}, DLogNoGHDriverName, ProtocolV1, raw)
	require.NoError(t, err)
	assert.Equal(t, ppm.PublicParamsHash(), h)
	h2, err := ppm.PublicParams().Hash()
	require.NoError(t, err)
	assert.Equal(t, h, h2)
}

func TestHashUsesPublishedBytesNotReserialization(t *testing.T) {
	raw, err := newHashTestPP(t).Serialize()
	require.NoError(t, err)

	// The same parameters, published with a different (but valid) encoding:
	// the container is JSON, so surrounding whitespace does not change its content.
	published := append(append([]byte(" \n"), raw...), '\n')
	require.NotEqual(t, raw, published)

	pp, err := NewPublicParamsFromBytes(published, DLogNoGHDriverName, ProtocolV1)
	require.NoError(t, err)
	h, err := pp.Hash()
	require.NoError(t, err)
	assert.Equal(t, sha(published), h, "Hash must bind the published bytes")

	recomputed, err := pp.ComputeHash()
	require.NoError(t, err)
	assert.NotEqual(t, recomputed, []byte(h), "Hash must not re-serialize deserialized parameters")
}

func TestHashOfInMemoryParamsIsHashOfSerialization(t *testing.T) {
	pp := newHashTestPP(t)
	raw, err := pp.Serialize()
	require.NoError(t, err)

	h1, err := pp.Hash()
	require.NoError(t, err)
	assert.Equal(t, sha(raw), h1)

	// Cached and stable, and the published bytes give the same hash.
	h2, err := pp.Hash()
	require.NoError(t, err)
	assert.Equal(t, h1, h2)
	loaded, err := NewPublicParamsFromBytes(raw, DLogNoGHDriverName, ProtocolV1)
	require.NoError(t, err)
	h3, err := loaded.Hash()
	require.NoError(t, err)
	assert.Equal(t, h1, h3, "prover with in-memory pp and verifier with published pp must agree")
}

func TestHashDoesNotRequireValidParams(t *testing.T) {
	// No idemix issuer key: Validate, and so Serialize, reject these parameters.
	pp, err := Setup(32, nil, math3.BN254)
	require.NoError(t, err)
	_, err = pp.Serialize()
	require.Error(t, err)

	h, err := pp.Hash()
	require.NoError(t, err)
	raw, err := pp.serialize()
	require.NoError(t, err)
	assert.Equal(t, sha(raw), h)
}

func TestHashReturnsACopy(t *testing.T) {
	pp := newHashTestPP(t)
	h1, err := pp.Hash()
	require.NoError(t, err)
	want := bytes.Clone(h1)
	h1[0] ^= 0xff

	h2, err := pp.Hash()
	require.NoError(t, err)
	assert.Equal(t, want, []byte(h2))
}

func TestSettersResetHash(t *testing.T) {
	tests := []struct {
		name string
		// changes reports whether the setter changes the serialized parameters. The
		// Generate*Parameters methods re-derive the same generators, so they only
		// clear the cache.
		changes bool
		mutate  func(*testing.T, *PublicParams)
	}{
		{"AddIssuer", true, func(_ *testing.T, pp *PublicParams) { pp.AddIssuer(driver.Identity("issuer")) }},
		{"SetIssuers", true, func(_ *testing.T, pp *PublicParams) { pp.SetIssuers([]driver.Identity{driver.Identity("issuer")}) }},
		{"AddAuditor", true, func(_ *testing.T, pp *PublicParams) { pp.AddAuditor(driver.Identity("auditor")) }},
		{"SetAuditors", true, func(t *testing.T, pp *PublicParams) {
			t.Helper()
			require.NoError(t, pp.SetAuditors([]driver.Identity{driver.Identity("auditor")}))
		}},
		{"GeneratePedersenParameters", false, func(t *testing.T, pp *PublicParams) {
			t.Helper()
			require.NoError(t, pp.GeneratePedersenParameters())
		}},
		{"GenerateRangeProofParameters", false, func(t *testing.T, pp *PublicParams) {
			t.Helper()
			require.NoError(t, pp.GenerateRangeProofParameters(pp.RangeProofParams.BitLength))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Covers both sources of the cached value: in memory and deserialized.
			inMemory := newHashTestPP(t)
			raw, err := inMemory.Serialize()
			require.NoError(t, err)
			deserialized, err := NewPublicParamsFromBytes(raw, DLogNoGHDriverName, ProtocolV1)
			require.NoError(t, err)

			for _, pp := range []*PublicParams{inMemory, deserialized} {
				before, err := pp.Hash()
				require.NoError(t, err)

				tt.mutate(t, pp)
				assert.Nil(t, pp.hash.Load(), "the cached hash must be cleared")

				after, err := pp.Hash()
				require.NoError(t, err)
				raw, err := pp.Serialize()
				require.NoError(t, err)
				assert.Equal(t, sha(raw), after)
				if tt.changes {
					assert.NotEqual(t, before, after)
				}
			}
		})
	}
}

func TestDeserializeContainerResetsHash(t *testing.T) {
	pp := newHashTestPP(t)
	raw, err := pp.Serialize()
	require.NoError(t, err)
	container, err := pp3.Unmarshal(raw)
	require.NoError(t, err)

	// Load other parameters first, so a hash is cached.
	other, err := WithVersion(16, testingHelper(t), math3.BN254, ProtocolV1)
	require.NoError(t, err)
	otherRaw, err := other.Serialize()
	require.NoError(t, err)
	target, err := NewPublicParamsFromBytes(otherRaw, DLogNoGHDriverName, ProtocolV1)
	require.NoError(t, err)

	require.NoError(t, target.DeserializeContainer(container))
	h, err := target.Hash()
	require.NoError(t, err)
	assert.Equal(t, sha(raw), h, "the hash of the previous parameters must not survive")
}

func TestHashIsSafeForConcurrentUse(t *testing.T) {
	pp := newHashTestPP(t)
	const n = 16
	hashes := make([]driver.PPHash, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { hashes[i], errs[i] = pp.Hash() })
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, hashes[0], hashes[i])
	}
}
