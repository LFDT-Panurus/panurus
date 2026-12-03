/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package bulletproof

import (
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/hashsuite"
	executor "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/executor"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// outputLabel is the label under which RangeCorrectness absorbs the output index into the clone of
// its root that each range proof runs on.
const outputLabel = "output"

// RangeCorrectness contains a set of range proofs for multiple commitments.
type RangeCorrectness struct {
	// Proofs is a slice of range proofs.
	Proofs []*RangeProof
}

// Serialize marshals the RangeCorrectness into a byte slice.
func (r *RangeCorrectness) Serialize() ([]byte, error) {
	proofs, err := asn1.NewArray(r.Proofs)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal proofs")
	}

	return asn1.Marshal(proofs)
}

// Deserialize unmarshals a byte slice into the RangeCorrectness.
func (r *RangeCorrectness) Deserialize(raw []byte) error {
	proofs, err := asn1.NewArrayWithNew[*RangeProof](func() *RangeProof {
		return &RangeProof{}
	})
	if err != nil {
		return errors.Wrap(err, "failed to prepare proofs for unmarshalling")
	}
	err = asn1.Unmarshal(raw, proofs)
	if err != nil {
		return errors.Wrap(err, "failed to unmarshal proofs")
	}
	r.Proofs = proofs.Values

	return nil
}

// Validate checks that all range proofs in the set are valid for the given curve.
func (r *RangeCorrectness) Validate(curve math.CurveID) error {
	for i, proof := range r.Proofs {
		if proof == nil {
			return errors.Errorf("invalid range proof: nil proof at index %d", i)
		}
		err := proof.Validate(curve)
		if err != nil {
			return errors.Wrapf(err, "invalid range proof at index %d", i)
		}
	}

	return nil
}

// RangeCorrectnessProver manages the generation of a set of range proofs.
type RangeCorrectnessProver struct {
	// suite is the Fiat-Shamir hash suite. Nil selects SHA2-256.
	suite hashsuite.Suite
	// Commitments is the set of Pedersen commitments for which range proofs are generated.
	Commitments []*math.G1
	// Values is the set of underlying values.
	Values []uint64
	// BlindingFactors is the set of blinding factors for the commitments.
	BlindingFactors []*math.Zr
	// PedersenParameters are the generators (G, H).
	PedersenParameters []*math.G1
	// LeftGenerators are the generators for the left vector.
	LeftGenerators []*math.G1
	// RightGenerators are the generators for the right vector.
	RightGenerators []*math.G1
	// BitLength is the maximum bit length of the values.
	BitLength uint64
	// NumberOfRounds is log2 of the bit length.
	NumberOfRounds uint64
	// P is an auxiliary generator.
	P *math.G1
	// Q is an auxiliary generator.
	Q *math.G1
	// Curve is the mathematical curve.
	Curve *math.Curve
	// Provider creates a fresh Executor for each Prove call.
	// If nil, DefaultProvider (SerialProvider) is used.
	Provider executor.ExecutorProvider
	// transcript is the root transcript given by the caller (see WithTranscript).
	transcript *fiatshamir.Transcript
}

// WithHashSuite sets the Fiat-Shamir hash suite. A nil suite selects SHA2-256.
func (p *RangeCorrectnessProver) WithHashSuite(s hashsuite.Suite) *RangeCorrectnessProver {
	p.suite = s

	return p
}

// NewRangeCorrectnessProver returns a new RangeCorrectnessProver.
// exec controls how independent range proofs are executed; pass nil
// to use SerialExecutor (equivalent to the previous behaviour).
func NewRangeCorrectnessProver(
	coms []*math.G1,
	values []uint64,
	blindingFactors []*math.Zr,
	pedersenParameters, leftGenerators, rightGenerators []*math.G1,
	P, Q *math.G1,
	bitLength, rounds uint64,
	c *math.Curve,
	provider executor.ExecutorProvider,
) *RangeCorrectnessProver {
	if provider == nil {
		provider = executor.DefaultProvider
	}

	return &RangeCorrectnessProver{
		Commitments:        coms,
		Values:             values,
		BlindingFactors:    blindingFactors,
		PedersenParameters: pedersenParameters,
		LeftGenerators:     leftGenerators,
		RightGenerators:    rightGenerators,
		P:                  P,
		Q:                  Q,
		BitLength:          bitLength,
		NumberOfRounds:     rounds,
		Curve:              c,
		Provider:           provider,
	}
}

// WithTranscript sets the root transcript the range proofs are derived from: inside an aggregator
// (transfer, issue) a fresh root of the aggregator's proof, standalone a bare
// fiatshamir.NewSystemTranscript root. Prove takes one clone of it per output and absorbs the
// output index into it (see fiatshamir.Transcript.CloneWithIndex); the root itself is never absorbed into. It
// returns the receiver.
func (p *RangeCorrectnessProver) WithTranscript(tr *fiatshamir.Transcript) *RangeCorrectnessProver {
	p.transcript = tr

	return p
}

// Transcript returns the root transcript set by WithTranscript, or nil.
func (p *RangeCorrectnessProver) Transcript() *fiatshamir.Transcript {
	return p.transcript
}

