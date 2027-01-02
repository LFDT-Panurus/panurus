/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	actionKindNone uint8 = iota
	actionKindTyped
	actionKindHashed
)

const (
	sigKindNone uint8 = iota
	sigKindAction
	sigKindAuditor
)

type parsedAction struct {
	kind  uint8
	typed *driver.TypedAction
}

type parsedSignature struct {
	kind    uint8
	action  *driver.ActionSignature
	auditor *driver.AuditorSignature
}

// unmarshalTokenRequestNoCopy decodes a serialized request.TokenRequest directly into a
// *driver.TokenRequest without copying byte-slice payloads (TypedAction.Raw,
// ActionSignature.Signature, AuditorSignature.Identity, AuditorSignature.Signature).
//
// All returned byte slices alias raw using 3-index slices (cap == len), so append() cannot
// overwrite adjacent bytes in raw. Callers MUST treat the returned slices as read-only and
// must not mutate raw while the returned TokenRequest is in use.
//
// Wire-format parsing, submessage merging, oneof variant switching, unknown-field skipping,
// and validation match (*driver.TokenRequest).FromBytes(raw) exactly.
func unmarshalTokenRequestNoCopy(raw []byte) (*driver.TokenRequest, error) {
	b := raw
	var version uint32
	var parsedActions []parsedAction
	var parsedSigs []parsedSignature

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return nil, errors.Wrap(err, "failed unmarshalling token request")
		}
		b = b[n:]

		switch {
		case num == 1 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return nil, errors.Wrap(protowire.ParseError(m), "failed unmarshalling token request")
			}
			version = uint32(v) // #nosec G115 -- proto3 uint32 wire varint truncates to lower 32 bits
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, errors.Wrap(protowire.ParseError(m), "failed unmarshalling token request")
			}
			pa, err := parseActionNoCopy(v[:len(v):len(v)])
			if err != nil {
				return nil, errors.Wrap(err, "failed unmarshalling token request")
			}
			parsedActions = append(parsedActions, pa)
			b = b[m:]
		case num == 3 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, errors.Wrap(protowire.ParseError(m), "failed unmarshalling token request")
			}
			ps, err := parseRequestSignatureNoCopy(v[:len(v):len(v)])
			if err != nil {
				return nil, errors.Wrap(err, "failed unmarshalling token request")
			}
			parsedSigs = append(parsedSigs, ps)
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, errors.Wrap(protowire.ParseError(m), "failed unmarshalling token request")
			}
			b = b[m:]
		}
	}

	if version != uint32(driver.ProtocolV1) {
		return nil, errors.Wrapf(driver.ErrUnsupportedVersion, "expected [%d], got [%d]", driver.ProtocolV1, version)
	}

	tr := &driver.TokenRequest{
		Version: version,
		Actions: make([]*driver.TypedAction, 0, len(parsedActions)),
	}

	for _, pa := range parsedActions {
		if pa.kind != actionKindTyped {
			return nil, errors.New("only TypedAction is currently supported")
		}
		if pa.typed.Type == request.ActionType_ACTION_TYPE_UNSPECIFIED {
			return nil, errors.New("action type must be explicitly specified (ACTION_TYPE_UNSPECIFIED is not allowed)")
		}
		switch pa.typed.Type {
		case request.ActionType_ACTION_TYPE_ISSUE, request.ActionType_ACTION_TYPE_TRANSFER:
		default:
			return nil, errors.Errorf("unknown action type [%s]", pa.typed.Type)
		}
		tr.Actions = append(tr.Actions, pa.typed)
	}

	for _, ps := range parsedSigs {
		switch ps.kind {
		case sigKindAction:
			if len(ps.action.Signature) == 0 {
				return nil, errors.New("nil action signature found")
			}
			tr.Signatures = append(tr.Signatures, &driver.RequestSignature{Action: ps.action})
		case sigKindAuditor:
			if len(ps.auditor.Signature) == 0 {
				return nil, errors.New("nil auditor signature found")
			}
			tr.Signatures = append(tr.Signatures, &driver.RequestSignature{Auditor: ps.auditor})
		default:
			return nil, errors.New("failed converting request signature: request signature type not recognized")
		}
	}

	if err := tr.Validate(); err != nil {
		return nil, errors.Wrap(err, "token request validation failed")
	}

	return tr, nil
}

func parseActionNoCopy(raw []byte) (parsedAction, error) {
	b := raw
	var res parsedAction

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return parsedAction{}, err
		}
		b = b[n:]

		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return parsedAction{}, protowire.ParseError(m)
			}
			if res.kind != actionKindTyped {
				res.kind = actionKindTyped
				res.typed = &driver.TypedAction{}
			}
			if err := mergeTypedActionNoCopy(v[:len(v):len(v)], res.typed); err != nil {
				return parsedAction{}, err
			}
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return parsedAction{}, protowire.ParseError(m)
			}
			if err := validateSubmessageWire(v[:len(v):len(v)]); err != nil {
				return parsedAction{}, err
			}
			res.kind = actionKindHashed
			res.typed = nil
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return parsedAction{}, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}

	return res, nil
}

