/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"bytes"
	"encoding/asn1"
	"reflect"
	"strings"
	"testing"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

func TestMarshalUnmarshalJSON(t *testing.T) {
	type foo struct {
		A string
		B int
	}
	in := &foo{A: "hello", B: 42}
	b, err := Marshal(in)
	if err != nil {
		t.Fatalf("Marshal error: %v", err)
	}
	var out foo
	if err := Unmarshal(b, &out); err != nil {
		t.Fatalf("Unmarshal error: %v", err)
	}
	if !reflect.DeepEqual(in, &out) {
		t.Fatalf("expected %+v, got %+v", in, &out)
	}
}

func TestMarshalMetaUnmarshalMeta(t *testing.T) {
	m := map[string][]byte{
		"b": []byte("2"),
		"a": []byte("1"),
	}
	r, err := MarshalMeta(m)
	if err != nil {
		t.Fatalf("MarshalMeta error: %v", err)
	}
	got, err := UnmarshalMeta(r)
	if err != nil {
		t.Fatalf("UnmarshalMeta error: %v", err)
	}
	if !reflect.DeepEqual(m, got) {
		t.Fatalf("expected %+v, got %+v", m, got)
	}
}

func TestUnmarshalMetaRejectsMalformedCardinalityWithoutPanicking(t *testing.T) {
	raw, err := asn1.Marshal(metaSer{Keys: []string{"first", "second"}, Vals: [][]byte{[]byte("one")}})
	if err != nil {
		t.Fatalf("failed preparing malformed metadata: %v", err)
	}

	_, err = UnmarshalMeta(raw)
	if err == nil || !strings.Contains(err.Error(), "key/value count mismatch") {
		t.Fatalf("expected cardinality error, got %v", err)
	}
}

func TestUnmarshalMetaRejectsDuplicateKeys(t *testing.T) {
	raw, err := asn1.Marshal(metaSer{Keys: []string{"duplicate", "duplicate"}, Vals: [][]byte{[]byte("one"), []byte("two")}})
	if err != nil {
		t.Fatalf("failed preparing duplicate metadata: %v", err)
	}

	_, err = UnmarshalMeta(raw)
	if err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("expected duplicate-key error, got %v", err)
	}
}

func TestUnmarshalMetaRejectsTrailingData(t *testing.T) {
	raw, err := MarshalMeta(map[string][]byte{"key": []byte("value")})
	if err != nil {
		t.Fatalf("failed preparing metadata: %v", err)
	}
	raw = append(raw, 0, 1, 2)

	_, err = UnmarshalMeta(raw)
	if err == nil || !strings.Contains(err.Error(), "trailing data") {
		t.Fatalf("expected trailing-data error, got %v", err)
	}
}

func FuzzUnmarshalMetaNeverPanics(f *testing.F) {
	valid, err := MarshalMeta(map[string][]byte{"key": []byte("value")})
	if err != nil {
		f.Fatalf("failed preparing valid seed: %v", err)
	}
	mismatched, err := asn1.Marshal(metaSer{Keys: []string{"first", "second"}, Vals: [][]byte{[]byte("one")}})
	if err != nil {
		f.Fatalf("failed preparing malformed seed: %v", err)
	}
	f.Add(valid)
	f.Add(mismatched)
	f.Add([]byte{0, 1, 2, 3})

	f.Fuzz(func(t *testing.T, raw []byte) {
		metadata, err := UnmarshalMeta(raw)
		if err != nil {
			return
		}
		roundTrip, err := MarshalMeta(metadata)
		if err != nil {
			t.Fatalf("accepted metadata could not be marshalled: %v", err)
		}
		decoded, err := UnmarshalMeta(roundTrip)
		if err != nil {
			t.Fatalf("accepted metadata failed round trip: %v", err)
		}
		if !reflect.DeepEqual(metadata, decoded) {
			t.Fatalf("metadata changed across round trip: %v != %v", metadata, decoded)
		}
	})
}

