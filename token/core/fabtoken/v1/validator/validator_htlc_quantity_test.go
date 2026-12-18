/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package validator_test

import (
	"bytes"
	"context"
	"crypto"
	"encoding/json"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/mock"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/actions"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/validator"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	"github.com/LFDT-Panurus/panurus/token/services/interop/encoding"
	"github.com/LFDT-Panurus/panurus/token/services/interop/htlc"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/keys"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// htlcQuantityEnv runs the real fabtoken validator pipeline (VerifyTokenRequestFromRaw) on HTLC
// transfers. Only signature verification is mocked.
type htlcQuantityEnv struct {
	pp        *setup.PublicParams
	v         *validator.Validator
	alice     driver.Identity
	bob       driver.Identity
	preimage  []byte
	image     []byte
	htlcOwner driver.Identity
}

// newHTLCQuantityEnv returns an environment whose script expires at deadline.
func newHTLCQuantityEnv(tb testing.TB, deadline time.Time) *htlcQuantityEnv {
	tb.Helper()
	pp, err := setup.Setup(64)
	require.NoError(tb, err)
	des := &mock.Deserializer{}
	des.GetOwnerVerifierReturns(&mock.Verifier{}, nil)
	des.GetIssuerVerifierReturns(&mock.Verifier{}, nil)
	v := validator.NewValidator(logging.MustGetLogger("test"), pp, des, utils.DefaultResourceLimits(), nil, nil, nil)

	alice, err := identity.WrapWithType(x509.IdentityType, []byte("alice"))
	require.NoError(tb, err)
	bob, err := identity.WrapWithType(x509.IdentityType, []byte("bob"))
	require.NoError(tb, err)

	preimage := []byte("the secret pre-image")
	hi := htlc.HashInfo{HashFunc: crypto.SHA256, HashEncoding: encoding.Base64}
	image, err := hi.Image(preimage)
	require.NoError(tb, err)
	hi.Hash = image
	scriptBytes, err := json.Marshal(&htlc.Script{
		Sender:    view.Identity(alice),
		Recipient: view.Identity(bob),
		Deadline:  deadline,
		HashInfo:  hi,
	})
	require.NoError(tb, err)
	htlcOwner, err := identity.WrapWithType(htlc.ScriptType, scriptBytes)
	require.NoError(tb, err)

	return &htlcQuantityEnv{pp: pp, v: v, alice: alice, bob: bob, preimage: preimage, image: image, htlcOwner: htlcOwner}
}

func (e *htlcQuantityEnv) verify(tb testing.TB, ta *actions.TransferAction, sigs ...[]byte) error {
	tb.Helper()
	raw, err := ta.Serialize()
	require.NoError(tb, err)
	tr := &driver.TokenRequest{Actions: []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_TRANSFER, Raw: raw}}}
	for _, s := range sigs {
		tr.Signatures = append(tr.Signatures, &driver.RequestSignature{Action: &driver.ActionSignature{Signature: s}})
	}
	rawTR, err := tr.Bytes()
	require.NoError(tb, err)
	_, _, err = e.v.VerifyTokenRequestFromRaw(context.Background(), nil, "an_anchor", rawTR)

	return err
}

func (e *htlcQuantityEnv) claimSig(tb testing.TB) []byte {
	tb.Helper()
	b, err := json.Marshal(&htlc.ClaimSignature{Preimage: e.preimage, RecipientSignature: []byte("bob-sig")})
	require.NoError(tb, err)

	return b
}

// locked is the token on the ledger: owned by the script, quantity spelled as the locker wrote it.
func (e *htlcQuantityEnv) locked(quantity string) *actions.Output {
	return &actions.Output{Owner: e.htlcOwner, Type: "USD", Quantity: quantity}
}

func (e *htlcQuantityEnv) claim(in *actions.Output, outQuantity string) *actions.TransferAction {
	return &actions.TransferAction{
		Inputs:   []*actions.TransferActionInput{{ID: &token.ID{TxId: "lock-tx", Index: 0}, Input: in}},
		Outputs:  []*actions.Output{{Owner: e.bob, Type: in.Type, Quantity: outQuantity}},
		Metadata: map[string][]byte{htlc.ClaimKey(e.image): e.preimage},
	}
}