// Prove generates a set of range proofs, one per commitment, each on its own transcript
// derived from the root (see WithTranscript). It fails with fiatshamir.ErrMissingTranscript
// if no root was set.
func (p *RangeCorrectnessProver) Prove() (*RangeCorrectness, error) {
	if p.transcript == nil {
		return nil, fiatshamir.ErrMissingTranscript
	}
	n := len(p.Commitments)

	rc := &RangeCorrectness{
		Proofs: make([]*RangeProof, n),
	}

	// Executor controls execution strategy (serial or parallel)
	executor := p.Provider.New()
	errs := make([]error, n)

	for i := range n {
		// Derived here, not inside the task, so each task owns its transcript.
		tr := p.transcript.CloneWithIndex(outputLabel, i)
		executor.Submit(func() {
			bp := NewRangeProver(
				p.Commitments[i],
				p.Values[i],
				p.PedersenParameters,
				p.BlindingFactors[i],
				p.LeftGenerators,
				p.RightGenerators,
				p.P,
				p.Q,
				p.NumberOfRounds,
				p.BitLength,
				p.Curve,
				p.Provider,
			).WithTranscript(tr)
			rc.Proofs[i], errs[i] = bp.Prove()
		})
	}

	executor.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	return rc, nil
}

// RangeCorrectnessVerifier manages the verification of a set of range proofs.
type RangeCorrectnessVerifier struct {
	// suite is the Fiat-Shamir hash suite. Nil selects SHA2-256.
	suite hashsuite.Suite
	// Commitments is the set of Pedersen commitments being verified.
	Commitments []*math.G1
	// PedersenParameters are the generators (G, H).
	PedersenParameters []*math.G1
	// LeftGenerators are the generators for the left vector.
	LeftGenerators []*math.G1
	// RightGenerators are the generators for the right vector.
	RightGenerators []*math.G1
	// BitLength is the maximum bit length of the values.
	BitLength uint64
	// NumberOfRounds is log2 of the bit length.
	NumberOfRounds uint64
	// P is an auxiliary generator.
	P *math.G1
	// Q is an auxiliary generator.
	Q *math.G1
	// Curve is the mathematical curve.
	Curve *math.Curve
	// Provider creates a fresh Executor for each Prove call.
	// If nil, DefaultProvider (SerialProvider) is used.
	Provider executor.ExecutorProvider
	// transcript is the root transcript given by the caller (see WithTranscript).
	transcript *fiatshamir.Transcript
}

// WithHashSuite sets the Fiat-Shamir hash suite. A nil suite selects SHA2-256.
func (v *RangeCorrectnessVerifier) WithHashSuite(s hashsuite.Suite) *RangeCorrectnessVerifier {
	v.suite = s

	return v
}

// NewRangeCorrectnessVerifier returns a new RangeCorrectnessVerifier.
// exec controls how independent range proofs are verified; pass nil
// to use SerialExecutor (equivalent to the previous behaviour).
func NewRangeCorrectnessVerifier(
	pedersenParameters, leftGenerators, rightGenerators []*math.G1,
	P, Q *math.G1,
	bitLength, rounds uint64,
	curve *math.Curve,
	provider executor.ExecutorProvider,
) *RangeCorrectnessVerifier {
	if provider == nil {
		provider = executor.DefaultProvider
	}

	return &RangeCorrectnessVerifier{
		PedersenParameters: pedersenParameters,
		LeftGenerators:     leftGenerators,
		RightGenerators:    rightGenerators,
		P:                  P,
		Q:                  Q,
		BitLength:          bitLength,
		NumberOfRounds:     rounds,
		Curve:              curve,
		Provider:           provider,
	}
}

// WithTranscript sets the root transcript the range proofs are checked against, built exactly as
// the prover's was (see RangeCorrectnessProver.WithTranscript). It returns the receiver.
func (v *RangeCorrectnessVerifier) WithTranscript(tr *fiatshamir.Transcript) *RangeCorrectnessVerifier {
	v.transcript = tr

	return v
}

// Transcript returns the root transcript set by WithTranscript, or nil.
func (v *RangeCorrectnessVerifier) Transcript() *fiatshamir.Transcript {
	return v.transcript
}

// Verify checks if the provided set of range proofs is valid. It fails with
// fiatshamir.ErrMissingTranscript if no root was set.
func (v *RangeCorrectnessVerifier) Verify(rc *RangeCorrectness) error {
	if v.transcript == nil {
		return fiatshamir.ErrMissingTranscript
	}
	if rc == nil || len(rc.Proofs) != len(v.Commitments) {
		return errors.New("invalid range proof")
	}

	n := len(rc.Proofs)
	executor := v.Provider.New()
	errs := make([]error, n)

	for i := range n {
		// Derived here, not inside the task, so each task owns its transcript.
		tr := v.transcript.CloneWithIndex(outputLabel, i)
		executor.Submit(func() {
			if rc.Proofs[i] == nil {
				errs[i] = errors.Errorf("invalid range proof: nil proof at index %d", i)

				return
			}

			bv := NewRangeVerifier(
				v.Commitments[i],
				v.PedersenParameters,
				v.LeftGenerators,
				v.RightGenerators,
				v.P,
				v.Q,
				v.NumberOfRounds,
				v.BitLength,
				v.Curve,
				v.Provider,
			).WithTranscript(tr)

			errs[i] = bv.Verify(rc.Proofs[i])
		})
	}

	executor.Wait()

	for i, err := range errs {
		if err != nil {
			return errors.Wrapf(err, "invalid range proof at index %d", i)
		}
	}

	return nil
}
