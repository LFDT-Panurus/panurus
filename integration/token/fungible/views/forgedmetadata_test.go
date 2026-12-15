/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package views

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/require"
)

type recordingSession struct {
	view.Session
	sent [][]byte
}

func (r *recordingSession) Send(_ context.Context, payload []byte) error {
	r.sent = append(r.sent, payload)

	return nil
}

func envelope(t *testing.T, msgType string, body any) []byte {
	t.Helper()
	env, err := jsession.WrapEnvelope(body, msgType)
	require.NoError(t, err)
	raw, err := json.Marshal(env)
	require.NoError(t, err)

	return raw
}

func TestForgingSessionRewritesOnlySignatureRequests(t *testing.T) {
	rec := &recordingSession{}
	s := &forgingSession{Session: rec, forge: func([]byte) ([]byte, error) { return []byte("forged"), nil }}

	request := envelope(t, ttx.TypeSignatureRequest, &ttx.SignatureRequest{TX: []byte("honest"), Signer: view.Identity("bob")})
	require.NoError(t, s.Send(t.Context(), request))
	var got ttx.SignatureRequest
	require.NoError(t, jsession.UnwrapBody(rec.sent[0], ttx.TypeSignatureRequest, &got))
	require.Equal(t, []byte("forged"), got.TX)
	require.Equal(t, view.Identity("bob"), got.Signer, "the signer is untouched")

	// any other message, and bytes that are not an envelope, go through unchanged
	other := envelope(t, ttx.TypeTransaction, &ttx.TransactionPayload{Raw: []byte("honest")})
	require.NoError(t, s.Send(t.Context(), other))
	require.NoError(t, s.Send(t.Context(), []byte("not an envelope")))
	require.Equal(t, other, rec.sent[1])
	require.Equal(t, []byte("not an envelope"), rec.sent[2])
}
