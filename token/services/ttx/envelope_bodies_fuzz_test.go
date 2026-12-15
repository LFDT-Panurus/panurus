/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	ttxboolpolicy "github.com/LFDT-Panurus/panurus/token/services/ttx/boolpolicy"
	ttxmultisig "github.com/LFDT-Panurus/panurus/token/services/ttx/multisig"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/require"
)

// bodyCase pairs a ttx message type with the body type a receiver decodes it into.
type bodyCase struct {
	msgType string
	newBody func() any
	sample  any
}

// bodyCases lists every peer-facing ttx message type and its body.
func bodyCases() []bodyCase {
	rd := &ttx.RecipientData{Identity: token.Identity("id"), AuditInfo: []byte("audit"), TokenMetadata: []byte("meta"), TokenMetadataAuditInfo: []byte("mai")}
	proofs := []ttx.SlotProof{{Local: true, WalletID: []byte("w"), Nonce: []byte("n"), SessionID: "s", ContextID: "c", Signature: []byte("sig")}}
	nodes, recipients := []view.Identity{[]byte("n")}, []token.Identity{[]byte("r")}
	tmsID := token.TMSID{Network: "net", Channel: "ch", Namespace: "ns"}
	unspent := &token2.UnspentToken{Id: token2.ID{TxId: "tx", Index: 1}, Owner: token.Identity("o"), Type: "TOK", Quantity: "0x10"}

	return []bodyCase{
		{ttx.TypeTransaction, func() any { return &ttx.TransactionPayload{} }, &ttx.TransactionPayload{Raw: []byte("raw")}},
		{ttx.TypeTransactionResponse, func() any { return &ttx.TransactionPayload{} }, &ttx.TransactionPayload{Raw: []byte("raw")}},
		{ttx.TypeSignatureRequest, func() any { return &ttx.SignatureRequest{} }, &ttx.SignatureRequest{TX: []byte("tx"), Signer: []byte("signer")}},
		{ttx.TypeSignature, func() any { return &ttx.SignaturePayload{} }, &ttx.SignaturePayload{Signature: []byte("sig")}},
		{ttx.TypeActions, func() any { return &ttx.Actions{} }, &ttx.Actions{Transfers: []*ttx.ActionTransfer{{From: []byte("a"), Type: "TOK", Amount: 3, Recipient: []byte("b")}}}},
		{ttx.TypeActionTransfer, func() any { return &ttx.ActionTransfer{} }, &ttx.ActionTransfer{From: []byte("a"), Type: "TOK", Amount: 3, Recipient: []byte("b")}},
		{ttx.TypeRecipientRequest, func() any { return &ttx.RecipientRequest{} }, &ttx.RecipientRequest{TMSID: tmsID, WalletID: []byte("w"), RecipientData: rd, MultiSig: true, Policy: "$0 AND $1", Nonce: []byte("n")}},
		{ttx.TypeRecipientResponse, func() any { return &ttx.RecipientResponse{} }, &ttx.RecipientResponse{RecipientData: rd, Signature: []byte("sig")}},
		{ttx.TypeExchangeRecipientRequest, func() any { return &ttx.ExchangeRecipientRequest{} }, &ttx.ExchangeRecipientRequest{TMSID: tmsID, WalletID: []byte("w"), RecipientData: rd, Nonce: []byte("n"), Signature: []byte("sig")}},
		{ttx.TypeExchangeRecipientResp, func() any { return &ttx.ExchangeRecipientResponse{} }, &ttx.ExchangeRecipientResponse{RecipientData: rd, Signature: []byte("sig")}},
		{ttx.TypeMultisigRecipientData, func() any { return &ttx.MultisigRecipientData{} }, &ttx.MultisigRecipientData{RecipientData: rd, Nodes: nodes, Recipients: recipients, Proofs: proofs}},
		{ttx.TypePolicyRecipientData, func() any { return &ttx.PolicyRecipientData{} }, &ttx.PolicyRecipientData{RecipientData: rd, Nodes: nodes, Recipients: recipients, Policy: "$0 OR $1", Proofs: proofs}},
		{ttx.TypeWithdrawalRequest, func() any { return &ttx.WithdrawalRequest{} }, &ttx.WithdrawalRequest{TMSID: tmsID, RecipientData: *rd, TokenType: "TOK", Amount: 5, NotAnonymous: true}},
		{ttx.TypeWithdrawalChallenge, func() any { return &ttx.WithdrawalChallenge{} }, &ttx.WithdrawalChallenge{Nonce: []byte("n")}},
		{ttx.TypeWithdrawalResponse, func() any { return &ttx.WithdrawalResponse{} }, &ttx.WithdrawalResponse{Signature: []byte("sig")}},
		{ttx.TypeUpgradeAgreement, func() any { return &ttx.UpgradeTokensAgreement{} }, &ttx.UpgradeTokensAgreement{Challenge: []byte("c"), TMSID: tmsID}},
		{ttx.TypeUpgradeRequest, func() any { return &ttx.UpgradeTokensRequest{} }, &ttx.UpgradeTokensRequest{TMSID: tmsID, ID: []byte("id"), RecipientData: *rd}},
		{ttx.TypeSpendRequest, func() any { return &ttxmultisig.SpendRequest{} }, &ttxmultisig.SpendRequest{Token: unspent}},
		{ttx.TypeSpendResponse, func() any { return &ttxmultisig.SpendResponse{} }, &ttxmultisig.SpendResponse{}},
		{ttx.TypeSpendRequest, func() any { return &ttxboolpolicy.SpendRequest{} }, &ttxboolpolicy.SpendRequest{Token: unspent}},
		{ttx.TypeSpendResponse, func() any { return &ttxboolpolicy.SpendResponse{} }, &ttxboolpolicy.SpendResponse{}},
		{htlc.TypeHTLCTerms, func() any { return &htlc.Terms{} }, &htlc.Terms{ReclamationDeadline: 1, TMSID1: tmsID, Type1: "A", Amount1: 1, TMSID2: tmsID, Type2: "B", Amount2: 2}},
	}
}

