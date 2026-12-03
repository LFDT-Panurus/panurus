/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	mathlib "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/math"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// collapseTrailingEqualPoints folds a maximal trailing run of identical points
// into a single entry whose scalar is the sum of the run's scalars. As MSM is
// linear, MSM(points, scalars) is unchanged.
//
// The CSP generators are power-of-two padded with a trailing run of GenG1, so
// this shrinks the gen_f MSM to its distinct generators. It returns reduced
// views of the inputs and overwrites scalars[start] with the run sum, so the
// caller must not reuse scalars afterwards. The slices are returned unchanged
// when the trailing run has length < 2.
func collapseTrailingEqualPoints(points []*mathlib.G1, scalars []*mathlib.Zr, curve *mathlib.Curve) ([]*mathlib.G1, []*mathlib.Zr) {
	n := len(points)
	if n < 2 {
		return points, scalars
	}

	start := n - 1
	for start > 0 && points[start-1].Equals(points[n-1]) {
		start--
	}
	if start == n-1 {
		return points, scalars // no run to fold
	}

	sum := scalars[start].Copy()
	for i := start + 1; i < n; i++ {
		sum = curve.ModAdd(sum, scalars[i], curve.GroupOrder)
	}
	scalars[start] = sum

	return points[:start+1], scalars[:start+1]
}

// Proof is the non-interactive compressed sigma-protocol proof for a linear
// form evaluation over a Pedersen commitment.
//
// At each of the NumberOfRounds folding steps the prover supplies:
//
//	Left[i]   = MSM(gen_L, wit_R)   — cross-commitment
//	Right[i]  = MSM(gen_R, wit_L)   — cross-commitment
//	VLeft[i]  = ⟨f_L, wit_R⟩       — cross scalar (ModAddMul)
//	VRight[i] = ⟨f_R, wit_L⟩       — cross scalar (ModAddMul)
//
// The verifier reproduces all Fiat-Shamir challenges c_0,…,c_{k-1} and tracks
//
//	C' = c·C + Left  + c²·Right
//	v' = c·v + VLeft + c²·VRight
//
// Then computes gen_f and f_f via a single final MSM / inner-product using the
// coefficient vector s (see cspSVector), and checks
//
//	com_f^{f_f} == gen_f^{val_f}
type Proof struct {
	Left   []*mathlib.G1  // cross commitment MSM(gen_L, wit_R)
	Right  []*mathlib.G1  // cross commitment MSM(gen_R, wit_L)
	VLeft  []*mathlib.Zr  // cross scalar <f_L, wit_R>
	VRight []*mathlib.Zr  // cross scalar <f_R, wit_L>
	Curve  *mathlib.Curve // elliptic curve
}

// cspDomain is the Fiat-Shamir domain label of the inner CSP argument.
const cspDomain = "CSP-v1"

// absorbCSPStatement absorbs the inner CSP's label and the size of its statement into the
// transcript it continues. Prover and verifier both call it on entry; the commitment, linear form
// and value are absorbed right after.
//
// The generators are not absorbed: inside a CSP range proof they are the public parameters'
// generators padded with the curve generator, so the pp hash in the root transcript binds them.
func absorbCSPStatement(tr *fiatshamir.Transcript, generatorCount int) {
	tr.AbsorbLabeled(cspDomain, fiatshamir.Uint64(uint64(generatorCount))) // #nosec G115 -- a slice length
}

// prover instantiates a CSP prover
type prover struct {
	// suite is the Fiat-Shamir hash suite. Nil selects SHA2-256.
	suite          hashsuite.Suite
	Generators     []*mathlib.G1  // Generators for pedersen commitment
	NumberOfRounds uint64         // log(length of vectors), assume power of 2
	Commitment     *mathlib.G1    // Commitment to the witness
	LinearForm     []*mathlib.Zr  // Linear function
	Value          *mathlib.Zr    // Claimed value of linear function over witness
	Curve          *mathlib.Curve // Curve identifier
	witness        []*mathlib.Zr  // opening for the commitment

	// realLen is an optional hint: the number of leading "real" entries, i.e. the
	// prefix [0, realLen) of Generators/LinearForm/witness before the caller's
	// power-of-two padding. When rp.go builds the statement it pads the tail
	// [realLen, 2^NumberOfRounds) with witness=0, LinearForm=0 and Generators=GenG1.
	// A valid hint (0 < realLen < N and realLen > N/2) lets Prove() take a faster
	// round-0 path that skips the zero terms and collapses the duplicated GenG1
	// generators. The result is byte-identical to the full path, so the proof and
	// transcript are unchanged. Zero (the default) disables the optimization.
	realLen uint64

	// transcript is the Fiat-Shamir transcript given by the caller (see WithTranscript).
	transcript *fiatshamir.Transcript
}

