/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/statedelta"
)

// Message types stamped on the endorsement envelopes exchanged over an FSC session. They travel in
// the versioned envelope of token/services/utils/json/session, so a receiver rejects a message of
// the wrong type or protocol version before decoding the body.
const (
	// typeEndorseRequest is the initiator's request to an endorser.
	typeEndorseRequest = "evm.endorse.request"
	// typeEndorseResponse is the endorser's reply carrying the delta it built and its signature.
	typeEndorseResponse = "evm.endorse.response"

	// ErrCodeStalePublicParams is carried on EndorseResponse.ErrCode when the responder refused
	// because its local public parameters lag behind the chain, so the initiator can classify the
	// failure via errors.Is(err, ErrStalePublicParams) across the wire.
	ErrCodeStalePublicParams = "stale_public_params"

	// Wire payload size bounds enforced by EndorseRequest.Validate before any validation or
	// translation work runs.
	maxTokenRequestBytes = 4 << 20 // 4 MiB
	maxSetupParamsBytes  = 1 << 20 // 1 MiB
)

// RequestKind selects which of the two protocols an EndorseRequest carries. Both travel over the same
// message type and reach the same registered Responder (FSC routes a session to a responder by the
// initiating view's Go type alone, and RequestApproval and SetupPublicParams share one Initiator type -
// see registerEndorser's doc comment in driver.go), so the responder tells them apart by this field
// rather than by which view initiated the session.
type RequestKind string

const (
	// KindApproval is an ordinary token-request approval: TokenRequest carries the marshalled request,
	// validated against on-chain token state and the current public parameters.
	KindApproval RequestKind = "approval"
	// KindSetup is a public-parameters setup or update: PublicParamsRaw carries the new parameters,
	// validated structurally but not against any token state, since none is read for a setup delta.
	KindSetup RequestKind = "setup"
)

// EndorseRequest is what the initiator sends to each endorser: the request to validate, the TMS it
// belongs to, and the request anchor. There is deliberately NO digest
// field: an endorser must recompute the StateDelta and its EIP-712 digest from the validated actions
// itself and sign that, never a digest handed to it, or a malicious initiator could get honest
// endorsers to sign a delta that does not match the request they validated.
type EndorseRequest struct {
	// Kind selects which of TokenRequest or PublicParamsRaw is populated, and which validation and
	// translation path the responder runs.
	Kind RequestKind `json:"kind"`
	// TokenRequest is the marshalled token request the endorser validates and translates. Populated
	// only when Kind is KindApproval.
	TokenRequest []byte `json:"token_request,omitempty"`
	// PublicParamsRaw is the new public parameters' raw serialized bytes. Populated only when Kind is
	// KindSetup.
	PublicParamsRaw []byte `json:"public_params_raw,omitempty"`
	// TMSID identifies the token management system (network, channel, namespace) the request targets.
	TMSID token2.TMSID `json:"tms_id"`
	// Anchor is the token-request anchor (the SDK transaction id), the RequestAnchor validation and
	// translation are bound to.
	Anchor string `json:"anchor"`
	// SetupAuthorization is a current issuer's signature over SetupAuthorizationMessage. Populated
	// only when Kind is KindSetup, and required unless the chain holds no parameters yet.
	SetupAuthorization *SetupAuthorization `json:"setup_authorization,omitempty"`
}

// SetupAuthorization proves that a current issuer approved a public-parameters update.
type SetupAuthorization struct {
	// Signer is the identity of the issuer that produced Signature.
	Signer []byte `json:"signer"`
	// Signature is the issuer's detached signature over SetupAuthorizationMessage.
	Signature []byte `json:"signature"`
}

