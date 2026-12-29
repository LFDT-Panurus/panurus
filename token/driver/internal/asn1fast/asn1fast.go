/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package asn1fast

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
)

const maxASN1Length = uint64(math.MaxUint32)

// Action is a single token action with its type and raw bytes.
type Action struct {
	Type request.ActionType // ACTION_TYPE_ISSUE or ACTION_TYPE_TRANSFER
	Raw  []byte             // Serialized action data
}

// MarshalSignatureMessageV1 provides an optimized ASN.1 marshaller for V1 signature messages
// that avoids reflection overhead by directly encoding the known structure.
//
// This implementation is fully compatible with encoding/asn1 but significantly faster
// as it doesn't use reflection to discover the structure at runtime.
//
// ASN.1 Structure being encoded:
//
//	SEQUENCE {
//	  request OCTET STRING  -- Pre-encoded TokenRequest
//	  anchor  OCTET STRING  -- Transaction anchor
//	}
//
// Performance: ~10x faster than encoding/asn1.Marshal for this specific structure
func MarshalSignatureMessageV1(request, anchor []byte) ([]byte, error) {
	// Calculate total size needed
	// SEQUENCE tag (1) + length + request_tag (1) + request_length + request_data + anchor_tag (1) + anchor_length + anchor_data

	requestLen := len(request)
	anchorLen := len(anchor)

	// Calculate encoded lengths
	requestLenEncoded := encodedLength(requestLen)
	anchorLenEncoded := encodedLength(anchorLen)

	// Content length = tag + length + data for each field
	contentLen := 1 + requestLenEncoded + requestLen + 1 + anchorLenEncoded + anchorLen
	sequenceLenEncoded := encodedLength(contentLen)

	// Total size
	totalSize := 1 + sequenceLenEncoded + contentLen

	result := make([]byte, 0, totalSize)

	// SEQUENCE tag (0x30)
	result = append(result, 0x30)

	// SEQUENCE length
	result = appendLength(result, contentLen)

	// First OCTET STRING (request)
	result = append(result, 0x04) // OCTET STRING tag
	result = appendLength(result, requestLen)
	result = append(result, request...)

	// Second OCTET STRING (anchor)
	result = append(result, 0x04) // OCTET STRING tag
	result = appendLength(result, anchorLen)
	result = append(result, anchor...)

	return result, nil
}

// MarshalSignatureMessageV1FromActions marshals typed actions and an anchor directly into
// a V1 signature message in a single allocation, producing output byte-for-byte identical to
// calling MarshalTokenRequestForSigning followed by MarshalSignatureMessageV1.
//
// ASN.1 Structure being encoded:
//
//	SEQUENCE {
//	  request OCTET STRING  -- DER-encoded TokenRequestForSigning
//	  anchor  OCTET STRING  -- Transaction anchor
//	}
func MarshalSignatureMessageV1FromActions(actions []*Action, anchor []byte) ([]byte, error) {
	actionsContentLen, err := computeActionsContentLen(actions)
	if err != nil {
		return nil, err
	}

	actionsLenEncoded := encodedLength(actionsContentLen)
	// #nosec G115 -- actionsContentLen and actionsLenEncoded are non-negative
	actionsTotal := uint64(1) + uint64(actionsLenEncoded) + uint64(actionsContentLen)
	if err := checkASN1Length(actionsTotal); err != nil {
		return nil, fmt.Errorf("actions sequence: %w", err)
	}

	// #nosec G115 -- actionsTotal is bounded by checkASN1Length (<= min(math.MaxUint32, math.MaxInt))
	requestSeqLenEncoded := encodedLength(int(actionsTotal))
	// #nosec G115 -- requestSeqLenEncoded is in [1, 5]
	requestLen := uint64(1) + uint64(requestSeqLenEncoded) + actionsTotal
	if err := checkASN1Length(requestLen); err != nil {
		return nil, fmt.Errorf("token request: %w", err)
	}

	anchorLen := len(anchor)
	// #nosec G115 -- len(anchor) is non-negative
	if err := checkASN1Length(uint64(anchorLen)); err != nil {
		return nil, fmt.Errorf("anchor: %w", err)
	}

	// #nosec G115 -- requestLen is bounded by checkASN1Length
	requestLenEncoded := encodedLength(int(requestLen))
	anchorLenEncoded := encodedLength(anchorLen)

	// #nosec G115 -- all summands are non-negative and bounded
	contentLen := uint64(1) + uint64(requestLenEncoded) + requestLen + 1 + uint64(anchorLenEncoded) + uint64(anchorLen)
	if err := checkASN1Length(contentLen); err != nil {
		return nil, fmt.Errorf("signature message content: %w", err)
	}

	// #nosec G115 -- contentLen is bounded by checkASN1Length
	sequenceLenEncoded := encodedLength(int(contentLen))
	// #nosec G115 -- sequenceLenEncoded is in [1, 5]
	totalSize := uint64(1) + uint64(sequenceLenEncoded) + contentLen
	if totalSize > uint64(math.MaxInt) {
		return nil, fmt.Errorf("signature message total size %d exceeds platform int limit", totalSize)
	}

	// #nosec G115 -- totalSize is checked against math.MaxInt above
	result := make([]byte, 0, int(totalSize))

	// Outer SignatureMessageV1 SEQUENCE
	result = append(result, 0x30)
	// #nosec G115 -- contentLen is bounded by checkASN1Length
	result = appendLength(result, int(contentLen))

	// First OCTET STRING (request)
	result = append(result, 0x04)
	// #nosec G115 -- requestLen is bounded by checkASN1Length
	result = appendLength(result, int(requestLen))

	// Inner TokenRequestForSigning encoded directly into result
	// #nosec G115 -- actionsTotal is bounded by checkASN1Length
	result = appendTokenRequestForSigning(result, actions, actionsContentLen, int(actionsTotal))

	// Second OCTET STRING (anchor)
	result = append(result, 0x04)
	result = appendLength(result, anchorLen)
	result = append(result, anchor...)

	return result, nil
}