// WithTranscript sets the transcript Prove continues: the transcript of the enclosing CSP range
// proof, at the point where it hands over to the inner CSP. It returns the receiver.
func (p *prover) WithTranscript(tr *fiatshamir.Transcript) *prover {
	p.transcript = tr

	return p
}

// Prove generates a CSP proof. Generators, LinearForm, and witness must all
// have length exactly 2^NumberOfRounds.
//
// Per-round folding rules (c is the Fiat-Shamir challenge):
//
//	gen'_j = gen_L[j] + c · gen_R[j]
//	f'_j   = f_L[j]   + c · f_R[j]
//	w'_j   = c · w_L[j] + w_R[j]
func (p *prover) Prove() (*Proof, error) {
	// Validate all inputs
	if err := validateCSPProverInputs(p.Curve, p); err != nil {
		return nil, errors.Wrap(err, "invalid CSP prover inputs")
	}

	// Continue the transcript given by the caller.
	if p.transcript == nil {
		return nil, fiatshamir.ErrMissingTranscript
	}
	tr := p.transcript
	absorbCSPStatement(tr, len(p.Generators))

	tr.Absorb(p.Commitment.Bytes())
	for _, f := range p.LinearForm {
		tr.Absorb(f.Bytes())
	}
	tr.Absorb(p.Value.Bytes())

	left := make([]*mathlib.G1, p.NumberOfRounds)
	right := make([]*mathlib.G1, p.NumberOfRounds)
	vLeft := make([]*mathlib.Zr, p.NumberOfRounds)
	vRight := make([]*mathlib.Zr, p.NumberOfRounds)

	// Working copies — G1 Add mutates the receiver in-place, so deep-copy generators.
	// Zr values are replaced by ModAdd/ModMul (pointer swap), so shallow copy suffices.
	generators := make([]*mathlib.G1, len(p.Generators))
	for i, g := range p.Generators {
		generators[i] = g.Copy()
	}

	linearForm := make([]*mathlib.Zr, len(p.LinearForm))
	for i, f := range p.LinearForm {
		linearForm[i] = f.Copy()
	}

	witness := make([]*mathlib.Zr, len(p.witness))
	for i, w := range p.witness {
		witness[i] = w.Copy()
	}

	one := math.One(p.Curve)

	for i := range p.NumberOfRounds {
		n := len(generators) / 2

		// Fast round-0 path: rp.go pads the tail [realLen, N) with witness=0,
		// LinearForm=0 and Generators=GenG1, and realLen > N/2 so the whole
		// padding lies in the second half. Only round 0 sees this structure (the
		// fold densifies everything afterwards). nzR is the count of "real"
		// columns whose right-half partner is not padding. The results below are
		// value-identical to the full path — zero terms vanish and the duplicated
		// GenG1 generators collapse by distributivity — so the transcript and the
		// emitted proof are unchanged.
		fastRound0 := i == 0 && p.realLen > uint64(n) && p.realLen < uint64(len(generators))
		nzR := n
		if fastRound0 {
			nzR = int(p.realLen) - n // #nosec G115 -- 0 < realLen-n < n by the guard above
		}

		if fastRound0 {
			// left = MSM(gen_L, wit_R): wit_R is zero beyond nzR.
			left[i] = smallMSM(p.Curve, generators[:nzR], witness[n:n+nzR])

			// right = MSM(gen_R, wit_L): the gen_R tail is a run of GenG1, so
			//   right = MSM(gen_R[:nzR], wit_L[:nzR]) + (Σ_{j≥nzR} wit_L[j])·GenG1.
			tailSum := p.Curve.NewZrFromInt(0)
			for j := nzR; j < n; j++ {
				tailSum = p.Curve.ModAdd(tailSum, witness[j], p.Curve.GroupOrder)
			}
			rPoints := make([]*mathlib.G1, 0, nzR+1)
			rScalars := make([]*mathlib.Zr, 0, nzR+1)
			rPoints = append(rPoints, generators[n:n+nzR]...)
			rScalars = append(rScalars, witness[:nzR]...)
			rPoints = append(rPoints, p.Curve.GenG1)
			rScalars = append(rScalars, tailSum)
			right[i] = smallMSM(p.Curve, rPoints, rScalars)

			// vLeft = ⟨f_L, wit_R⟩: wit_R zero beyond nzR.
			// vRight = ⟨f_R, wit_L⟩: f_R zero beyond nzR.
			vLeft[i] = math.InnerProduct(linearForm[:nzR], witness[n:n+nzR], p.Curve)
			vRight[i] = math.InnerProduct(linearForm[n:n+nzR], witness[:nzR], p.Curve)
		} else {
			// Cross-commitments via MSM:
			//   left[i]  = MSM(gen_L, wit_R)   gen_L = generators[:n], wit_R = witness[n:]
			//   right[i] = MSM(gen_R, wit_L)   gen_R = generators[n:], wit_L = witness[:n]
			left[i] = smallMSM(p.Curve, generators[:n], witness[n:])
			right[i] = smallMSM(p.Curve, generators[n:], witness[:n])

			// Cross scalar products via ModAddMul (scalar-field MSM):
			//   vLeft[i]  = ⟨f_L, wit_R⟩
			//   vRight[i] = ⟨f_R, wit_L⟩
			vLeft[i] = math.InnerProduct(linearForm[:n], witness[n:], p.Curve)
			vRight[i] = math.InnerProduct(linearForm[n:], witness[:n], p.Curve)
		}

		// Absorb cross terms into transcript, then squeeze challenge.
		tr.Absorb(left[i].Bytes())
		tr.Absorb(right[i].Bytes())
		tr.Absorb(vLeft[i].Bytes())
		tr.Absorb(vRight[i].Bytes())

		c, err := tr.Squeeze()
		if err != nil {
			return nil, errors.New("unable to generate challenge")
		}

		// Fold generators:  gen'[j] = gen_L[j] + c · gen_R[j]
		// Fold linear form: f'[j]   = f_L[j]   + c · f_R[j]
		// Fold witness:     w'[j]   = c · w_L[j] + w_R[j]
		//
		// For the padded tail (j ≥ nzR, only in the fast round-0 path) the
		// right-half partners are gen_R=GenG1, f_R=0, w_R=0, so the fold reduces
		// to gen'[j]=gen_L[j]+c·GenG1 (a shared point-add), f'[j]=f_L[j] (a no-op)
		// and w'[j]=c·w_L[j] (a single mul).
		var cG *mathlib.G1
		if fastRound0 {
			cG = p.Curve.GenG1.Mul(c) // the single shared c·GenG1
		}
		for j := range n {
			if j < nzR {
				// gen'[j] = 1·gen_L[j] + c·gen_R[j], zero allocations
				generators[j].Mul2InPlace(one, generators[n+j], c)

				p.Curve.ModAddMul2InPlace(
					linearForm[j],
					one, linearForm[j],
					c, linearForm[n+j],
					p.Curve.GroupOrder,
				)

				p.Curve.ModAddMul2InPlace(
					witness[j],
					c, witness[j],
					witness[n+j], one,
					p.Curve.GroupOrder,
				)
			} else {
				// Padded tail (fast round 0 only).
				generators[j].Add(cG)                                                // gen'[j] = gen_L[j] + c·GenG1
				p.Curve.ModMulInPlace(witness[j], c, witness[j], p.Curve.GroupOrder) // w'[j] = c·w_L[j]
				// linearForm'[j] = f_L[j] + c·0 = f_L[j]: unchanged, no-op.
			}
		}

		generators = generators[:n]
		linearForm = linearForm[:n]
		witness = witness[:n]
	}

	return &Proof{
		Left:   left,
		Right:  right,
		VLeft:  vLeft,
		VRight: vRight,
		Curve:  p.Curve,
	}, nil
}

