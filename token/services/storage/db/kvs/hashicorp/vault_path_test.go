/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package hashicorp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	vault "github.com/hashicorp/vault/api"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/kvs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testVaultPath = "kv1/data/panurus/"

// TestNewWithClientRejectsNil asserts that NewWithClient fails fast when given a nil client
// instead of storing it and panicking on the first Vault operation.
func TestNewWithClientRejectsNil(t *testing.T) {
	store, err := NewWithClient(nil, testVaultPath)
	require.Error(t, err)
	assert.Nil(t, store)
}

// TestNormalizeIDNonCompositeEscaping asserts that non-composite ids are escaped as a single
// Vault path component so path traversal ("../", "..", ".") cannot escape v.path and "/"
// cannot collide with composite key namespaces.
func TestNormalizeIDNonCompositeEscaping(t *testing.T) {
	store := &KVS{path: testVaultPath}

	for _, tc := range []struct {
		name string
		id   string
		path string
	}{
		{"plain", "mykey", "mykey"},
		{"empty", "", "%"},
		{"dot", ".", "%2E"},
		{"double dot", "..", "%2E%2E"},
		{"path traversal", "../../other/secret", "..%2F..%2Fother%2Fsecret"},
		{"slash namespace collision", "walletDB/tms/0", "walletDB%2Ftms%2F0"},
		{"percent", "100%", "100%25"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			normalized := store.NormalizeID(tc.id)
			assert.Equal(t, testVaultPath+tc.path, normalized)
			suffix := strings.TrimPrefix(normalized, testVaultPath)
			assert.NotContains(t, suffix, "/")
			assert.NotContains(t, []string{"", ".", ".."}, suffix)
		})
	}
}

// TestReadInvalidBase64DoesNotLeakValue asserts that a corrupt base64 value in Vault produces
// an error identifying the key without embedding the raw secret value.
func TestReadInvalidBase64DoesNotLeakValue(t *testing.T) {
	const secretSentinel = "!!!SUPER_SECRET_RAW_PAYLOAD!!!"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				Data: map[string]any{
					Value: secretSentinel,
				},
			},
		})
	}))
	defer srv.Close()

	cfg := vault.DefaultConfig()
	cfg.Address = srv.URL
	client, err := vault.NewClient(cfg)
	require.NoError(t, err)

	store, err := NewWithClient(client, testVaultPath)
	require.NoError(t, err)

	var out string
	err = store.Get(t.Context(), "corrupt-key", &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), testVaultPath+"corrupt-key")
	assert.NotContains(t, err.Error(), secretSentinel)
}

// TestNormalizeIDIsInjective asserts that composite keys that differ in any way map to
// distinct Vault paths, and that each path maps back to the composite key it came from.
// Without per-component escaping, ("", ["1"]) and ("1", nil) both collapse to <path>/1.
func TestNormalizeIDIsInjective(t *testing.T) {
	store := &KVS{path: testVaultPath}

	for _, tc := range []struct {
		name       string
		objectType string
		attrs      []string
		path       string
	}{
		{"plain", "k", []string{"1"}, "k/1"},
		{"no attributes", "1", nil, "1"},
		{"empty object type", "", []string{"1"}, "%/1"},
		{"empty attribute", "k", []string{"", "1"}, "k/%/1"},
		{"trailing empty attribute", "k", []string{"1", ""}, "k/1/%"},
		{"separator in attribute", "walletDB", []string{"a/b"}, "walletDB/a%2Fb"},
		{"separator in object type", "a/b", []string{"1"}, "a%2Fb/1"},
		{"percent in attribute", "k", []string{"100%"}, "k/100%25"},
		{"already escaped attribute", "k", []string{"a%2Fb"}, "k/a%252Fb"},
		{"dot attribute", "k", []string{"."}, "k/%2E"},
		{"relative parent attribute", "k", []string{".."}, "k/%2E%2E"},
		{"base64 attribute", "idb", []string{"MHg=+/abc"}, "idb/MHg=+%2Fabc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, err := kvs.CreateCompositeKey(tc.objectType, tc.attrs)
			require.NoError(t, err)

			normalized := store.NormalizeID(key)
			assert.Equal(t, testVaultPath+tc.path, normalized)

			// the path must not leak out of the store's prefix
			assert.NotContains(t, normalized, "//")
			for component := range strings.SplitSeq(strings.TrimPrefix(normalized, testVaultPath), "/") {
				assert.NotContains(t, []string{"", ".", ".."}, component)
			}

			deNormalized, err := store.deNormalizeID(normalized)
			require.NoError(t, err)
			assert.Equal(t, key, deNormalized)
		})
	}
}

