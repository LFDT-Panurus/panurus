/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package keys_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTranslator_TransferMetadataSubKeyRoundTrip(t *testing.T) {
	t.Parallel()
	tr := &keys.Translator{}

	k, err := tr.CreateTransferActionMetadataKey("htlc-lock-123")
	require.NoError(t, err)

	sub, err := tr.GetTransferMetadataSubKey(k)
	require.NoError(t, err)
	assert.Equal(t, "htlc-lock-123", sub)
}

func TestTranslator_GetTransferMetadataSubKeyErrors(t *testing.T) {
	t.Parallel()
	tr := &keys.Translator{}

	issueKey, err := tr.CreateIssueActionMetadataKey("meta")
	require.NoError(t, err)

	cases := []struct {
		name string
		key  string
	}{
		{name: "empty", key: ""},
		{name: "missing leading null", key: "tam\x00sub\x00"},
		{name: "missing trailing null", key: "\x00tam\x00sub"},
		{name: "only prefix component", key: "\x00tam\x00"},
		{name: "too many components", key: "\x00tam\x00a\x00b\x00"},
		{name: "wrong prefix", key: issueKey},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sub, err := tr.GetTransferMetadataSubKey(tc.key)
			require.Error(t, err)
			assert.Empty(t, sub)
		})
	}
}

func TestTranslator_KeyConstructors(t *testing.T) {
	t.Parallel()
	tr := &keys.Translator{}

	k, err := tr.CreateTokenRequestKey("tx1")
	require.NoError(t, err)
	assert.Equal(t, "\x00tr\x00tx1\x00", k)

	k, err = tr.CreateSetupKey()
	require.NoError(t, err)
	assert.Equal(t, "\x00se\x00", k)

	k, err = tr.CreateSetupHashKey()
	require.NoError(t, err)
	assert.Equal(t, "\x00seh\x00", k)

	k, err = tr.CreateOutputKey("tx1", 3)
	require.NoError(t, err)
	assert.Equal(t, "\x00tx1\x003\x00", k)

	k, err = tr.CreateInputSNKey("sn1")
	require.NoError(t, err)
	assert.Equal(t, "\x00sn\x00sn1\x00", k)

	k, err = tr.CreateOutputSNKey("tx1", 0, []byte("out"))
	require.NoError(t, err)
	assert.Contains(t, k, "\x00osn\x00")

	k, err = tr.TransferActionMetadataKeyPrefix()
	require.NoError(t, err)
	assert.Equal(t, "\x00tam\x00", k)

	// Invalid UTF-8 or embedded null must fail
	_, err = tr.CreateInputSNKey("bad\x00sn")
	require.Error(t, err)
}

func FuzzGetTransferMetadataSubKeyNoPanic(f *testing.F) {
	tr := &keys.Translator{}
	valid, err := tr.CreateTransferActionMetadataKey("htlc-lock-123")
	if err == nil {
		f.Add(valid)
	}
	f.Add("")
	f.Add("\x00")
	f.Add("\x00tam\x00")
	f.Add("\x00tam\x00sub")
	f.Add("tam\x00sub\x00")
	f.Add("\x00tam\x00a\x00b\x00")
	f.Add("\x00iam\x00sub\x00")

	f.Fuzz(func(t *testing.T, k string) {
		sub, err := tr.GetTransferMetadataSubKey(k)
		if err != nil {
			if sub != "" {
				t.Fatalf("expected empty subkey on error, got %q", sub)
			}

			return
		}
		reconstructed, err := tr.CreateTransferActionMetadataKey(sub)
		if err != nil {
			t.Fatalf("CreateTransferActionMetadataKey failed for accepted subkey %q: %v", sub, err)
		}
		if reconstructed != k {
			t.Fatalf("round-trip mismatch: got %q, want %q", reconstructed, k)
		}
	})
}
