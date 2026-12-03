/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package issue

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	math2 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/math"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// SameType is a zero-knowledge proof that all issued tokens have the same type
// and that the type is properly committed in each token's Pedersen commitment.
type SameType struct {
	// Type is the proof response for the token type.
	Type *math.Zr
	// BlindingFactor is the proof response for the blinding factor used in the type commitment.
	BlindingFactor *math.Zr
	// Challenge is the Fiat-Shamir challenge for the proof.
	Challenge *math.Zr
	// CommitmentToType is the commitment to the type being issued.
	CommitmentToType *math.G1
}

// Serialize marshals the SameType proof into its byte representation.
func (stp *SameType) Serialize() ([]byte, error) {
	return asn1.MarshalMath(
		stp.Type,
		stp.BlindingFactor,
		stp.Challenge,
		stp.CommitmentToType,
	)
}

// Deserialize unmarshals the SameType proof from its byte representation.
func (stp *SameType) Deserialize(bytes []byte) error {
	unmarshaller, err := asn1.NewUnmarshaller(bytes)
	if err != nil {
		return errors.Join(ErrUnmarshalSameTypeFailed, err)
	}
	stp.Type, err = unmarshaller.NextZr()
	if err != nil {
		return errors.Join(ErrDeserializeTypeFailed, err)
	}
	stp.BlindingFactor, err = unmarshaller.NextZr()
	if err != nil {
		return errors.Join(ErrDeserializeBlindingFactorFailed, err)
	}
	stp.Challenge, err = unmarshaller.NextZr()
	if err != nil {
		return errors.Join(ErrDeserializeChallengeFailed, err)
	}
	stp.CommitmentToType, err = unmarshaller.NextG1()
	if err != nil {
		return errors.Join(ErrDeserializeCommitmentToTypeFailed, err)
	}

	return nil
}

// Validate ensures the proof elements are valid for the given curve, rejecting nil or
// otherwise malformed fields before they are used in verification (Copy/Mul/Sub), so
// that a proof deserialized from truncated attacker-supplied bytes cannot panic.
func (stp *SameType) Validate(curveID math.CurveID) error {
	if err := math2.CheckBaseElement(stp.Type, curveID); err != nil {
		return errors.Join(ErrInvalidSameTypeProof, errors.Wrap(err, "invalid type"))
	}
	if err := math2.CheckBaseElement(stp.BlindingFactor, curveID); err != nil {
		return errors.Join(ErrInvalidSameTypeProof, errors.Wrap(err, "invalid blinding factor"))
	}
	if err := math2.CheckBaseElement(stp.Challenge, curveID); err != nil {
		return errors.Join(ErrInvalidSameTypeProof, errors.Wrap(err, "invalid challenge"))
	}
	if err := math2.CheckElement(stp.CommitmentToType, curveID); err != nil {
		return errors.Join(ErrInvalidSameTypeProof, errors.Wrap(err, "invalid commitment to type"))
	}

	return nil
}

// SameTypeRandomness holds the secret randomness used during the proof generation.
type SameTypeRandomness struct {
	blindingFactor *math.Zr
	tokenType      *math.Zr
}

// SameTypeProver generates a proof that all issued tokens have the same type.
type SameTypeProver struct {
	// suite is the Fiat-Shamir hash suite. Nil selects SHA2-256.
	suite hashsuite.Suite
	// PedParams are the generators for Pedersen commitments.
	PedParams []*math.G1
	// Curve is the elliptic curve used for the proof.
	Curve *math.Curve
	// tokenType is the type of the tokens being issued.
	tokenType token2.Type
	// blindingFactor is the blinding factor in the CommitmentToType.
	blindingFactor *math.Zr
	// CommitmentToType is the commitment to the token type.
	CommitmentToType *math.G1
	// randomness is the secret randomness used for proof generation.
	randomness *SameTypeRandomness
	// commitment is the commitment to the randomness.
	commitment *math.G1
	// transcript is the Fiat-Shamir transcript given by the caller (see WithTranscript).
	transcript *fiatshamir.Transcript
}

// NewSameTypeProver returns a new SameTypeProver instance. Before calling Prove, give
// it its Fiat-Shamir transcript with WithTranscript.
func NewSameTypeProver(ttype token2.Type, bf *math.Zr, com *math.G1, pp []*math.G1, c *math.Curve) *SameTypeProver {
	return &SameTypeProver{
		tokenType:        ttype,
		blindingFactor:   bf,
		CommitmentToType: com,
		PedParams:        pp,
		Curve:            c,
	}
}

// WithTranscript sets the Fiat-Shamir transcript that Prove draws its challenge from: a root
// given by the caller (inside an issue, a fresh root of the issue proof). It returns the receiver.
func (p *SameTypeProver) WithTranscript(tr *fiatshamir.Transcript) *SameTypeProver {
	p.transcript = tr

	return p
}

// Transcript returns the transcript set by WithTranscript, or nil.
func (p *SameTypeProver) Transcript() *fiatshamir.Transcript {
	return p.transcript
}

