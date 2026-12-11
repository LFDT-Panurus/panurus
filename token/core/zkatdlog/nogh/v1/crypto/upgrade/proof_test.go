/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package upgrade

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSerializeAndDeserialize(t *testing.T) {
	// Setup
	p := &Proof{
		Challenge: []byte("test-challenge"),
		Tokens: []token.LedgerToken{{
			ID:            token.ID{TxId: "tx1", Index: 1},
			Token:         []byte("token1"),
			TokenMetadata: []byte("meta1"),
			Format:        token.Format("token format1"),
		}},
		Signatures: []Signature{
			[]byte("sig1"),
		},
	}

	// Test
	data, err := p.Serialize()
	require.NoError(t, err)

	// deserialize fails
	p2 := &Proof{}
	err = p2.Deserialize(nil)
	require.Error(t, err)
	p2 = &Proof{}
	err = p2.Deserialize([]byte{1, 2, 3})
	require.Error(t, err)

	// deserialize ok
	p2 = &Proof{}
	err = p2.Deserialize(data)
	require.NoError(t, err)

	// Assert
	assert.Equal(t, p, p2)
}

func TestSHA256Digest(t *testing.T) {
	// Setup
	p := &Proof{
		Challenge: []byte("test-challenge"),
		Tokens: []token.LedgerToken{{
			ID:            token.ID{TxId: "tx1", Index: 1},
			Token:         []byte("token1"),
			TokenMetadata: []byte("meta1"),
			Format:        token.Format("token format1"),
		}},
	}

	// Test
	digest, err := SHA256Digest(p.Challenge, p.Tokens)
	require.NoError(t, err)

	// Assert
	assert.Len(t, digest, ChallengeSize)
	assert.Equal(
		t,
		[]byte{0xff, 0x62, 0x6a, 0x21, 0x9f, 0x62, 0xe3, 0x8e, 0x05, 0x82, 0xf3, 0xbf, 0x02, 0x9c, 0x7c, 0x7e, 0x2e, 0xe1, 0x62, 0x2a, 0xa4, 0x8f, 0x09, 0xe1, 0xfd, 0x70, 0x75, 0xed, 0xce, 0x61, 0x66, 0x3f},
		digest,
	)

	// Distinct field boundaries must produce distinct digests.
	d1, err := SHA256Digest(p.Challenge, []token.LedgerToken{{
		ID: token.ID{TxId: "tx1", Index: 0}, Token: []byte("ab"), TokenMetadata: []byte("c"), Format: "f",
	}})
	require.NoError(t, err)
	d2, err := SHA256Digest(p.Challenge, []token.LedgerToken{{
		ID: token.ID{TxId: "tx1", Index: 0}, Token: []byte("a"), TokenMetadata: []byte("bc"), Format: "f",
	}})
	require.NoError(t, err)
	assert.NotEqual(t, d1, d2)
}

func TestEdgeCases(t *testing.T) {
	tests := []struct {
		name      string
		Challenge driver.TokensUpgradeChallenge
		Tokens    []token.LedgerToken
		wantErr   bool
	}{
		{
			name:      "empty tokens",
			Challenge: []byte("test"),
			Tokens:    nil,
			wantErr:   false,
		},
		{
			name:      "nil challenge",
			Challenge: nil,
			Tokens:    []token.LedgerToken{},
			wantErr:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SHA256Digest(tt.Challenge, tt.Tokens)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