// Validate checks the request carries the fields an endorser needs before it does any work.
func (r *EndorseRequest) Validate() error {
	if len(r.Anchor) == 0 {
		return errors.New("endorse request: empty anchor")
	}
	if len(r.TMSID.Network) == 0 || len(r.TMSID.Namespace) == 0 {
		return errors.Errorf("endorse request: incomplete tms id [%s]", r.TMSID)
	}
	switch r.Kind {
	case KindApproval:
		if len(r.TokenRequest) == 0 {
			return errors.New("endorse request: empty token request")
		}
		if len(r.TokenRequest) > maxTokenRequestBytes {
			return errors.Errorf("endorse request: token request too large (%d bytes exceeds %d)",
				len(r.TokenRequest), maxTokenRequestBytes)
		}
		if len(r.PublicParamsRaw) != 0 {
			return errors.New("endorse request: approval request must not carry public parameters")
		}
		if r.SetupAuthorization != nil {
			return errors.New("endorse request: approval request must not carry a setup authorization")
		}
	case KindSetup:
		if len(r.PublicParamsRaw) == 0 {
			return errors.New("endorse request: empty public parameters")
		}
		if len(r.PublicParamsRaw) > maxSetupParamsBytes {
			return errors.Errorf("endorse request: public parameters too large (%d bytes exceeds %d)",
				len(r.PublicParamsRaw), maxSetupParamsBytes)
		}
		if len(r.TokenRequest) != 0 {
			return errors.New("endorse request: setup request must not carry a token request")
		}
		if a := r.SetupAuthorization; a != nil && (len(a.Signer) == 0 || len(a.Signature) == 0) {
			return errors.New("endorse request: incomplete setup authorization")
		}
	default:
		return errors.Errorf("endorse request: unknown kind [%s]", r.Kind)
	}

	return nil
}

// EndorseResponse is the endorser's reply. On success it carries the StateDelta this endorser
// translated the request into, the 65-byte {r,s,v} signature over that delta's EIP-712 digest, and
// the Ethereum address it signed with (a hint for the initiator; the initiator still recovers the
// address from the signature and does not trust this field for authorization). On failure Err
// carries the reason and the rest is empty.
//
// The delta travels back rather than being rebuilt by the initiator, mirroring Fabric, where the
// RWSet reaches the client inside the endorsers' proposal responses. Producing it is validation work,
// and validation is what this flow delegates to the endorsers; an initiator that rebuilt it would be
// repeating every endorser's job to learn something the quorum already decided.
type EndorseResponse struct {
	// Delta is the StateDelta this endorser built from the request it validated, and the message its
	// signature covers. The initiator takes the delta from here, requires a threshold of endorsers to
	// have signed the same one, and encodes that into the transaction.
	Delta *statedelta.StateDelta `json:"delta,omitempty"`
	// Signature is the 65-byte {r,s,v} endorsement over Delta's digest, empty on failure.
	Signature []byte `json:"signature,omitempty"`
	// EndorserAddress is the 0x-prefixed address the endorser signed with, for diagnostics.
	EndorserAddress string `json:"endorser_address,omitempty"`
	// Err is a non-empty human-readable reason when the endorser declined to sign.
	Err string `json:"err,omitempty"`
	// ErrCode carries an optional machine-readable error code (such as ErrCodeStalePublicParams) so
	// sentinel identity survives JSON serialization across the wire.
	ErrCode string `json:"err_code,omitempty"`
}

// Error returns the endorser's failure as an error, or nil when the response is a success. A reply
// carrying a signature but no delta is a failure too: there is nothing for the initiator to verify
// the signature against, so it cannot be counted toward a quorum.
func (r *EndorseResponse) Error() error {
	if len(r.Err) != 0 {
		if r.ErrCode == ErrCodeStalePublicParams {
			return errors.Wrap(ErrStalePublicParams, r.Err)
		}

		return errors.New(r.Err)
	}
	if len(r.Signature) == 0 {
		return errors.New("endorse response: neither signature nor error present")
	}
	if r.Delta == nil {
		return errors.New("endorse response: signature without a state delta")
	}

	return nil
}