func (e *htlcQuantityEnv) reclaim(in *actions.Output, outQuantity string) *actions.TransferAction {
	return &actions.TransferAction{
		Inputs:  []*actions.TransferActionInput{{ID: &token.ID{TxId: "lock-tx", Index: 0}, Input: in}},
		Outputs: []*actions.Output{{Owner: e.alice, Type: in.Type, Quantity: outQuantity}},
	}
}

// lockSpellings are spellings of 100 that token.ToQuantity accepts.
var lockSpellings100 = []string{"0x64", "100", "0X64", "0x0064", "0144", "0o144", "0b1100100", "1_00", "+100"}

// TestHTLCClaimReclaimIgnoresQuantitySpelling checks that the SDK's claim and reclaim (output
// spelled as UInt64Quantity.Hex(), i.e. "0x64") are valid for a lock written in any spelling.
func TestHTLCClaimReclaimIgnoresQuantitySpelling(t *testing.T) {
	sdkSpelling := token.NewQuantityFromUInt64(100).Hex()
	require.Equal(t, "0x64", sdkSpelling)

	for _, lockQ := range lockSpellings100 {
		t.Run("claim/"+lockQ, func(t *testing.T) {
			e := newHTLCQuantityEnv(t, time.Now().Add(time.Hour))
			in := e.locked(lockQ)
			require.NoError(t, e.verify(t, e.claim(in, sdkSpelling), e.claimSig(t)), "SDK-spelled claim")
			require.NoError(t, e.verify(t, e.claim(in, lockQ), e.claimSig(t)), "same-spelled claim")
		})
		t.Run("reclaim/"+lockQ, func(t *testing.T) {
			e := newHTLCQuantityEnv(t, time.Now().Add(-time.Hour))
			in := e.locked(lockQ)
			require.NoError(t, e.verify(t, e.reclaim(in, sdkSpelling), []byte("alice-sig")), "SDK-spelled reclaim")
			require.NoError(t, e.verify(t, e.reclaim(in, lockQ), []byte("alice-sig")), "same-spelled reclaim")
		})
	}
}

// TestHTLCClaimReclaimQuantityValueIsEnforced checks that comparing values does not let a claim or
// a reclaim change the value, and that unparsable quantities are rejected.
func TestHTLCClaimReclaimQuantityValueIsEnforced(t *testing.T) {
	tests := []struct {
		name    string
		in, out string
		errMsg  string
	}{
		{name: "different value, other spelling", in: "0100", out: "0x64", errMsg: "does not match output sum"}, // 64 vs 100
		{name: "different value, same spelling base", in: "0x64", out: "0x65", errMsg: "does not match output sum"},
		{name: "zero output", in: "0x64", out: "0", errMsg: "does not match output sum"},
		{name: "unparsable output", in: "0x64", out: "abc", errMsg: "failed parsing quantity"},
		{name: "unparsable input", in: "abc", out: "0x64", errMsg: "failed parsing quantity"},
		{name: "output over precision", in: "0x64", out: "0x10000000000000000", errMsg: "failed parsing quantity"},
		{name: "input over precision", in: "0x10000000000000000", out: "0x64", errMsg: "failed parsing quantity"},
		{name: "padded output", in: "0x64", out: " 0x64", errMsg: "failed parsing quantity"},
		{name: "empty output", in: "0x64", out: "", errMsg: "quantity"},
	}
	for _, tt := range tests {
		t.Run("claim/"+tt.name, func(t *testing.T) {
			e := newHTLCQuantityEnv(t, time.Now().Add(time.Hour))
			err := e.verify(t, e.claim(e.locked(tt.in), tt.out), e.claimSig(t))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMsg)
		})
		t.Run("reclaim/"+tt.name, func(t *testing.T) {
			e := newHTLCQuantityEnv(t, time.Now().Add(-time.Hour))
			err := e.verify(t, e.reclaim(e.locked(tt.in), tt.out), []byte("alice-sig"))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errMsg)
		})
	}
}