// MarshalTokenRequestForSigning provides an optimized ASN.1 marshaller for TokenRequest
// that avoids reflection overhead and preserves action order.
//
// ASN.1 Structure being encoded:
//
//	SEQUENCE {
//	  actions SEQUENCE OF SEQUENCE {
//	    type INTEGER  -- 0 for ISSUE, 1 for TRANSFER
//	    data OCTET STRING
//	  }
//	}
//
// Performance: ~8x faster than encoding/asn1.Marshal for this specific structure
func MarshalTokenRequestForSigning(actions []*Action) ([]byte, error) {
	actionsContentLen, err := computeActionsContentLen(actions)
	if err != nil {
		return nil, err
	}

	actionsLenEncoded := encodedLength(actionsContentLen)
	// #nosec G115 -- actionsContentLen and actionsLenEncoded are non-negative
	actionsTotal := uint64(1) + uint64(actionsLenEncoded) + uint64(actionsContentLen)
	if err := checkASN1Length(actionsTotal); err != nil {
		return nil, fmt.Errorf("actions sequence: %w", err)
	}

	// Outer SEQUENCE
	// #nosec G115 -- actionsTotal is bounded by checkASN1Length
	sequenceLenEncoded := encodedLength(int(actionsTotal))
	// #nosec G115 -- sequenceLenEncoded is in [1, 5]
	totalSize := uint64(1) + uint64(sequenceLenEncoded) + actionsTotal
	if totalSize > uint64(math.MaxInt) {
		return nil, fmt.Errorf("token request total size %d exceeds platform int limit", totalSize)
	}

	// #nosec G115 -- totalSize is checked against math.MaxInt above
	result := make([]byte, 0, int(totalSize))
	// #nosec G115 -- actionsTotal is bounded by checkASN1Length
	result = appendTokenRequestForSigning(result, actions, actionsContentLen, int(actionsTotal))

	return result, nil
}

func actionTypeToASN1Int(t request.ActionType) byte {
	switch t {
	case request.ActionType_ACTION_TYPE_ISSUE:
		return 0
	case request.ActionType_ACTION_TYPE_TRANSFER:
		return 1
	default:
		return 0 // Default to ISSUE for safety
	}
}

func checkASN1Length(length uint64) error {
	if length > maxASN1Length || length > uint64(math.MaxInt) {
		return fmt.Errorf("ASN.1 length %d exceeds maximum supported length", length)
	}

	return nil
}

