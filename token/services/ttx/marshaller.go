/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"encoding/asn1"
	"sort"

	"log/slog"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/json"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var (
	// ErrNetworkNotSet is returned when an unmarshalled transaction payload has an empty network name.
	ErrNetworkNotSet = errors.New("network not set")
	// ErrNamespaceNotSet is returned when an unmarshalled transaction payload has an empty namespace.
	ErrNamespaceNotSet = errors.New("namespace not set")
)

// Marshal serializes v as JSON.
func Marshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

// Unmarshal deserializes JSON-encoded data into v.
func Unmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

// MarshalMeta deterministically ASN.1-encodes a transient metadata map.
func MarshalMeta(v map[string][]byte) ([]byte, error) {
	metaSer := metaSer{
		Keys: make([]string, len(v)),
		Vals: make([][]byte, len(v)),
	}

	i := 0
	for k := range v {
		metaSer.Keys[i] = k
		i++
	}
	i = 0
	sort.Strings(metaSer.Keys)
	for _, key := range metaSer.Keys {
		metaSer.Vals[i] = v[key]
		i++
	}

	return asn1.Marshal(metaSer)
}

// UnmarshalMeta decodes an ASN.1-encoded transient metadata map, rejecting trailing bytes or duplicate keys.
func UnmarshalMeta(raw []byte) (map[string][]byte, error) {
	var metaSer metaSer
	rest, err := asn1.Unmarshal(raw, &metaSer)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.Errorf("invalid transient metadata: trailing data [%d] bytes", len(rest))
	}
	if len(metaSer.Keys) != len(metaSer.Vals) {
		return nil, errors.Errorf(
			"invalid transient metadata: key/value count mismatch [%d]!=[%d]",
			len(metaSer.Keys),
			len(metaSer.Vals),
		)
	}
	v := make(map[string][]byte, len(metaSer.Keys))
	for i, k := range metaSer.Keys {
		if _, ok := v[k]; ok {
			return nil, errors.Errorf("invalid transient metadata: duplicate key [%s]", k)
		}
		v[k] = metaSer.Vals[i]
	}

	return v, nil
}

type metaSer struct {
	Keys []string
	Vals [][]byte
}

// GetNetworkFunc resolves a network instance by network name and channel.
type GetNetworkFunc = func(network string, channel string) (dep.Network, error)

// TransactionSer is the ASN.1 wire representation of a Transaction payload.
type TransactionSer struct {
	Nonce        []byte
	Creator      []byte
	ID           string
	Network      string
	Channel      string
	Namespace    string
	Signer       []byte
	Transient    []byte
	TokenRequest []byte
	Envelope     []byte
}

// marshalTransient marshals t's transient metadata, if any.
func marshalTransient(t *Transaction) ([]byte, error) {
	if len(t.Transient) == 0 {
		return nil, nil
	}
	transientRaw, err := MarshalMeta(t.Transient)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal transient")
	}

	return transientRaw, nil
}

// marshalTokenRequest marshals t's token request, filtering its metadata down to eIDs when
// eIDs is non-empty.
func marshalTokenRequest(ctx context.Context, t *Transaction, eIDs ...string) ([]byte, error) {
	if t.TokenRequest == nil {
		return nil, nil
	}
	req := t.TokenRequest
	// If eIDs are specified, we only marshal the metadata for the passed eIDs
	if len(eIDs) != 0 {
		var err error
		req, err = t.TokenRequest.FilterMetadataBy(ctx, eIDs...)
		if err != nil {
			return nil, errors.Wrap(err, "failed to filter metadata")
		}
	}
	tokenRequestRaw, err := req.Bytes()
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal token request")
	}

	return tokenRequestRaw, nil
}

// marshalEnvelope marshals t's envelope, if any.
func marshalEnvelope(t *Transaction) ([]byte, error) {
	if t.Envelope == nil {
		return nil, nil
	}
	envRaw, err := t.Envelope.Bytes()
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal envelope")
	}
	if logger.IsEnabledFor(slog.LevelDebug) {
		logger.Debugf("transaction envelope [%s]", utils.Hashable(t.Envelope.String()))
	}

	return envRaw, nil
}

func marshal(ctx context.Context, t *Transaction, eIDs ...string) ([]byte, error) {
	// sanity checks
	if len(t.Network()) == 0 {
		return nil, ErrNetworkNotSet
	}
	if len(t.Namespace()) == 0 {
		return nil, ErrNamespaceNotSet
	}

	transientRaw, err := marshalTransient(t)
	if err != nil {
		return nil, err
	}

	tokenRequestRaw, err := marshalTokenRequest(ctx, t, eIDs...)
	if err != nil {
		return nil, err
	}

	envRaw, err := marshalEnvelope(t)
	if err != nil {
		return nil, err
	}

	res, err := asn1.Marshal(TransactionSer{
		Nonce:        t.TxID.Nonce,
		Creator:      t.TxID.Creator,
		ID:           t.Payload.ID,
		Network:      t.tmsID.Network,
		Channel:      t.tmsID.Channel,
		Namespace:    t.tmsID.Namespace,
		Signer:       t.Signer,
		Transient:    transientRaw,
		TokenRequest: tokenRequestRaw,
		Envelope:     envRaw,
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal transaction")
	}

	return res, nil
}

//nolint:gocognit // reconstructs a Payload's fields from wire bytes in a fixed order that later code depends on; extraction risks a field landing in the wrong place with no compiler error to catch it.
func unmarshal(getNetwork GetNetworkFunc, p *Payload, raw []byte) error {
	if p == nil || p.TokenRequest == nil {
		return errors.New("payload or token request is nil")
	}
	var ser TransactionSer
	rest, err := asn1.Unmarshal(raw, &ser)
	if err != nil {
		return errors.Wrap(err, "failed unmarshalling transaction")
	}
	if len(rest) != 0 {
		return errors.Errorf("failed unmarshalling transaction: trailing data [%d] bytes", len(rest))
	}
	// sanity checks
	if len(ser.Network) == 0 {
		return ErrNetworkNotSet
	}
	if len(ser.Namespace) == 0 {
		return ErrNamespaceNotSet
	}
	if maxLen := currentMaxNonceSize(); len(ser.Nonce) > maxLen {
		return errors.Errorf("failed unmarshalling transaction: nonce too long [%d>%d]", len(ser.Nonce), maxLen)
	}

	p.TxID.Nonce = ser.Nonce
	p.TxID.Creator = ser.Creator
	p.ID = ser.ID
	p.tmsID = token.TMSID{
		Network:   ser.Network,
		Channel:   ser.Channel,
		Namespace: ser.Namespace,
	}
	p.Signer = ser.Signer
	p.Transient = make(map[string][]byte)
	if len(ser.Transient) != 0 {
		meta, err := UnmarshalMeta(ser.Transient)
		if err != nil {
			return errors.Wrap(err, "failed unmarshalling transient")
		}
		p.Transient = meta
	}
	if len(ser.TokenRequest) != 0 {
		if err := p.TokenRequest.FromBytes(ser.TokenRequest); err != nil {
			return errors.Wrap(err, "failed unmarshalling token request")
		}
	}
	if len(ser.Envelope) != 0 {
		if p.Envelope == nil {
			nws, err := getNetwork(p.tmsID.Network, p.tmsID.Channel)
			if err != nil {
				return err
			}
			p.Envelope = nws.NewEnvelope()
		}
		if err := p.Envelope.FromBytes(ser.Envelope); err != nil {
			return errors.Wrapf(err, "failed unmarshalling envelope [%d]", len(ser.Envelope))
		}
	}

	return nil
}