// TestTransferHTLCValidateRejectsUnparsableQuantity calls the HTLC check on its own, where the
// balance check has not already rejected the quantity.
func TestTransferHTLCValidateRejectsUnparsableQuantity(t *testing.T) {
	e := newHTLCQuantityEnv(t, time.Now().Add(time.Hour))
	for _, tt := range []struct{ in, out, errMsg string }{
		{in: "abc", out: "0x64", errMsg: "failed parsing input quantity"},
		{in: "0x64", out: "abc", errMsg: "failed parsing output quantity"},
		{in: "0x64", out: "0x10000000000000000", errMsg: "failed parsing output quantity"},
	} {
		c := &validator.Context{
			PP:              e.pp,
			TransferAction:  e.claim(e.locked(tt.in), tt.out),
			InputTokens:     []*actions.Output{e.locked(tt.in)},
			Signatures:      [][]byte{e.claimSig(t)},
			MetadataCounter: make(map[string]int),
		}
		err := validator.TransferHTLCValidate(context.Background(), c)
		require.Error(t, err)
		assert.Contains(t, err.Error(), tt.errMsg)
	}
}

// TestHTLCLockQuantitySpellingAndInputBinding documents two facts the fix relies on: a lock
// output may be spelled in any form (the value is checked by the balance validator), and the spent
// input cannot be respelled by the claimer because the ledger key binds the stored bytes.
func TestHTLCLockQuantitySpellingAndInputBinding(t *testing.T) {
	e := newHTLCQuantityEnv(t, time.Now().Add(time.Hour))

	in := &actions.Output{Owner: e.alice, Type: "USD", Quantity: token.NewQuantityFromUInt64(100).Hex()}
	lock := &actions.TransferAction{
		Inputs:   []*actions.TransferActionInput{{ID: &token.ID{TxId: "issue-tx", Index: 0}, Input: in}},
		Outputs:  []*actions.Output{e.locked("100")},
		Metadata: map[string][]byte{htlc.LockKey(e.image): htlc.LockValue(e.image)},
	}
	require.NoError(t, e.verify(t, lock, []byte("alice-sig")), "a lock spelled in decimal is valid")

	// a lock that changes the value is still rejected
	lock.Outputs = []*actions.Output{e.locked("101")}
	require.Error(t, e.verify(t, lock, []byte("alice-sig")))

	// the ledger key of the spent output depends on the stored spelling
	stored, err := e.locked("100").Serialize()
	require.NoError(t, err)
	respelled, err := e.locked("0x64").Serialize()
	require.NoError(t, err)
	require.False(t, bytes.Equal(stored, respelled))
	kt := &keys.Translator{}
	k1, err := kt.CreateOutputSNKey("lock-tx", 0, stored)
	require.NoError(t, err)
	k2, err := kt.CreateOutputSNKey("lock-tx", 0, respelled)
	require.NoError(t, err)
	require.NotEqual(t, k1, k2)
}

// FuzzHTLCQuantityComparison checks that TransferHTLCValidate accepts a claim exactly when both
// quantities parse and have the same value, whatever their spelling.
func FuzzHTLCQuantityComparison(f *testing.F) {
	for _, s := range [][2]string{
		{"0x64", "0x64"}, {"100", "0x64"}, {"0144", "100"}, {"0b1100100", "1_00"}, {"0x64", "0x65"},
		{"", ""}, {"0x", "0x"}, {"-0", "0"}, {"0x10000000000000000", "0x10000000000000000"}, {"1e2", "100"},
		{"\x00", "100"}, {" 100", "100"},
	} {
		f.Add(s[0], s[1])
	}

	pp := &setup.PublicParams{QuantityPrecision: 64}
	now := time.Now()
	ctx := htlc.WithValidationTime(context.Background(), now)
	env := newHTLCQuantityEnv(f, now.Add(time.Hour))
	f.Fuzz(func(t *testing.T, inQ, outQ string) {
		ta := env.claim(env.locked(inQ), outQ)
		c := &validator.Context{
			PP:              pp,
			TransferAction:  ta,
			InputTokens:     []*actions.Output{env.locked(inQ)},
			Signatures:      [][]byte{env.claimSig(t)},
			MetadataCounter: make(map[string]int),
		}
		err := validator.TransferHTLCValidate(ctx, c)

		a, aErr := token.ToQuantity(inQ, 64)
		b, bErr := token.ToQuantity(outQ, 64)
		want := aErr == nil && bErr == nil && a.ToBigInt().Cmp(b.ToBigInt()) == 0
		if want {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	})
}
