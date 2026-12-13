/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package nym

import (
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
)

type backedDeserializer interface {
	DeserializeAgainstNymEID(identity []byte, nymEID []byte) (*crypto.DeserializedIdentity, error)
}
