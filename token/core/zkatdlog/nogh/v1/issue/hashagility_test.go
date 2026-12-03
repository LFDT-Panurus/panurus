/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	"fmt"
	"testing"

	math "github.com/IBM/mathlib"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/stretchr/testify/require"
)

func TestIssueHashAgility(t *testing.T) {
	for _, pt := range []rp.ProofType{rp.RangeProofType, rp.CSPRangeProofType} {
		t.Run(fmt.Sprintf("proofType=%d", pt), func(t *testing.T) {
			sha2PP, err := v1.NewWith(v1.SetupParams{
				DriverName: v1.DLogNoGHDriverName, DriverVersion: v1.ProtocolV1,
				BitLength: 32, CurveID: math.BN254, ProofType: pt,
			})
			require.NoError(t, err)
			c := *sha2PP
			c.HashID = ppproto.HashID_HASH_ID_SHA3_256
			sha3PP := &c

			tokens, tw := fuzzTokens(t, math.Curves[math.BN254], sha2PP.PedersenGenerators)

			type prover interface{ Prove() ([]byte, error) }
			prove := func(pp *v1.PublicParams) []byte {
				var p prover
				var err error
				if pt == rp.CSPRangeProofType {
					p, err = NewCSPBasedProver(tw, tokens, pp)
				} else {
					p, err = NewBulletProofProver(tw, tokens, pp)
				}
				require.NoError(t, err)
				raw, err := p.Prove()
				require.NoError(t, err)

				return raw
			}
			verify := func(pp *v1.PublicParams, raw []byte) error {
				if pt == rp.CSPRangeProofType {
					return NewCSPVerifier(tokens, pp).Verify(raw)
				}

				return NewBulletProofVerifier(tokens, pp).Verify(raw)
			}

			p2, p3 := prove(sha2PP), prove(sha3PP)
			require.NoError(t, verify(sha2PP, p2))
			require.NoError(t, verify(sha3PP, p3))
			require.Error(t, verify(sha3PP, p2))
			require.Error(t, verify(sha2PP, p3))

			// An unknown hash ID fails closed: a proof valid under SHA2-256 is not verified under it.
			c.HashID = ppproto.HashID(99)
			require.Error(t, verify(&c, p2))
		})
	}
}