// verifier verifies a Proof against a public statement.
type verifier struct {
	Commitment     *mathlib.G1   // Pedersen commitment C = MSM(gen, w)
	Generators     []*mathlib.G1 // Commitment generators
	LinearForm     []*mathlib.Zr // Coefficients of the linear form f
	Value          *mathlib.Zr   // Claimed evaluation v = ⟨f, w⟩
	NumberOfRounds uint64        // log₂(vector length)
	Curve          *mathlib.Curve
	transcript     *fiatshamir.Transcript // given by the caller (see WithTranscript)
}

// WithTranscript sets the transcript Verify continues, built exactly as the prover's was. It
// returns the receiver.
func (v *verifier) WithTranscript(tr *fiatshamir.Transcript) *verifier {
	v.transcript = tr

	return v
}

// Verify checks that proof is a valid CSP proof for the statement
// (Commitment, Generators, LinearForm, Value).
// Then it computes gen_final and f_final via a single final MSM using the coefficient
// vector s (see cspSVector), and checks:
//
//	com_f^{f_f} == gen_f^{val_f}
//
// This holds iff there exists w_f : com_f = MSM(gen_f, w_f) ∧ val_f = f_f · w_f.
// This is similar to the optimisation used in Bulletproof verifier:
// See: Page 17, Section 3, https://eprint.iacr.org/2017/1066.pdf
func (v *verifier) Verify(proof *Proof) error {
	// Validate verifier inputs
	if err := validateCSPVerifierInputs(v.Curve, v); err != nil {
		return errors.Wrap(err, "invalid CSP verifier inputs")
	}

	// Validate proof structure
	if err := validateCSPProof(v.Curve, proof, v.NumberOfRounds); err != nil {
		return errors.Wrap(err, "invalid CSP proof")
	}

	// Continue the transcript given by the caller — must mirror Prove() exactly.
	if v.transcript == nil {
		return fiatshamir.ErrMissingTranscript
	}
	tr := v.transcript
	absorbCSPStatement(tr, len(v.Generators))

	tr.Absorb(v.Commitment.Bytes())
	for _, f := range v.LinearForm {
		tr.Absorb(f.Bytes())
	}
	tr.Absorb(v.Value.Bytes())

	// Replay transcript to collect all challenges and update the value
	// accumulator. The commitment folding is deferred to a single MSM below.
	challenges := make([]*mathlib.Zr, v.NumberOfRounds)
	val := v.Value.Copy()
	one := math.One(v.Curve)

	cSq := v.Curve.NewZrFromInt(0)

	for i := range v.NumberOfRounds {
		// Absorb cross terms (same order as Prove()).
		tr.Absorb(proof.Left[i].Bytes())
		tr.Absorb(proof.Right[i].Bytes())
		tr.Absorb(proof.VLeft[i].Bytes())
		tr.Absorb(proof.VRight[i].Bytes())

		c, err := tr.Squeeze()
		if err != nil {
			return errors.New("unable to recompute challenge")
		}
		challenges[i] = c

		// Update value: v' = c·v + VLeft[i] + c²·VRight[i]
		// (scalar-only; no G1 allocations)
		v.Curve.ModMulInPlace(cSq, c, c, v.Curve.GroupOrder)

		v.Curve.ModAddMul3InPlace(
			val,
			c, val,
			proof.VLeft[i], one,
			cSq, proof.VRight[i],
			v.Curve.GroupOrder,
		)
	}

	// Batch-compute the folded commitment via a single MSM, replacing the
	// sequential Mul+Add loop that allocated one G1 per round.
	k := int(v.NumberOfRounds) // #nosec G115

	suffProd := make([]*mathlib.Zr, k)
	suffProd[k-1] = one

	for i := k - 2; i >= 0; i-- {
		suffProd[i] = v.Curve.NewZrFromInt(0)
		v.Curve.ModMulInPlace(suffProd[i], suffProd[i+1], challenges[i+1], v.Curve.GroupOrder)
	}

	sC := v.Curve.NewZrFromInt(0)
	v.Curve.ModMulInPlace(sC, challenges[0], suffProd[0], v.Curve.GroupOrder)

	// Build flat (point, scalar) slices: C₀, then (L_i, R_i) for each round.
	comPoints := make([]*mathlib.G1, 0, 2*k+1)
	comScalars := make([]*mathlib.Zr, 0, 2*k+1)

	comPoints = append(comPoints, v.Commitment)
	comScalars = append(comScalars, sC)

	cSqScratch := v.Curve.NewZrFromInt(0)
	mulScratch := v.Curve.NewZrFromInt(0)

	for i := range k {
		v.Curve.ModMulInPlace(cSqScratch, challenges[i], challenges[i], v.Curve.GroupOrder)

		comPoints = append(comPoints, proof.Left[i])
		comScalars = append(comScalars, suffProd[i])

		v.Curve.ModMulInPlace(mulScratch, cSqScratch, suffProd[i], v.Curve.GroupOrder)

		comPoints = append(comPoints, proof.Right[i])
		comScalars = append(comScalars, mulScratch.Copy())
	}

	// Compute the coefficient vector s such that
	//   gen_f = sum_i s[i] · gen[i]   and   f_f = sum_i s[i] · f[i]
	// then evaluate both via a single MSM and a single inner product.
	n := 1 << v.NumberOfRounds
	s := sVector(n, challenges, v.Curve)

	// f_f = ⟨s, LinearForm⟩  (scalar-field MSM via ModAddMul).
	// Computed before the gen_f collapse below, which may truncate s in place.
	fF := math.InnerProduct(s, v.LinearForm, v.Curve)

	// gen_f = MSM(Generators, s). The generators are power-of-two padded with a
	// trailing run of GenG1; fold it away so the MSM runs over distinct points.
	genPoints, genScalars := collapseTrailingEqualPoints(v.Generators, s, v.Curve)

	// Final check: com^{f_f} == gen_f^{val}, where com = MSM(comPoints, comScalars)
	// and gen_f = MSM(genPoints, genScalars). Since MSM is linear this is the same as
	//   MSM(comPoints ∪ genPoints, [comScalars·f_f, genScalars·(−val)]) == identity,
	// so we pre-scale the two scalar vectors (field muls), concatenate, and run a
	// single MSM instead of two MSMs plus two EC scalar multiplications.
	negVal := v.Curve.ModNeg(val, v.Curve.GroupOrder)

	allPoints := make([]*mathlib.G1, 0, len(comPoints)+len(genPoints))
	allScalars := make([]*mathlib.Zr, 0, len(comPoints)+len(genPoints))
	for i := range comPoints {
		allPoints = append(allPoints, comPoints[i])
		allScalars = append(allScalars, v.Curve.ModMul(comScalars[i], fF, v.Curve.GroupOrder))
	}
	for i := range genPoints {
		allPoints = append(allPoints, genPoints[i])
		allScalars = append(allScalars, v.Curve.ModMul(genScalars[i], negVal, v.Curve.GroupOrder))
	}

	if !smallMSM(v.Curve, allPoints, allScalars).IsInfinity() {
		return errors.New("CSP proof verification failed")
	}

	return nil
}

// sVector computes the length-n coefficient vector s such that the
// final folded generator gen_f = sum_i s[i] · gen[i].
//
// Under the folding rule gen'_j = gen_L[j] + c_r · gen_R[j], after k=log₂(n)
// rounds with challenges c_0,…,c_{k-1}:
//
//	s[i] = ∏_{r=0}^{k-1} c_r^{ bit(i, k-1-r) }
//
// where bit(i,m) is the m-th bit of i (0 = LSB). The vector is built in O(n)
// multiplications using the recurrence: s[i + 2^r] = s[i] · c_{k-1-r}.
func sVector(n int, challenges []*mathlib.Zr, curve *mathlib.Curve) []*mathlib.Zr {
	k := len(challenges)
	s := make([]*mathlib.Zr, n)

	s[0] = math.One(curve)

	for i := 1; i < n; i++ {
		s[i] = curve.NewZrFromInt(0)
	}

	for r := range k {
		halfLen := 1 << r      // number of entries already filled
		c := challenges[k-1-r] // reverse order matches bit(i, k-1-r)
		for i := range halfLen {
			curve.ModMulInPlace(s[i+halfLen], s[i], c, curve.GroupOrder)
		}
	}

	return s
}