func computeActionsContentLen(actions []*Action) (int, error) {
	var actionsContentLen uint64
	for i, action := range actions {
		if action == nil {
			return 0, fmt.Errorf("action at index %d is nil", i)
		}

		// Each action is a SEQUENCE { type INTEGER, data OCTET STRING }
		// Type encoding: 1 byte tag + 1 byte length + 1 byte value = 3 bytes
		const typeEncoding = 3

		// Data encoding: 1 byte tag + length encoding + data
		dataLen := len(action.Raw)
		// #nosec G115 -- len(action.Raw) is non-negative
		if err := checkASN1Length(uint64(dataLen)); err != nil {
			return 0, fmt.Errorf("action %d raw data: %w", i, err)
		}
		dataLenEncoded := encodedLength(dataLen)
		// #nosec G115 -- dataLen and dataLenEncoded are non-negative and bounded
		actionContentLen := uint64(typeEncoding) + 1 + uint64(dataLenEncoded) + uint64(dataLen)
		if err := checkASN1Length(actionContentLen); err != nil {
			return 0, fmt.Errorf("action %d content: %w", i, err)
		}

		// #nosec G115 -- actionContentLen is bounded by checkASN1Length
		actionLenEncoded := encodedLength(int(actionContentLen))
		// #nosec G115 -- actionLenEncoded is in [1, 5]
		actionTotal := uint64(1) + uint64(actionLenEncoded) + actionContentLen
		if actionTotal > maxASN1Length-actionsContentLen {
			return 0, errors.New("actions sequence length exceeds maximum supported uint32 length")
		}
		actionsContentLen += actionTotal
	}

	if err := checkASN1Length(actionsContentLen); err != nil {
		return 0, fmt.Errorf("actions sequence content: %w", err)
	}

	// #nosec G115 -- actionsContentLen is bounded by checkASN1Length
	return int(actionsContentLen), nil
}

func appendTokenRequestForSigning(buf []byte, actions []*Action, actionsContentLen, actionsTotal int) []byte {
	out := buf

	// Outer SEQUENCE tag
	out = append(out, 0x30)
	out = appendLength(out, actionsTotal)

	// Actions SEQUENCE
	out = append(out, 0x30) // SEQUENCE tag
	out = appendLength(out, actionsContentLen)

	for _, action := range actions {
		actionTypeInt := actionTypeToASN1Int(action.Type)

		// Action SEQUENCE
		const typeEncoding = 3
		dataLen := len(action.Raw)
		dataLenEncoded := encodedLength(dataLen)
		dataEncoding := 1 + dataLenEncoded + dataLen
		actionContentLen := typeEncoding + dataEncoding

		out = append(out, 0x30) // SEQUENCE tag
		out = appendLength(out, actionContentLen)

		// Type INTEGER
		out = append(out, 0x02, 0x01, actionTypeInt)

		// Data OCTET STRING
		out = append(out, 0x04) // OCTET STRING tag
		out = appendLength(out, dataLen)
		out = append(out, action.Raw...)
	}

	return out
}

// encodedLength returns the number of bytes needed to encode a length value in ASN.1
func encodedLength(length int) int {
	if length < 128 {
		return 1 // Short form: single byte
	}
	// Long form: 1 byte for length-of-length + N bytes for length
	if length < 256 {
		return 2
	}
	if length < 65536 {
		return 3
	}
	if length < 16777216 {
		return 4
	}

	return 5
}

// appendLength appends an ASN.1 length encoding to the buffer
func appendLength(buf []byte, length int) []byte {
	if length < 128 {
		// Short form: length fits in 7 bits
		// #nosec G115 -- length is checked to be < 128, safe to convert to byte
		return append(buf, byte(length))
	}

	// Long form: first byte has high bit set and indicates number of length bytes
	if length < 256 {
		// #nosec G115 -- length is checked to be < 256, safe to convert to byte
		return append(buf, 0x81, byte(length))
	}
	if length < 65536 {
		// #nosec G115 -- length is checked to be < 65536, safe to convert to byte
		return append(buf, 0x82, byte(length>>8), byte(length))
	}
	if length < 16777216 {
		// #nosec G115 -- length is checked to be < 16777216, safe to convert to byte
		return append(buf, 0x83, byte(length>>16), byte(length>>8), byte(length))
	}
	// 4 bytes for length
	var lengthBytes [4]byte
	// #nosec G115 -- length is a positive int, safe to convert to uint32 for encoding
	binary.BigEndian.PutUint32(lengthBytes[:], uint32(length))

	return append(buf, 0x84, lengthBytes[0], lengthBytes[1], lengthBytes[2], lengthBytes[3])
}
