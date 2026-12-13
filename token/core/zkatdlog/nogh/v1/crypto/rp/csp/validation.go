/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	mathlib "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/math"
)

// validateCurve checks if the curve is non-nil and supported.
func validateCurve(curve *mathlib.Curve) error {
	if curve == nil {
		return errNilCurve
	}
	if curve.GroupOrder == nil {
		return errors.Wrapf(errInvalidCurve, "group order cannot be nil")
	}
	if curve.GenG1 == nil {
		return errors.Wrapf(errInvalidCurve, "generator G1 cannot be nil")
	}

	return nil
}

// validateG1Slice checks if a slice of G1 elements is valid: non-nil slice, correct
// length, and every element passes math.CheckElements (non-nil, correct curve, not
// the point at infinity).  An identity element in a generator or proof position
// collapses the commitment scheme and must be rejected.
func validateG1Slice(name string, elements []*mathlib.G1, curve *mathlib.Curve, expectedLen int) error {
	if elements == nil {
		return errors.Errorf("%s cannot be nil", name)
	}
	if expectedLen > 0 && len(elements) != expectedLen {
		return errors.Wrapf(errInvalidLength, "%s expected %d, got %d", name, expectedLen, len(elements))
	}
	if err := math.CheckElements(elements, curve.ID(), uint64(len(elements))); err != nil {
		return errors.Wrapf(err, "%s validation failed", name)
	}

	return nil
}

// validateZrSlice checks if a slice of Zr elements is valid using the math package utilities.
func validateZrSlice(name string, elements []*mathlib.Zr, curve *mathlib.Curve, expectedLen int) error {
	if elements == nil {
		return errors.Errorf("%s cannot be nil", name)
	}
	if expectedLen > 0 && len(elements) != expectedLen {
		return errors.Wrapf(errInvalidLength, "%s expected %d, got %d", name, expectedLen, len(elements))
	}
	if err := math.CheckZrElements(elements, curve.ID(), uint64(len(elements))); err != nil {
		return errors.Wrapf(err, "%s validation failed", name)
	}

	return nil
}

// validateCSPProverInputs validates all inputs for CSP prover.
func validateCSPProverInputs(curve *mathlib.Curve, p *prover) error {
	if err := validateCurve(curve); err != nil {
		return errors.Wrapf(err, "invalid curve")
	}
	if p.Commitment == nil {
		return errNilCommitment
	}
	if p.Value == nil {
		return errNilValue
	}

	if p.NumberOfRounds == 0 || p.NumberOfRounds >= 63 {
		return errors.Errorf("invalid number of rounds [%d]", p.NumberOfRounds)
	}
	expected := 1 << p.NumberOfRounds
	if err := validateG1Slice("generators", p.Generators, curve, expected); err != nil {
		return err
	}
	if err := validateZrSlice("linear form", p.LinearForm, curve, expected); err != nil {
		return err
	}
	if err := validateZrSlice("witness", p.witness, curve, expected); err != nil {
		return err
	}

	return nil
}

// validateCSPVerifierInputs validates all inputs for CSP verifier.
func validateCSPVerifierInputs(curve *mathlib.Curve, v *verifier) error {
	if err := validateCurve(curve); err != nil {
		return errors.Wrapf(err, "invalid curve")
	}
	if v.Commitment == nil {
		return errNilCommitment
	}
	if v.Value == nil {
		return errNilValue
	}

	if v.NumberOfRounds == 0 || v.NumberOfRounds >= 63 {
		return errors.Errorf("invalid number of rounds [%d]", v.NumberOfRounds)
	}
	expected := 1 << v.NumberOfRounds
	if err := validateG1Slice("generators", v.Generators, curve, expected); err != nil {
		return err
	}
	if err := validateZrSlice("linear form", v.LinearForm, curve, expected); err != nil {
		return err
	}

	return nil
}

// maxCSPRounds bounds the number of folding rounds a CSP proof's Left/Right/VLeft/VRight
// slices may contain when expectedRounds is not independently known (see validateRangeProof,
// which calls validateCSPProof with expectedRounds derived from the proof itself). The real
// bound is NumberOfBits<=64 (validateRange{Prover,Verifier}Inputs) => witSize=2*64+4=132 =>
// next-power-of-two paddedSize=256 => 8 rounds; 16 leaves headroom without letting an
// attacker-chosen round count grow unbounded before the PP-derived check in verifier.Verify.
const maxCSPRounds = 16

