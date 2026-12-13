/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import "github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

var (
	// ErrEmptyType is returned when a token type is empty.
	ErrEmptyType = errors.New("missing Type")
	// ErrEmptyValue is returned when a token value is nil.
	ErrEmptyValue = errors.New("missing Value")
	// errEmptyBlindingFactor is returned when a token blinding factor is nil.
	errEmptyBlindingFactor = errors.New("missing BlindingFactor")
	// errMissingIssuer is returned when an issuer is required but missing.
	errMissingIssuer = errors.New("missing Issuer")
	// errUnexpectedIssuer is returned when an issuer is present but should not be.
	errUnexpectedIssuer = errors.New("issuer should not be there")
	// ErrEmptyOwner is returned when a token owner is empty.
	ErrEmptyOwner = errors.New("token owner cannot be empty")
	// ErrEmptyTokenData is returned when token data is nil.
	ErrEmptyTokenData = errors.New("token data cannot be empty")
	// errNilCommitElement is returned when trying to commit a nil element.
	errNilCommitElement = errors.New("cannot commit a nil element")
	// errTokenMismatch is returned when a token commitment does not match its metadata.
	errTokenMismatch = errors.New("cannot retrieve token in the clear: output does not match provided opening")
	// ErrMissingFabToken is returned when the Fabtoken output is missing in an upgrade witness.
	ErrMissingFabToken = errors.New("missing FabToken")
	// ErrMissingFabTokenOwner is returned when the Fabtoken owner is empty.
	ErrMissingFabTokenOwner = errors.New("missing FabToken.Owner")
	// ErrMissingFabTokenType is returned when the Fabtoken type is empty.
	ErrMissingFabTokenType = errors.New("missing FabToken.Type")
	// ErrMissingFabTokenQuantity is returned when the Fabtoken quantity is empty.
	ErrMissingFabTokenQuantity = errors.New("missing FabToken.Quantity")
	// ErrMissingUpgradeBlindingFactor is returned when the blinding factor is missing in an upgrade witness.
	ErrMissingUpgradeBlindingFactor = errors.New("missing BlindingFactor")
)
