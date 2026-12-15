/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"encoding/asn1"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/LFDT-Panurus/panurus/token/services/network/mocks"
	"github.com/stretchr/testify/require"
)

// envelopeNetwork is a dep.Network that only hands out an envelope.
type envelopeNetwork struct {
	dep.Network
	envelope *network.Envelope
}

func (n envelopeNetwork) NewEnvelope() *network.Envelope { return n.envelope }

// FuzzUnmarshalTransactionNeverPanics feeds peer-supplied bytes to the transaction unmarshal
// that every responder runs on a received transaction (see NewTransactionFromBytes and the
// collect-actions reply). It must not panic, must report exactly the fields of the ASN.1
// structure when it accepts the input, and must reject trailing data.
func FuzzUnmarshalTransactionNeverPanics(f *testing.F) {
	trRaw, err := token.NewRequest(nil, "tx-1").Bytes()
	require.NoError(f, err)
	withActions := token.NewRequest(nil, "tx-1")
	withActions.Actions.Actions = []*driver.TypedAction{{Type: request.ActionType_ACTION_TYPE_ISSUE, Raw: []byte("issue")}}
	trWithActionsRaw, err := withActions.Bytes()
	require.NoError(f, err)
	meta, err := MarshalMeta(map[string][]byte{"k": []byte("v")})
	require.NoError(f, err)

	full := TransactionSer{
		Nonce: []byte{1, 2, 3}, Creator: []byte{9, 8}, ID: "tx-1",
		Network: "net", Channel: "ch", Namespace: "ns", Signer: []byte("signer"),
		Transient: meta, TokenRequest: trWithActionsRaw, Envelope: []byte("envelope"),
	}
	seeds := []TransactionSer{
		full,
		{Network: "net", Namespace: "ns"},
		{Network: "net", Namespace: "ns", TokenRequest: trRaw},
		{Network: "", Namespace: "ns"},
		{Network: "net", Namespace: ""},
		{Network: "net", Namespace: "ns", Transient: []byte{1, 2, 3}},
		{Network: "net", Namespace: "ns", TokenRequest: []byte{1, 2, 3}},
		{Network: "net", Namespace: "ns", Nonce: make([]byte, maxNonceSize+1)},
	}
	for _, s := range seeds {
		raw, err := asn1.Marshal(s)
		require.NoError(f, err)
		f.Add(raw)
	}
	validRaw, err := asn1.Marshal(full)
	require.NoError(f, err)
	f.Add(validRaw[:len(validRaw)/2])
	f.Add(append(append([]byte{}, validRaw...), 0, 1, 2))
	f.Add([]byte{})
	f.Add([]byte{0x30, 0x80})
	f.Add([]byte("not asn1"))

	getNetwork := func(string, string) (dep.Network, error) {
		driverNetwork := &mocks.Network{}
		driverNetwork.NewEnvelopeReturns(&mocks.Envelope{})

		return envelopeNetwork{envelope: network.NewNetwork(driverNetwork, nil).NewEnvelope()}, nil
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		p := &Payload{
			Transient:    map[string][]byte{},
			TokenRequest: token.NewRequest(nil, ""),
		}
		if err := unmarshal(getNetwork, p, raw); err != nil {
			return
		}

		var ser TransactionSer
		rest, err := asn1.Unmarshal(raw, &ser)
		require.NoError(t, err)
		require.Empty(t, rest)
		require.NotEmpty(t, ser.Network)
		require.NotEmpty(t, ser.Namespace)
		require.Equal(t, token.TMSID{Network: ser.Network, Channel: ser.Channel, Namespace: ser.Namespace}, p.tmsID)
		require.Equal(t, ser.ID, p.ID)
		require.Equal(t, ser.Nonce, p.TxID.Nonce)
		require.Equal(t, ser.Creator, p.TxID.Creator)
		require.Equal(t, ser.Signer, []byte(p.Signer))
		require.NotNil(t, p.Transient)
		if len(ser.Envelope) != 0 {
			require.NotNil(t, p.Envelope)
		} else {
			require.Nil(t, p.Envelope)
		}
	})
}