func mergeTypedActionNoCopy(raw []byte, dst *driver.TypedAction) error {
	b := raw

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return err
		}
		b = b[n:]

		switch {
		case num == 1 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			dst.Type = request.ActionType(int32(v)) // #nosec G115 -- proto3 enum wire varint truncates to int32
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			dst.Raw = zeroCopyBytes(v)
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			b = b[m:]
		}
	}

	return nil
}

func parseRequestSignatureNoCopy(raw []byte) (parsedSignature, error) {
	b := raw
	var res parsedSignature

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return parsedSignature{}, err
		}
		b = b[n:]

		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return parsedSignature{}, protowire.ParseError(m)
			}
			if res.kind != sigKindAction {
				res.kind = sigKindAction
				res.action = &driver.ActionSignature{}
				res.auditor = nil
			}
			if err := mergeActionSignatureNoCopy(v[:len(v):len(v)], res.action); err != nil {
				return parsedSignature{}, err
			}
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return parsedSignature{}, protowire.ParseError(m)
			}
			if res.kind != sigKindAuditor {
				res.kind = sigKindAuditor
				res.auditor = &driver.AuditorSignature{}
				res.action = nil
			}
			if err := mergeAuditorSignatureNoCopy(v[:len(v):len(v)], res.auditor); err != nil {
				return parsedSignature{}, err
			}
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return parsedSignature{}, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}

	return res, nil
}

func mergeActionSignatureNoCopy(raw []byte, dst *driver.ActionSignature) error {
	b := raw

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return err
		}
		b = b[n:]

		switch {
		case num == 1 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			dst.ActionID = uint32(v) // #nosec G115 -- proto3 uint32 wire varint truncates to lower 32 bits
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			if err := mergeBytesWrapperNoCopy(v[:len(v):len(v)], &dst.Signature); err != nil {
				return err
			}
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			b = b[m:]
		}
	}

	return nil
}

func mergeAuditorSignatureNoCopy(raw []byte, dst *driver.AuditorSignature) error {
	b := raw

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return err
		}
		b = b[n:]

		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			id := []byte(dst.Identity)
			if err := mergeBytesWrapperNoCopy(v[:len(v):len(v)], &id); err != nil {
				return err
			}
			dst.Identity = id
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			if err := mergeBytesWrapperNoCopy(v[:len(v):len(v)], &dst.Signature); err != nil {
				return err
			}
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			b = b[m:]
		}
	}

	return nil
}

// mergeBytesWrapperNoCopy merges a single-field wrapper message (request.Signature or v1.Identity)
// whose field 1 is `bytes raw`.
func mergeBytesWrapperNoCopy(raw []byte, dst *[]byte) error {
	b := raw

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return err
		}
		b = b[n:]

		if num == 1 && typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			*dst = zeroCopyBytes(v)
			b = b[m:]

			continue
		}

		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return protowire.ParseError(m)
		}
		b = b[m:]
	}

	return nil
}

// consumeValidTag parses a protobuf field tag and rejects field numbers outside
// [protowire.MinValidNumber, protowire.MaxValidNumber], matching proto.Unmarshal on
// non-MessageSet messages.
func consumeValidTag(b []byte) (protowire.Number, protowire.Type, int, error) {
	num, typ, n := protowire.ConsumeTag(b)
	if n < 0 {
		return 0, 0, 0, protowire.ParseError(n)
	}
	if !num.IsValid() {
		return 0, 0, 0, errors.Errorf("invalid field number %d", num)
	}

	return num, typ, n, nil
}

// zeroCopyBytes returns a 3-index subslice of v (cap == len) so append() cannot overwrite
// adjacent bytes in the backing buffer, normalizing zero-length proto3 bytes fields to nil
// to match google.golang.org/protobuf's consumeBytesNoZero.
func zeroCopyBytes(v []byte) []byte {
	if len(v) == 0 {
		return nil
	}

	return v[:len(v):len(v)]
}

// validateSubmessageWire validates protobuf wire framing for a submessage whose decoded fields
// are not retained (such as HashedAction, which contains only `bytes hash = 1`).
func validateSubmessageWire(raw []byte) error {
	b := raw

	for len(b) > 0 {
		num, typ, n, err := consumeValidTag(b)
		if err != nil {
			return err
		}
		b = b[n:]

		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return protowire.ParseError(m)
		}
		b = b[m:]
	}

	return nil
}
