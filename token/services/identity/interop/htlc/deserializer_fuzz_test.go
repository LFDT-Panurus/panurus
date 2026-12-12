/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package htlc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/deserializer"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/interop/htlc"
	interop "github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

func FuzzAuditDeserializerDeserializeAuditInfoNoPanic(f *testing.F) {
	e := deserializer.NewEIDRHDeserializer()
	e.AddDeserializer(htlc.ScriptType, htlc.NewAuditDeserializer(e))

	sRaw, _ := json.Marshal(&interop.Script{Sender: view.Identity("s"), Recipient: view.Identity("r")})
	siRaw, _ := json.Marshal(&htlc.ScriptInfo{Sender: []byte("sa"), Recipient: []byte("ra")})
	f.Add([]byte{}, []byte{})
	f.Add(sRaw, siRaw)
	f.Add([]byte("{"), []byte("}"))

	f.Fuzz(func(t *testing.T, rawID, rawAI []byte) {
		if len(rawID) > maxFuzzHTLCBytes || len(rawAI) > maxFuzzHTLCBytes {
			return
		}
		ctx := idriver.WithIdentityNestingLimits(context.Background(), 4, 8)
		_, _ = htlc.NewAuditDeserializer(e).DeserializeAuditInfo(ctx, rawID, rawAI)
	})
}

func FuzzTypedIdentityDeserializerNoPanic(f *testing.F) {
	mux := deserializer.NewTypedVerifierDeserializerMultiplex()
	d := htlc.NewTypedIdentityDeserializer(mux)
	mux.AddTypedVerifierDeserializer(htlc.ScriptType, d)

	sRaw, _ := json.Marshal(&interop.Script{Sender: view.Identity("s"), Recipient: view.Identity("r")})
	siRaw, _ := json.Marshal(&htlc.ScriptInfo{Sender: []byte("sa"), Recipient: []byte("ra")})
	f.Add([]byte{}, []byte{})
	f.Add(sRaw, siRaw)
	f.Add([]byte("garbage"), []byte("garbage"))

	f.Fuzz(func(t *testing.T, rawID, rawAI []byte) {
		if len(rawID) > maxFuzzHTLCBytes || len(rawAI) > maxFuzzHTLCBytes {
			return
		}
		ctx := idriver.WithIdentityNestingLimits(context.Background(), 4, 8)
		_, _ = d.DeserializeVerifier(ctx, htlc.ScriptType, rawID)
		_, _ = d.Recipients(rawID, htlc.ScriptType, rawID)
		wrapped, err := identity.WrapWithType(htlc.ScriptType, rawID)
		if err == nil {
			if m, err := d.GetAuditInfoMatcher(ctx, wrapped, rawAI); err == nil && m != nil {
				_ = m.Match(ctx, rawID)
			}
		}
		si := &htlc.ScriptInfo{}
		_ = si.Unmarshal(rawAI)
	})
}