func TestTransactionMarshalUnmarshalRoundtrip(t *testing.T) {
	// build a minimal transaction
	tx := &Transaction{
		Payload: &Payload{
			TxID: network.TxID{Nonce: []byte{1, 2, 3}, Creator: []byte{9, 8}},
			ID:   "tx-123",
			// set tmsID in payload
			tmsID:        token.TMSID{Network: "net1", Channel: "ch1", Namespace: "ns1"},
			Signer:       nil,
			Transient:    map[string][]byte{"k": []byte("v")},
			TokenRequest: nil,
			Envelope:     nil,
		},
	}

	// marshal
	raw, err := marshal(t.Context(), tx)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	// prepare payload to unmarshal into; provide a non-nil Envelope to avoid calling getNetwork
	p := &Payload{
		Transient:    map[string][]byte{},
		TokenRequest: token.NewRequest(nil, ""),
		Envelope:     &network.Envelope{},
	}

	// call unmarshal with a getNetwork func that should not be invoked
	badGetNetwork := func(network string, channel string) (dep.Network, error) {
		t.Fatalf("getNetwork should not be called")

		return nil, nil
	}

	if err := unmarshal(badGetNetwork, p, raw); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	// verify fields
	if !reflect.DeepEqual(p.TxID.Nonce, tx.TxID.Nonce) {
		t.Fatalf("nonce mismatch: expected %v got %v", tx.TxID.Nonce, p.TxID.Nonce)
	}
	if !reflect.DeepEqual(p.TxID.Creator, tx.TxID.Creator) {
		t.Fatalf("creator mismatch: expected %v got %v", tx.TxID.Creator, p.TxID.Creator)
	}
	if p.ID != tx.ID() {
		t.Fatalf("id mismatch: expected %s got %s", tx.ID(), p.ID)
	}
	if p.tmsID.Network != tx.tmsID.Network || p.tmsID.Channel != tx.tmsID.Channel || p.tmsID.Namespace != tx.tmsID.Namespace {
		t.Fatalf("tmsID mismatch: expected %+v got %+v", tx.tmsID, p.tmsID)
	}
	if !reflect.DeepEqual(p.Transient, tx.Transient) {
		t.Fatalf("transient mismatch: expected %+v got %+v", tx.Transient, p.Transient)
	}
}