// validateCSPProof validates the structure of a CSP proof.
// proof.Left and proof.Right are prover-supplied folding commitments that are used
// directly in the verifier equation; admitting the identity element (infinity) would
// neutralise the corresponding round constraint and weaken range-proof soundness.
// All G1 proof elements are therefore rejected if they are nil, on the wrong curve,
// or the point at infinity — mirroring the check in the IPA verifier.
//
// expectedRounds is authoritative when the caller has it (verifier.Verify passes the
// PP-derived NumberOfRounds). validateRangeProof, however, calls this with
// len(proof.cspProof.Left) — i.e. expectedRounds is read off the very proof being
// validated, making the length check against it vacuous by construction. To still catch a
// malformed/truncated proof at that earlier point, this also checks the four slices are
// mutually consistent in length and within maxCSPRounds, independent of what expectedRounds
// says; verifier.Verify's own call (with a real expectedRounds) keeps relying on the
// authoritative check above it.
func validateCSPProof(curve *mathlib.Curve, proof *cspProof, expectedRounds uint64) error {
	if proof == nil {
		return errNilProof
	}
	if err := validateCurve(curve); err != nil {
		return errors.Wrapf(err, "invalid proof curve")
	}
	if proof.Left == nil {
		return errors.New("proof.Left cannot be nil")
	}
	if uint64(len(proof.Left)) != expectedRounds {
		return errors.Wrapf(errInvalidLength, "proof.Left expected %d, got %d", expectedRounds, len(proof.Left))
	}
	if proof.Right == nil {
		return errors.New("proof.Right cannot be nil")
	}
	if uint64(len(proof.Right)) != expectedRounds {
		return errors.Wrapf(errInvalidLength, "proof.Right expected %d, got %d", expectedRounds, len(proof.Right))
	}
	if err := math.CheckElements(proof.Left, curve.ID(), expectedRounds); err != nil {
		return errors.Wrapf(err, "proof.Left validation failed")
	}
	if err := math.CheckElements(proof.Right, curve.ID(), expectedRounds); err != nil {
		return errors.Wrapf(err, "proof.Right validation failed")
	}
	// For Zr slices, validate length using uint64 comparison
	if uint64(len(proof.VLeft)) != expectedRounds {
		return errors.Wrapf(errInvalidLength, "proof.VLeft expected %d, got %d", expectedRounds, len(proof.VLeft))
	}
	if uint64(len(proof.VRight)) != expectedRounds {
		return errors.Wrapf(errInvalidLength, "proof.VRight expected %d, got %d", expectedRounds, len(proof.VRight))
	}
	if err := math.CheckZrElements(proof.VLeft, curve.ID(), expectedRounds); err != nil {
		return errors.Wrapf(err, "proof.VLeft validation failed")
	}
	if err := math.CheckZrElements(proof.VRight, curve.ID(), expectedRounds); err != nil {
		return errors.Wrapf(err, "proof.VRight validation failed")
	}
	// Belt-and-braces beyond the individual expectedRounds checks above: when
	// expectedRounds itself was read off this proof (validateRangeProof's call), those
	// checks alone are vacuous, so also bound the round count by a small constant
	// independent of expectedRounds. The slices' mutual equality is already implied by
	// each matching expectedRounds above; this only adds the constant bound.
	if uint64(len(proof.Left)) > maxCSPRounds {
		return errors.Wrapf(errInvalidLength, "proof.Left exceeds maximum of %d rounds, got %d", maxCSPRounds, len(proof.Left))
	}

	return nil
}

