/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer_test

import (
	"strconv"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/transfer"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTransferProofIsBoundToThePublicParameters checks that a transfer proof only verifies under
// the public parameters it was produced for, even against parameters with the same generators.
func TestTransferProofIsBoundToThePublicParameters(t *testing.T) {
	for _, proofType := range []rp.ProofType{rp.RangeProofType, rp.CSPRangeProofType} {
		for _, shape := range []struct{ in, out uint64 }{{1, 1}, {2, 2}} {
			t.Run(proofTypeName(proofType)+shapeName(shape.in, shape.out), func(t *testing.T) {
				ppA, err := setupWithProofType(TestBits, TestCurve, proofType)
				require.NoError(t, err)
				intw, outtw, in, out, err := prepareInputsForZKTransfer(ppA, shape.in, shape.out)
				require.NoError(t, err)
				prover, err := transfer.NewProver(intw, outtw, in, out, ppA)
				require.NoError(t, err)
				proof, err := prover.Prove()
				require.NoError(t, err)

				verifierA, err := transfer.NewVerifier(in, out, ppA, proofType)
				require.NoError(t, err)
				require.NoError(t, verifierA.Verify(proof))

				// The same setup derives the same generators; only the issuers differ.
				ppB, err := setupWithProofType(TestBits, TestCurve, proofType)
				require.NoError(t, err)
				assert.True(t, ppA.PedersenGenerators[0].Equals(ppB.PedersenGenerators[0]))
				ppB.AddIssuer(driver.Identity("another issuer"))
				hashA, err := ppA.Hash()
				require.NoError(t, err)
				hashB, err := ppB.Hash()
				require.NoError(t, err)
				require.NotEqual(t, hashA, hashB)

				verifierB, err := transfer.NewVerifier(in, out, ppB, proofType)
				require.NoError(t, err)
				err = verifierB.Verify(proof)
				require.ErrorIs(t, err, transfer.ErrSumAndTypeChallengeMismatch)
			})
		}
	}
}

func proofTypeName(proofType rp.ProofType) string {
	if proofType == rp.CSPRangeProofType {
		return "csp"
	}

	return "bulletproof"
}

func shapeName(in, out uint64) string {
	return "/" + strconv.FormatUint(in, 10) + "in-" + strconv.FormatUint(out, 10) + "out"
}
