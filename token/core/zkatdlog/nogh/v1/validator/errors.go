/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package validator

import (
	"github.com/LFDT-Panurus/panurus/token/core/common"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var (
	// errInvalidInputs is returned when the number of token inputs is invalid
	errInvalidInputs = errors.New("invalid number of token inputs, expected at least 1")
	// errSameOwnerNotEnabled is returned when a transfer action uses a same-owner signature that is not enabled.
	errSameOwnerNotEnabled = errors.New("same-owner signature not enabled")
	// errMissingIssuer is returned when an issuer is missing on a redeem action
	errMissingIssuer = errors.New("On Redeem action, must have at least one issuer")
	// errFabTokenNotFound is returned when the fabtoken token is not found in the witness
	errFabTokenNotFound = errors.New("fabtoken token not found in witness")
	// errCommitmentMismatch is returned when the recomputed commitment does not match
	errCommitmentMismatch = errors.New("recomputed commitment does not match")
	// errOwnersMismatch is returned when the owners do not correspond
	errOwnersMismatch = errors.New("owners do not correspond")
	// errInvalidHTLCAction is returned when an HTLC action is invalid
	errInvalidHTLCAction = errors.New("invalid transfer action: an htlc script only transfers the ownership of a token")
	// errHTLCOutputNotFound is returned when the HTLC output is not found
	errHTLCOutputNotFound = errors.New("invalid transfer action: an htlc script only transfers the ownership of a token, output not found")
	// errIssueVerificationFailed is returned when issue verification fails
	errIssueVerificationFailed = errors.New("failed to verify issue")
	// errIssuerNotAuthorized is returned when the issuer is not authorized
	errIssuerNotAuthorized = common.ErrIssuerNotAuthorized
	// errInvalidZKP  is returned when the zk proof is not valid
	errInvalidZKP = errors.New("invalid zero-knowledge proof")
)
