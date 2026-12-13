/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import "github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

// Validation error types for CSP operations.
// They let this package and its tests tell validation failures apart with
// errors.Is().
var (
	// errNilCurve indicates that a required curve parameter is nil.
	errNilCurve = errors.New("curve cannot be nil")

	// errInvalidCurve indicates that the curve is invalid or unsupported.
	errInvalidCurve = errors.New("invalid curve")

	// errNilCommitment indicates that a required commitment is nil.
	errNilCommitment = errors.New("commitment cannot be nil")

	// errNilValue indicates that a required value is nil.
	errNilValue = errors.New("value cannot be nil")

	// errNilRandomness indicates that required randomness is nil.
	errNilRandomness = errors.New("randomness cannot be nil")

	// errNilProof indicates that a proof parameter is nil.
	errNilProof = errors.New("proof cannot be nil")

	// errInvalidLength indicates that a slice has an incorrect length.
	errInvalidLength = errors.New("invalid length")

	// errInvalidBitCount indicates that the number of bits is invalid.
	errInvalidBitCount = errors.New("invalid number of bits")

	// errWrongCurveID indicates that an element belongs to a different curve.
	errWrongCurveID = errors.New("wrong curve ID")
)
