/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer_test

import (
	"testing"

	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/stretchr/testify/require"
)

// withHash returns a copy of pp that differs only in HashID.
func withHash(pp *v1.PublicParams, id ppproto.HashID) *v1.PublicParams {
	c := *pp
	c.HashID = id

	return &c
}

var hashProofTypes = []struct {
	name string
	typ  rp.ProofType
}{
	{"RangeProof", rp.RangeProofType},
	{"CSPRangeProof", rp.CSPRangeProofType},
}

func TestTransferHashAgility(t *testing.T) {
	for _, pt := range hashProofTypes {
		t.Run(pt.name, func(t *testing.T) {
			sha2PP, err := setupWithProofType(TestBits, TestCurve, pt.typ)
			require.NoError(t, err)
			sha3PP := withHash(sha2PP, ppproto.HashID_HASH_ID_SHA3_256)
			// Inputs are created once, under the SHA2-256 PP. Generators and type scalar are shared.
			intw, outtw, in, out, err := prepareInputsForZKTransfer(sha2PP, 2, 2)
			require.NoError(t, err)

			prove := func(pp *v1.PublicParams) []byte {
				p, err := transfer.NewProver(intw, outtw, in, out, pp)
				require.NoError(t, err)
				raw, err := p.Prove()
				require.NoError(t, err)

				return raw
			}
			verify := func(pp *v1.PublicParams, raw []byte) error {
				v, err := transfer.NewVerifier(in, out, pp, pt.typ)
				require.NoError(t, err)

				return v.Verify(raw)
			}

			sha2Proof := prove(sha2PP)
			sha3Proof := prove(sha3PP)

			// (d) old proofs verify under the old PP, (a)+(b) new proofs over old inputs verify under the new PP.
			require.NoError(t, verify(sha2PP, sha2Proof))
			require.NoError(t, verify(sha3PP, sha3Proof))
			// An explicit SHA2-256 ID equals the unset default.
			require.NoError(t, verify(withHash(sha2PP, ppproto.HashID_HASH_ID_SHA2_256), sha2Proof))

			// (c) no hash confusion: the verifier takes the hash from the PP only.
			require.Error(t, verify(sha3PP, sha2Proof))
			require.Error(t, verify(sha2PP, sha3Proof))

			// An unknown hash ID fails closed: a proof valid under SHA2-256 is not verified under it.
			unknownPP := withHash(sha2PP, ppproto.HashID(99))
			v, err := transfer.NewVerifier(in, out, unknownPP, pt.typ)
			if err == nil {
				require.Error(t, v.Verify(sha2Proof))
			}
		})
	}
}