func TestUnmarshal_ErrorCases(t *testing.T) {
	// helper to marshal TransactionSer
	m := func(s TransactionSer) []byte {
		b, err := asn1.Marshal(s)
		if err != nil {
			t.Fatalf("failed preparing test data: %v", err)
		}

		return b
	}

	// case: missing network
	{
		ser := TransactionSer{Network: "", Namespace: "ns"}
		raw := m(ser)
		p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, ""), Envelope: &network.Envelope{}}
		if err := unmarshal(func(network, channel string) (dep.Network, error) { return nil, nil }, p, raw); !errors.Is(err, ErrNetworkNotSet) {
			t.Fatalf("expected ErrNetworkNotSet, got %v", err)
		}
	}

	// case: missing namespace
	{
		ser := TransactionSer{Network: "net", Namespace: ""}
		raw := m(ser)
		p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, ""), Envelope: &network.Envelope{}}
		if err := unmarshal(func(network, channel string) (dep.Network, error) { return nil, nil }, p, raw); !errors.Is(err, ErrNamespaceNotSet) {
			t.Fatalf("expected ErrNamespaceNotSet, got %v", err)
		}
	}

	// case: invalid transient raw
	{
		ser := TransactionSer{Network: "net", Namespace: "ns", Transient: []byte{1, 2, 3}}
		raw := m(ser)
		p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, ""), Envelope: &network.Envelope{}}
		err := unmarshal(func(network, channel string) (dep.Network, error) { return nil, nil }, p, raw)
		if err == nil || !strings.Contains(err.Error(), "failed unmarshalling transient") {
			t.Fatalf("expected transient unmarshal error, got %v", err)
		}
	}

	// case: trailing transaction data
	{
		ser := TransactionSer{Network: "net", Namespace: "ns"}
		raw := append(m(ser), 1, 2, 3)
		p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, ""), Envelope: &network.Envelope{}}
		err := unmarshal(func(network, channel string) (dep.Network, error) { return nil, nil }, p, raw)
		if err == nil || !strings.Contains(err.Error(), "trailing data") {
			t.Fatalf("expected trailing-data error, got %v", err)
		}
	}

	// case: malformed transaction does not echo attacker-controlled bytes
	{
		raw := []byte("attacker-controlled-log-injection")
		p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, ""), Envelope: &network.Envelope{}}
		err := unmarshal(func(network, channel string) (dep.Network, error) { return nil, nil }, p, raw)
		if err == nil {
			t.Fatal("expected malformed transaction error")
		}
		if bytes.Contains([]byte(err.Error()), raw) {
			t.Fatalf("error leaked attacker-controlled raw transaction: %v", err)
		}
	}

	// case: invalid token request raw
	{
		ser := TransactionSer{Network: "net", Namespace: "ns", TokenRequest: []byte{1, 2, 3}}
		raw := m(ser)
		p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, ""), Envelope: &network.Envelope{}}
		err := unmarshal(func(network, channel string) (dep.Network, error) { return nil, nil }, p, raw)
		if err == nil || !strings.Contains(err.Error(), "failed unmarshalling token request") {
			t.Fatalf("expected token request unmarshal error, got %v", err)
		}
	}

	// case: getNetwork returns error
	{
		ser := TransactionSer{Network: "net", Namespace: "ns", Envelope: []byte("env")}
		raw := m(ser)
		p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, ""), Envelope: nil}
		expErr := errors.New("no network")
		err := unmarshal(func(network, channel string) (dep.Network, error) { return nil, expErr }, p, raw)
		if err == nil || !strings.Contains(err.Error(), "no network") {
			t.Fatalf("expected getNetwork error propagated, got %v", err)
		}
	}
}

func TestMarshal_ErrorCases(t *testing.T) {
	// case: empty network -> ErrNetworkNotSet
	{
		tx := &Transaction{
			Payload: &Payload{
				tmsID: token.TMSID{Network: "", Channel: "ch1", Namespace: "ns1"},
			},
		}
		if _, err := marshal(t.Context(), tx); !errors.Is(err, ErrNetworkNotSet) {
			t.Fatalf("expected ErrNetworkNotSet, got %v", err)
		}
	}

	// case: empty namespace -> ErrNamespaceNotSet
	{
		tx := &Transaction{
			Payload: &Payload{
				tmsID: token.TMSID{Network: "net1", Channel: "ch1", Namespace: ""},
			},
		}
		if _, err := marshal(t.Context(), tx); !errors.Is(err, ErrNamespaceNotSet) {
			t.Fatalf("expected ErrNamespaceNotSet, got %v", err)
		}
	}
}

func TestUnmarshalBoundsTheNonce(t *testing.T) {
	getNetwork := func(string, string) (dep.Network, error) {
		return nil, errors.New("reached the network lookup")
	}
	for _, tc := range []struct {
		name    string
		nonce   []byte
		tooLong bool
	}{
		{"default size", make([]byte, NonceSize), false},
		{"at the cap", make([]byte, maxNonceSize), false},
		{"over the cap", make([]byte, maxNonceSize+1), true},
		{"large", make([]byte, 1<<10), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := asn1.Marshal(TransactionSer{Nonce: tc.nonce, Network: "net", Namespace: "ns"})
			require.NoError(t, err)
			p := &Payload{Transient: map[string][]byte{}, TokenRequest: token.NewRequest(nil, "")}
			err = unmarshal(getNetwork, p, raw)
			if tc.tooLong {
				require.ErrorContains(t, err, "nonce too long")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
