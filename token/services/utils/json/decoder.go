/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// This file provides JSON unmarshaling with strict validation.
// UnmarshalWithDisallowUnknownFields rejects JSON with unexpected fields.
package json

import (
	"bytes"
	"encoding/json"
)

// unmarshalWithDisallowUnknownFields is json.Unmarshal with unknown fields disallowed.
func unmarshalWithDisallowUnknownFields(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	return decoder.Decode(v)
}