// FuzzEnvelopeBodiesNoPanic wraps an untrusted body in an envelope of each peer-facing ttx
// message type and decodes it with UnwrapBody, as the receivers do. Decoding must not panic.
// An accepted body must encode again, and the encoding must decode to the same value.
func FuzzEnvelopeBodiesNoPanic(f *testing.F) {
	cases := bodyCases()
	for i, c := range cases {
		body, err := json.Marshal(c.sample)
		require.NoError(f, err)
		f.Add(uint8(i), body)
		f.Add(uint8(i), body[:len(body)/2])
	}
	for _, body := range []string{``, `null`, `{}`, `[]`, `"x"`, `0`, `{"raw":5}`, `{"Amount":-1}`, `{"Amount":1e40}`, `{"Transfers":[null]}`, `{"RecipientData":{"Identity":"!!"}}`, `{"Err":"boom"}`, `{"Token":null}`} {
		for i := range cases {
			f.Add(uint8(i), []byte(body))
		}
	}

	f.Fuzz(func(t *testing.T, which uint8, body []byte) {
		c := cases[int(which)%len(cases)]

		// not necessarily valid JSON: the envelope is built by hand
		wire, err := json.Marshal(struct {
			V uint32          `json:"v"`
			T string          `json:"t"`
			B json.RawMessage `json:"b"`
		}{V: jsession.CurrentVersion, T: c.msgType, B: body})
		if err != nil {
			return // body is not valid JSON, so it cannot be embedded
		}

		dst := c.newBody()
		if err := jsession.UnwrapBody(wire, c.msgType, dst); err != nil {
			return
		}

		again, err := json.Marshal(dst)
		require.NoError(t, err)
		dst2 := c.newBody()
		require.NoError(t, json.Unmarshal(again, dst2))
		require.Equal(t, dst, dst2)
	})
}