// validateRangeProverInputs validates all inputs for range proof prover.
func validateRangeProverInputs(curve *mathlib.Curve, p *rangeProver) error {
	if err := validateCurve(curve); err != nil {
		return errors.Wrapf(err, "invalid curve")
	}
	if p.VCommitment == nil {
		return errNilCommitment
	}
	if p.v == nil {
		return errNilValue
	}
	if p.r == nil {
		return errNilRandomness
	}
	if p.NumberOfBits == 0 {
		return errors.Wrapf(errInvalidBitCount, "must be greater than 0")
	}
	if p.NumberOfBits > 64 {
		return errors.Wrapf(errInvalidBitCount, "cannot exceed 64")
	}

	if err := validateG1Slice("VGenerators", p.VGenerators, curve, 2); err != nil {
		return err
	}
	if err := validateG1Slice("AGenerators", p.AGenerators, curve, int(p.NumberOfBits+1)); err != nil {
		return err
	}
	if err := validateG1Slice("BGenerators", p.BGenerators, curve, int(p.NumberOfBits+1)); err != nil {
		return err
	}

	return nil
}

// validateRangeVerifierInputs validates all inputs for range proof verifier.
func validateRangeVerifierInputs(curve *mathlib.Curve, v *rangeVerifier) error {
	if err := validateCurve(curve); err != nil {
		return errors.Wrapf(err, "invalid curve")
	}
	if v.VCommitment == nil {
		return errNilCommitment
	}
	if v.NumberOfBits == 0 {
		return errors.Wrapf(errInvalidBitCount, "must be greater than 0")
	}
	if v.NumberOfBits > 64 {
		return errors.Wrapf(errInvalidBitCount, "cannot exceed 64")
	}

	if err := validateG1Slice("VGenerators", v.VGenerators, curve, 2); err != nil {
		return err
	}
	if err := validateG1Slice("AGenerators", v.AGenerators, curve, int(v.NumberOfBits+1)); err != nil {
		return err
	}
	if err := validateG1Slice("BGenerators", v.BGenerators, curve, int(v.NumberOfBits+1)); err != nil {
		return err
	}

	return nil
}

// validateRangeProof validates the structure of a range proof.
func validateRangeProof(curve *mathlib.Curve, proof *RangeProof) error {
	if proof == nil {
		return errNilProof
	}
	if err := validateCurve(curve); err != nil {
		return errors.Wrapf(err, "invalid curve")
	}
	if proof.pComm == nil {
		return errors.Wrap(errNilCommitment, "proof.pComm cannot be nil")
	}
	if proof.pComm.CurveID() != curve.ID() {
		return errors.Wrapf(errWrongCurveID, "proof.pComm")
	}
	if proof.pComm.IsInfinity() {
		return errors.New("proof.pComm cannot be point at infinity")
	}
	if proof.pokV.A == nil {
		return errors.Wrap(errNilCommitment, "proof.pokV.A cannot be nil")
	}
	if proof.pokV.A.CurveID() != curve.ID() {
		return errors.Wrapf(errWrongCurveID, "proof.pokV.A")
	}
	if proof.pokV.A.IsInfinity() {
		return errors.New("proof.pokV.A cannot be point at infinity")
	}
	if err := validateZrSlice("proof.pokV.Z", proof.pokV.Z, curve, 2); err != nil {
		return err
	}
	if proof.u == nil {
		return errors.Wrap(errNilValue, "proof.u cannot be nil")
	}
	// proof.u is deserialized with an attacker-controlled CurveID; without this
	// check a foreign-curve element reaches rv.Curve.ModSub(proof.u, ...) and
	// panics via a cross-curve backend type assertion (unauthenticated DoS).
	if proof.u.CurveID() != curve.ID() {
		return errors.Wrapf(errWrongCurveID, "proof.u")
	}
	if proof.sComm == nil {
		return errors.Wrap(errNilCommitment, "proof.sComm cannot be nil")
	}
	if proof.sComm.CurveID() != curve.ID() {
		return errors.Wrapf(errWrongCurveID, "proof.sComm")
	}
	if proof.sComm.IsInfinity() {
		return errors.New("proof.sComm cannot be point at infinity")
	}
	if proof.sEval == nil {
		return errors.Wrap(errNilValue, "proof.sEval cannot be nil")
	}
	// Same cross-curve hazard as proof.u: sEval is used in curve arithmetic.
	if proof.sEval.CurveID() != curve.ID() {
		return errors.Wrapf(errWrongCurveID, "proof.sEval")
	}

	return validateCSPProof(curve, &proof.cspProof, uint64(len(proof.cspProof.Left)))
}
