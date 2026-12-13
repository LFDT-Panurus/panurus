/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package marshal

// Unexported identifiers that the external test package uses.
// Encode serializes a Result back to DER for testing/interop.
func Encode(r Result) []byte {
	var first []byte
	if r.IsInt {
		first = appendTLV(nil, tagInteger, encodeInt32(r.Int32))
	} else {
		first = appendTLV(nil, tagUTF8String, []byte(r.Str))
	}
	body := append(first, appendTLV(nil, tagOctetString, r.Data)...)

	return appendTLV(nil, tagSequence, body)
}
