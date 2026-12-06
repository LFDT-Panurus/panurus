/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx_test

import (
	"context"
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	driver_mock "github.com/LFDT-Panurus/panurus/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	endpointmock "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint/mock"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExchangeRecipientIdentitiesView_Remote(t *testing.T) {
	localIdentity := driver.Identity("local-identity")
	remoteIdentity := driver.Identity("remote-identity")

	run := func(t *testing.T, reply driver.Identity) (*driver_mock.Verifier, *endpointmock.BindingStore, error) {
		t.Helper()

		wallet := &driver_mock.OwnerWallet{}
		wallet.GetRecipientDataReturns(&driver.RecipientData{Identity: localIdentity, AuditInfo: []byte("audit")}, nil)
		signer := &driver_mock.Signer{}
		signer.SignReturns([]byte("sig"), nil)
		wallet.GetSignerReturns(signer, nil)
		ws := &driver_mock.WalletService{}
		ws.OwnerWalletCalls(func(_ context.Context, id driver.WalletLookupID) (driver.OwnerWallet, error) {
			if id == "local-wallet" {
				return wallet, nil
			}

			return nil, errors.New("not local")
		})

		verifier := &driver_mock.Verifier{}
		des := &driver_mock.Deserializer{}
		des.GetOwnerVerifierReturns(verifier, nil)
		store := &endpointmock.BindingStore{}

		ctx, session := newWithdrawalCallTestContext(t, withdrawalCallTestInput{WalletService: ws, Deserializer: des, BindingStore: store})
		ch := make(chan *view.Message, 1)
		ch <- withdrawalEnvelope(t, ttx.TypeExchangeRecipientResp, &ttx.ExchangeRecipientResponse{
			RecipientData: &ttx.RecipientData{Identity: reply, AuditInfo: []byte("audit")},
			Signature:     []byte("reply-sig"),
		})
		session.ReceiveReturns(ch)

		_, err := (&ttx.ExchangeRecipientIdentitiesView{TMSID: token.TMSID{}, Wallet: "local-wallet", Other: view.Identity("remote-party")}).Call(ctx)

		return verifier, store, err
	}

	t.Run("verifies the reply bound to direction and nodes, binds to the peer node", func(t *testing.T) {
		verifier, store, err := run(t, remoteIdentity)
		require.NoError(t, err)

		require.Equal(t, 1, verifier.VerifyCallCount())
		message, _ := verifier.VerifyArgsForCall(0)
		assert.Contains(t, string(message), "panurus/ttx/recipient/v1/exchange-reply")
		assert.Contains(t, string(message), "issuer_node", "signer node is the peer node")
		assert.Contains(t, string(message), "me_node", "verifier node is this node")

		require.GreaterOrEqual(t, store.ReplaceBindingCallCount(), 1)
		_, longTerm, ephemeral := store.ReplaceBindingArgsForCall(0)
		assert.Equal(t, view.Identity("issuer_node"), longTerm)
		assert.Equal(t, view.Identity(remoteIdentity), ephemeral)
	})

	t.Run("rejects a reply echoing the initiator's own identity", func(t *testing.T) {
		verifier, store, err := run(t, localIdentity)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "echoed")
		assert.Zero(t, verifier.VerifyCallCount())
		assert.Zero(t, store.ReplaceBindingCallCount())
	})
}
