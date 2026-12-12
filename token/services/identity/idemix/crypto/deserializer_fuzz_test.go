/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"testing"

	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/schema"
	"github.com/stretchr/testify/require"
)

const maxFuzzIdemixBytes = 64 << 10

func FuzzDeserializeAgainstNymEIDNoPanic(f *testing.F) {
	conf, err := NewConfig("../testdata/bls12_381_bbs_gurvy/idemix")
	require.NoError(f, err)
	csp, err := NewBCCSPWithDummyKeyStore(math.BLS12_381_BBS_GURVY)
	require.NoError(f, err)
	sm := schema.NewDefaultManager()
	opts, err := sm.PublicKeyImportOpts("")
	require.NoError(f, err)
	ipk, err := csp.KeyImport(conf.Ipk, opts)
	require.NoError(f, err)
	d := &Deserializer{
		Name:            "fuzz",
		Ipk:             conf.Ipk,
		Csp:             csp,
		IssuerPublicKey: ipk,
		VerType:         types.ExpectEidNymRhNym,
		SchemaManager:   sm,
	}

	f.Add([]byte{}, []byte{})
	f.Add([]byte("malformed"), []byte("nym"))
	f.Add([]byte{0x0a, 0x01, 0x00}, []byte{0x01, 0x02})

	f.Fuzz(func(t *testing.T, rawID, nymEID []byte) {
		if len(rawID) > maxFuzzIdemixBytes || len(nymEID) > maxFuzzIdemixBytes {
			return
		}
		_, _ = d.DeserializeAgainstNymEID(rawID, nymEID)
	})
}

func FuzzSKIFromIdentityNoPanic(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("malformed"))
	f.Add([]byte{0x0a, 0x04, 0x01, 0x02, 0x03, 0x04})

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzIdemixBytes {
			return
		}
		_, _ = SKIFromIdentity(raw)
	})
}