// Prove generates the SameType proof. Its challenge is drawn from the transcript set by
// WithTranscript, so it fails with ErrMissingTranscript if none was set.
func (p *SameTypeProver) Prove() (*SameType, error) {
	if p.transcript == nil {
		return nil, ErrMissingTranscript
	}
	tokenType := p.Curve.HashToZr([]byte(p.tokenType))

	// Compute commitment to the randomness.
	err := p.computeCommitment()
	if err != nil {
		return nil, errors.Join(ErrProveTypeFailed, err)
	}
	// Compute the challenge using Fiat-Shamir.
	chal, err := sameTypeChallenge(p.transcript, p.CommitmentToType, p.commitment)
	if err != nil {
		return nil, errors.Join(ErrProveTypeFailed, err)
	}
	proof := &SameType{
		CommitmentToType: p.CommitmentToType,
		Challenge:        chal,
	}
	// Compute the proof responses.
	proof.Type = p.Curve.ModMul(chal, tokenType, p.Curve.GroupOrder)
	proof.Type = p.Curve.ModAdd(proof.Type, p.randomness.tokenType, p.Curve.GroupOrder)

	proof.BlindingFactor = p.Curve.ModMul(chal, p.blindingFactor, p.Curve.GroupOrder)
	proof.BlindingFactor = p.Curve.ModAdd(proof.BlindingFactor, p.randomness.blindingFactor, p.Curve.GroupOrder)

	return proof, nil
}

// computeCommitment generates randomness and computes the commitment to it.
func (p *SameTypeProver) computeCommitment() error {
	rand, err := p.Curve.Rand()
	if err != nil {
		return ErrGetRNGFailed
	}
	p.randomness = &SameTypeRandomness{}
	p.randomness.tokenType = p.Curve.NewRandomZr(rand)
	p.randomness.blindingFactor = p.Curve.NewRandomZr(rand)

	p.commitment = p.PedParams[0].Mul(p.randomness.tokenType)
	p.commitment.Add(p.PedParams[2].Mul(p.randomness.blindingFactor))

	return nil
}

// SameTypeVerifier verifies a SameType proof.
type SameTypeVerifier struct {
	// suite is the Fiat-Shamir hash suite. Nil selects SHA2-256.
	suite hashsuite.Suite
	// PedParams are the generators for Pedersen commitments.
	PedParams []*math.G1
	// Curve is the elliptic curve used for verification.
	Curve *math.Curve
	// Tokens are the commitments to the issued tokens.
	Tokens []*math.G1
	// transcript is the Fiat-Shamir transcript given by the caller (see WithTranscript).
	transcript *fiatshamir.Transcript
}

// NewSameTypeVerifier returns a new SameTypeVerifier instance. Before calling Verify,
// give it its Fiat-Shamir transcript with WithTranscript.
func NewSameTypeVerifier(tokens []*math.G1, pp []*math.G1, c *math.Curve) *SameTypeVerifier {
	return &SameTypeVerifier{
		Tokens:    tokens,
		PedParams: pp,
		Curve:     c,
	}
}

// WithTranscript sets the Fiat-Shamir transcript that Verify draws the challenge from: a root
// given by the caller (inside an issue, a fresh root of the issue proof). It returns the receiver.
func (v *SameTypeVerifier) WithTranscript(tr *fiatshamir.Transcript) *SameTypeVerifier {
	v.transcript = tr

	return v
}

// Transcript returns the transcript set by WithTranscript, or nil.
func (v *SameTypeVerifier) Transcript() *fiatshamir.Transcript {
	return v.transcript
}

// Verify checks the validity of the SameType proof. The challenge is recomputed from the
// transcript set by WithTranscript, so it fails with ErrMissingTranscript if none was set.
func (v *SameTypeVerifier) Verify(proof *SameType) error {
	if v.transcript == nil {
		return ErrMissingTranscript
	}
	if proof == nil || proof.Type == nil || proof.BlindingFactor == nil || proof.CommitmentToType == nil || proof.Challenge == nil {
		return ErrInvalidSameTypeProof
	}
	// Recompute the commitment to randomness from the proof responses.
	com := v.PedParams[0].Mul(proof.Type)
	com.Add(v.PedParams[2].Mul(proof.BlindingFactor))
	com.Sub(proof.CommitmentToType.Mul(proof.Challenge))

	// Recompute the challenge and check it matches the one in the proof.
	chal, err := sameTypeChallenge(v.transcript, proof.CommitmentToType, com)
	if err != nil {
		return errors.Join(ErrVerifySameTypeProofFailed, err)
	}
	if !chal.Equals(proof.Challenge) {
		return ErrInvalidSameTypeProof
	}

	return nil
}

// sameTypeChallenge absorbs SameType's label, statement and first message into tr and squeezes
// the challenge. Prover and verifier both call it, so their transcripts cannot diverge.
func sameTypeChallenge(tr *fiatshamir.Transcript, commitmentToType, commitment *math.G1) (*math.Zr, error) {
	// Statement: the commitment to the type, CommitmentToType = PedParams[0]^type * PedParams[2]^r.
	// The Pedersen generators (PedParams) are not absorbed: they come from the public
	// parameters and are bound by the pp hash in the root transcript. The issued tokens are not
	// part of this relation; inside an issue they are bound by the issue root.
	tr.AbsorbLabeled(sameTypeDomain, commitmentToType.Bytes())
	// First message: the commitment to the randomness.
	tr.AbsorbLabeled("commitment", commitment.Bytes())

	return tr.Squeeze()
}