// TestDeNormalizeIDTrailingSeparator asserts that the trailing separator Vault reports for a
// path that has children is not mistaken for a trailing empty component.
func TestDeNormalizeIDTrailingSeparator(t *testing.T) {
	store := &KVS{path: testVaultPath}

	key, err := kvs.CreateCompositeKey("walletDB", []string{"tms", "0", "hash"})
	require.NoError(t, err)

	deNormalized, err := store.deNormalizeID(store.NormalizeID(key) + "/")
	require.NoError(t, err)
	assert.Equal(t, key, deNormalized)
}

// FuzzNormalizeIDRoundTrip checks that mapping a composite key onto a Vault path and back
// returns the original key. A round trip implies the mapping is injective, so no two distinct
// composite keys can ever address the same Vault secret.
func FuzzNormalizeIDRoundTrip(f *testing.F) {
	f.Add("k", "1", "2")
	f.Add("", "", "")
	f.Add("", "1", "")
	f.Add("1", "", "")
	f.Add("walletDB", "a/b", "")
	f.Add("idb", "MHg=+/abc", "%2F")
	f.Add("k", ".", "..")
	f.Add("k", "/", "//")
	f.Add("k", "%", "%%")
	f.Add("\x00", "\x00", "\x00")
	f.Add("ü", " ", "\t")

	store := &KVS{path: testVaultPath}

	f.Fuzz(func(t *testing.T, objectType, attr1, attr2 string) {
		key, err := kvs.CreateCompositeKey(objectType, []string{attr1, attr2})
		if err != nil {
			// not a valid composite key, nothing to normalize
			t.Skip()
		}

		normalized := store.NormalizeID(key)
		require.True(t, strings.HasPrefix(normalized, testVaultPath))

		// no component may be empty or resolve away: the Vault client cleans the request path
		for component := range strings.SplitSeq(strings.TrimPrefix(normalized, testVaultPath), "/") {
			require.NotContains(t, []string{"", ".", ".."}, component)
		}

		deNormalized, err := store.deNormalizeID(normalized)
		require.NoError(t, err)
		require.Equal(t, key, deNormalized)
	})
}

func TestNormalizeIDEmbeddedNulDoesNotCollideWithComposite(t *testing.T) {
	store := &KVS{path: testVaultPath}

	comp, err := kvs.CreateCompositeKey("walletDB", []string{"net,ch,ns", "0", "idHash", "w1"})
	require.NoError(t, err)
	nonComp := "walletDB\x00net,ch,ns\x000\x00idHash\x00w1"

	assert.NotEqual(t, store.NormalizeID(comp), store.NormalizeID(nonComp))
	assert.NotContains(t, strings.TrimPrefix(store.NormalizeID(nonComp), testVaultPath), "/")
}

func TestVaultClientNonCompositeTraversalStaysUnderPrefix(t *testing.T) {
	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	cfg := vault.DefaultConfig()
	cfg.Address = srv.URL
	client, err := vault.NewClient(cfg)
	require.NoError(t, err)

	store, err := NewWithClient(client, testVaultPath)
	require.NoError(t, err)

	for _, key := range []string{"..", "../../other/secret", ""} {
		var out string
		_ = store.Get(t.Context(), key, &out)
	}
	require.Len(t, seenPaths, 3)
	for _, p := range seenPaths {
		assert.True(t, strings.HasPrefix(p, "/v1/"+testVaultPath), "unexpected path %q", p)
		assert.NotContains(t, strings.TrimPrefix(p, "/v1/"+testVaultPath), "/", "non-composite key must stay a single component: %q", p)
	}
}

func TestGetByPartialCompositeIDSkipsMalformedAndNonCanonicalForeignPaths(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("list") == "true" {
			_, _ = w.Write([]byte(`{"data":{"keys":["a","%61","bad%ZZ","a%00b"]}}`))

			return
		}
		if r.URL.Path == "/v1/"+testVaultPath+"prefix/a" {
			_, _ = w.Write([]byte(`{"data":{"data":{"value":"Im9rIg=="}}}`))

			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	cfg := vault.DefaultConfig()
	cfg.Address = srv.URL
	client, err := vault.NewClient(cfg)
	require.NoError(t, err)

	store, err := NewWithClient(client, testVaultPath)
	require.NoError(t, err)

	it, err := store.GetByPartialCompositeID(t.Context(), "prefix", nil)
	require.NoError(t, err)
	defer func() { _ = it.Close() }()

	var values []string
	for it.HasNext() {
		var val string
		_, err := it.Next(&val)
		require.NoError(t, err)
		values = append(values, val)
	}
	assert.Equal(t, []string{"ok"}, values, "malformed and non-canonical foreign paths must be skipped without duplicating legitimate keys")
}
