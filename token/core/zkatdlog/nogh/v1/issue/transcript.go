/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	// issueActionLabel is the action label absorbed by every root transcript of an issue proof.
	issueActionLabel = "zkatdlog/issue"
	// sameTypeDomain is the Fiat-Shamir domain label of the SameType proof.
	sameTypeDomain = "SameType-v1"
)

// newIssueTranscript returns a fresh root transcript in the context of an issue: it is seeded
// with the hash of pp and then absorbs the issue action statement (the action label, the
// range-proof type and the issued tokens).
//
// An issue proof aggregates several NIZKs (SameType, and one range proof per issued token). Each
// of them gets its own root from a separate call, so they are bound to the whole issue but
// independent of one another. Prover and verifier both call it, so their roots match.
//
// The tokens come from the action, so a nil one fails with ErrNilOutputData instead of panicking.
func newIssueTranscript(pp *v1.PublicParams, proofType rp.ProofType, tokens []*math.G1) (*fiatshamir.Transcript, error) {
	for _, t := range tokens {
		if t == nil {
			return nil, ErrNilOutputData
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
	tr.AbsorbLabeled("action", []byte(issueActionLabel), fiatshamir.Uint32(uint32(proofType))) // #nosec G115 -- proof types are small positive constants
	tr.AbsorbLabeled("tokens", fiatshamir.G1Bytes(tokens...)...)

	return tr, nil
}
