/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package transfer

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	// transferActionLabel is the action label absorbed by the root transcript of a transfer proof.
	transferActionLabel = "zkatdlog/transfer"
	// typeAndSumDomain is the Fiat-Shamir domain label of the TypeAndSum sub-protocol.
	typeAndSumDomain = "TypeAndSum-v1"
)

// newTransferTranscript returns a fresh root transcript in the context of a transfer: it is
// seeded with the hash of pp and then absorbs the transfer action statement (the action label,
// the range-proof type, the inputs and the outputs).
//
// A transfer proof aggregates several NIZKs (TypeAndSum, and one range proof per output). Each
// of them gets its own root from a separate call, so they are bound to the whole transfer but
// independent of one another. Prover and verifier both call it, so their roots match.
//
// The inputs and outputs come from the action, so a nil one fails with ErrEmptyInputToken or
// ErrEmptyOutputToken instead of panicking.
func newTransferTranscript(pp *v1.PublicParams, proofType rp.ProofType, inputs, outputs []*math.G1) (*fiatshamir.Transcript, error) {
	for _, in := range inputs {
		if in == nil {
			return nil, ErrEmptyInputToken
		}
	}
	for _, out := range outputs {
		if out == nil {
			return nil, ErrEmptyOutputToken
		}
	}
	ppHash, err := pp.ZKHash()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to hash public parameters")
	}
	tr, err := fiatshamir.NewSystemTranscript(math.Curves[pp.Curve], ppHash, pp.HashSuite())
	if err != nil {
		return nil, err
	}
	tr.AbsorbLabeled("action", []byte(transferActionLabel), fiatshamir.Uint32(uint32(proofType))) // #nosec G115 -- proof types are small positive constants
	tr.AbsorbLabeled("inputs", fiatshamir.G1Bytes(inputs...)...)
	tr.AbsorbLabeled("outputs", fiatshamir.G1Bytes(outputs...)...)

	return tr, nil
}
