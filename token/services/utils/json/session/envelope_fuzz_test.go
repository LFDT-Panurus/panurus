/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package session_test

import (
	"encoding/json"
	"testing"

	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/stretchr/testify/require"
)

// fuzzBody has the field shapes of the wire bodies: bytes, strings, numbers, maps, slices
// and nested pointers.
type fuzzBody struct {
	Raw    []byte            `json:"raw"`
	Name   string            `json:"name"`
	Amount uint64            `json:"amount"`
	Meta   map[string][]byte `json:"meta"`
	List   []*fuzzBody       `json:"list"`
}

// FuzzUnwrapBodyNoPanic feeds untrusted bytes and an expected type to UnwrapBody. It must not
// panic. A success needs a current-version envelope of the expected type and a body that
// decodes to the same value as a direct decode. A type mismatch reports ErrTypeMismatch.
func FuzzUnwrapBodyNoPanic(f *testing.F) {
	envelope := func(typ string, body string) []byte {
		raw, err := json.Marshal(jsession.Envelope{Version: jsession.CurrentVersion, Type: typ, Body: json.RawMessage(body)})
		require.NoError(f, err)

		return raw
	}
	valid := envelope(testTypeA, `{"raw":"AAEC","name":"n","amount":7,"meta":{"k":"dg=="},"list":[{"name":"x"}]}`)
	f.Add(valid, testTypeA)
	f.Add(valid, testTypeB)
	f.Add(valid, "")
	f.Add(valid[:len(valid)/2], testTypeA)
	f.Add([]byte{}, testTypeA)
	f.Add([]byte(`null`), "")
	f.Add([]byte(`{"v":99,"t":"x","b":{}}`), "x")
	f.Add([]byte(`{"v":1,"t":"","b":{}}`), "")
	f.Add([]byte(`{"v":1,"t":"x"}`), "x")
	f.Add(envelope(testTypeA, `null`), testTypeA)
	f.Add(envelope(testTypeA, `[]`), testTypeA)
	f.Add(envelope(testTypeA, `{"raw":5}`), testTypeA)
	f.Add(envelope(testTypeA, `{"amount":-1}`), testTypeA)
	f.Add(envelope(testTypeA, `{"amount":1e40}`), testTypeA)
	f.Add(envelope(testTypeA, `{"list":[null,{"list":[null]}]}`), testTypeA)

	f.Fuzz(func(t *testing.T, raw []byte, expectedType string) {
		var got fuzzBody
		err := jsession.UnwrapBody(raw, expectedType, &got)

		env, envErr := jsession.UnwrapEnvelope(raw, expectedType)
		if envErr != nil {
			require.Error(t, err)
			require.EqualError(t, err, envErr.Error())

			// A well-formed current-version envelope of another type must report ErrTypeMismatch.
			var probe jsession.Envelope
			if json.Unmarshal(raw, &probe) == nil &&
				probe.Version == jsession.CurrentVersion && probe.Type != "" &&
				expectedType != "" && probe.Type != expectedType {
				require.ErrorIs(t, err, jsession.ErrTypeMismatch)
			} else {
				require.NotErrorIs(t, err, jsession.ErrTypeMismatch)
			}

			return
		}
		if expectedType != "" {
			require.Equal(t, expectedType, env.Type)
		}
		require.Equal(t, jsession.CurrentVersion, env.Version)

		var want fuzzBody
		wantErr := json.Unmarshal(env.Body, &want)
		if wantErr != nil {
			require.Error(t, err)

			return
		}
		require.NoError(t, err)
		require.Equal(t, want, got)
	})
}
