/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package endorsement

import (
	"context"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	session2 "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/statedelta"
)

// receiveTimeout bounds how long a responder waits for the request on its session before giving up.
const receiveTimeout = 30 * time.Second

// maxWireRequestBytes caps the raw JSON envelope frame accepted by Responder.Call before
// json.Unmarshal runs, preventing an unauthenticated/unauthorized peer from triggering unbounded
// memory allocation during JSON and base64 decoding. Sized to hold a base64-encoded 4 MiB
// TokenRequest plus JSON envelope overhead.
const maxWireRequestBytes = 6 << 20

// maxConcurrentEndorsements bounds how many endorsement requests a single Responder processes at
// once so an allowlisted peer cannot exhaust CPU (ZK verification), disk (on-demand key loading),
// or RPC capacity with an unbounded flood of concurrent sessions.
const maxConcurrentEndorsements = 64

const rateLimitComponent = "evm_endorser"

// deltaBuilder is what endorse needs of either factory kind: DeltaFactory and SetupDeltaFactory
// differ in how they resolve and validate, not in how their result gets turned into a signed
// delta, so endorse resolves one of these and shares a single Build+error path for both instead
// of duplicating it per request kind.
type deltaBuilder interface {
	Build(ctx context.Context, req *EndorseRequest) (*statedelta.StateDelta, error)
}

// Responder endorses a token request for one TMS. It is the EVM analog of the Fabric
// RequestApprovalResponderView, running the flow:
//
//	receive → authorize → validate → translate → sign → reply
//
// Every collaborator is injected so the flow is unit-testable without an FSC runtime or a live node,
// and so one Responder serves exactly one TMS (multi-TMS routing is the Service's job, keyed by
// TMSID). The responder never signs a digest handed to it: it recomputes the StateDelta from the
// validated actions and signs that, so a malicious initiator cannot get it to endorse a delta that
// does not match the request it validated.
type Responder struct {
	// authorizerFor resolves the allowlist of the TMS a KindApproval request names. One Responder
	// answers for every TMS on the node, and each TMS has its own set of requesters.
	authorizerFor func(tmsID token2.TMSID) (*Authorizer, error)
	// setupAuthorizerFor resolves the separate, fail-closed allowlist of the TMS a KindSetup request
	// names. Nil or an error refuses the setup request; it never falls back to authorizerFor.
	setupAuthorizerFor func(tmsID token2.TMSID) (*Authorizer, error)
	// factoryFor resolves the delta factory for the TMS a request names. It is resolved per request
	// rather than fixed at construction because an endorser must be registered before any request
	// arrives, which is before its TMS has necessarily been built: building a TMS goes through the
	// network driver, so a responder that demanded one up front could not be registered at all.
	factoryFor func(tmsID token2.TMSID) (*DeltaFactory, error)
	// setupFactoryFor is factoryFor's counterpart for a KindSetup request. It is resolved separately,
	// and independently of any TMS, because a setup request may be the very request that brings a TMS
	// into existence: factoryFor's TMS resolution would refuse a namespace that has none yet.
	setupFactoryFor func(tmsID token2.TMSID) (*SetupDeltaFactory, error)
	signer          EndorserSigner
	// domainFor resolves the EIP-712 domain to sign against, per TMS. This node registers exactly one
	// Responder for its whole process lifetime (see registerEndorser's doc comment), but every TMS
	// this node endorses for can carry its own TokenState clone and therefore its own domain, so the
	// domain a signature is computed against has to be looked up per request just like the delta
	// factory is: a fixed domain would sign every request with the first TMS's VerifyingContract, and
	// the resulting signature would not verify against any other TMS's EndorsementVerifier.
	domainFor func(tmsID token2.TMSID) (eip712.Domain, error)
	// knownCaller, when set, checks whether caller appears on any registered TMS allowlist
	// (approval or setup) before reading or unmarshaling the wire request body.
	knownCaller func(caller view.Identity) bool
	// sem bounds concurrent endorsement requests processed by Call.
	sem chan struct{}
	// rateLimiter enforces per-peer failure-weighted rate limiting before expensive verification.
	rateLimiter ratelimit.Limiter
}

// NewResponder assembles a Responder for this node from its collaborators. authorizerFor resolves the
// allowlist a request is checked against, per TMS. The DeltaFactory carries the validator,
// public-parameters provider and the ledger this endorser validates and translates with, per TMS;
// domainFor resolves the EIP-712 domain that TMS's delta is signed against.
func NewResponder(
	authorizerFor func(tmsID token2.TMSID) (*Authorizer, error),
	setupAuthorizerFor func(tmsID token2.TMSID) (*Authorizer, error),
	factoryFor func(tmsID token2.TMSID) (*DeltaFactory, error),
	setupFactoryFor func(tmsID token2.TMSID) (*SetupDeltaFactory, error),
	signer EndorserSigner,
	domainFor func(tmsID token2.TMSID) (eip712.Domain, error),
) *Responder {
	return &Responder{
		authorizerFor:      authorizerFor,
		setupAuthorizerFor: setupAuthorizerFor,
		factoryFor:         factoryFor,
		setupFactoryFor:    setupFactoryFor,
		signer:             signer,
		domainFor:          domainFor,
		sem:                make(chan struct{}, maxConcurrentEndorsements),
	}
}

// Call implements the FSC responder view: receive the request on the context's session, endorse it,
// and reply. The session authenticates the caller, so authorization uses ts.Info().Caller rather
// than anything the request declares. A declined endorsement is sent back to the initiator as a
// response carrying the reason (so the initiator sees why), and also returned as the view's error.
func shouldPenalizeErr(ctx context.Context, err error) bool {
	if err == nil || (ctx != nil && ctx.Err() != nil) {
		return false
	}
	if errors.Is(err, errLedgerRead) || errors.Is(err, ErrStalePublicParams) {
		return false
	}

	return errors.Is(err, ErrValidation) || errors.Is(err, ErrSetupUnauthorized)
}

func (r *Responder) Call(context view.Context) (any, error) {
	ts := session2.NewTypedSessionFromContext(context)
	caller := ts.Info().Caller
	if caller.IsNone() {
		resp := &EndorseResponse{Err: errors.Wrap(ErrUnauthorized, "empty caller identity").Error()}
		_ = ts.SendTyped(context.Context(), resp, TypeEndorseResponse)

		return nil, resp.Error()
	}
	if r.knownCaller != nil && !r.knownCaller(caller) {
		resp := &EndorseResponse{Err: errors.Wrapf(ErrUnauthorized, "identity [%s]", caller).Error()}
		_ = ts.SendTyped(context.Context(), resp, TypeEndorseResponse)

		return nil, resp.Error()
	}
	done := func(bool) {}
	if r.rateLimiter != nil {
		var rlErr error
		done, rlErr = r.rateLimiter.Allow(rateLimitComponent, caller.UniqueID())
		if rlErr != nil {
			resp := &EndorseResponse{Err: rlErr.Error()}
			_ = ts.SendTyped(context.Context(), resp, TypeEndorseResponse)

			return nil, resp.Error()
		}
	}
	penalize := false
	defer func() { done(penalize) }()

	if r.sem != nil {
		select {
		case r.sem <- struct{}{}:
			defer func() { <-r.sem }()
		default:
			resp := &EndorseResponse{Err: "endorser busy: too many concurrent endorsement requests"}
			_ = ts.SendTyped(context.Context(), resp, TypeEndorseResponse)

			return nil, resp.Error()
		}
	}

	raw, err := ts.ReceiveRawWithTimeout(receiveTimeout)
	if err != nil {
		return nil, errors.Wrap(err, "failed to receive endorse request")
	}
	if len(raw) > maxWireRequestBytes {
		resp := &EndorseResponse{
			Err: errors.Errorf("endorse request: wire payload too large (%d bytes exceeds %d)",
				len(raw), maxWireRequestBytes).Error(),
		}
		_ = ts.SendTyped(context.Context(), resp, TypeEndorseResponse)

		return nil, resp.Error()
	}

	var req EndorseRequest
	if err := session2.UnwrapBody(raw, TypeEndorseRequest, &req); err != nil {
		return nil, errors.Wrap(err, "failed to receive endorse request")
	}

	resp, handleErr := r.handle(context.Context(), caller, &req)
	penalize = shouldPenalizeErr(context.Context(), handleErr)
	done(penalize)

	if err := ts.SendTyped(context.Context(), resp, TypeEndorseResponse); err != nil {
		return nil, errors.Wrap(err, "failed to send endorse response")
	}
	if err := resp.Error(); err != nil {
		return nil, err
	}

	return resp, nil
}

// Handle runs the endorsement decision for one request from the authenticated caller and returns the
// response to send back: the delta this endorser translated the request into, and its signature over
// that delta's digest. It never returns an error: a refusal is a well-formed EndorseResponse with Err
// set, so the initiator always learns the outcome. Splitting it out from Call keeps the decision
// testable without a session.
//
// The delta is part of the reply because the initiator does not build one. It has to encode a delta
// into the transaction, and producing one means validating the request, which is precisely the work
// this flow delegates to endorsers, so the endorsers hand back what they signed.
func (r *Responder) Handle(ctx context.Context, caller view.Identity, req *EndorseRequest) *EndorseResponse {
	resp, _ := r.handle(ctx, caller, req)

	return resp
}

func (r *Responder) handle(ctx context.Context, caller view.Identity, req *EndorseRequest) (*EndorseResponse, error) {
	delta, sig, err := r.endorse(ctx, caller, req)
	if err != nil {
		resp := &EndorseResponse{Err: err.Error()}
		if errors.Is(err, ErrStalePublicParams) {
			resp.ErrCode = ErrCodeStalePublicParams
		}

		return resp, err
	}

	return &EndorseResponse{Delta: delta, Signature: sig, EndorserAddress: r.signer.Address().Hex()}, nil
}

// endorse is the decision proper: authorize, then validate-and-translate through the shared factory,
// then sign. It returns the delta and its signature, or the first failure. The digest is derived
// here, from the delta this endorser built, never taken from the request.
func (r *Responder) endorse(
	ctx context.Context,
	caller view.Identity,
	req *EndorseRequest,
) (*statedelta.StateDelta, []byte, error) {
	if err := req.Validate(); err != nil {
		return nil, nil, err
	}
	// Authorize against the allowlist matching req.Kind: KindSetup uses its own dedicated,
	// fail-closed allowlist (setupAuthorizerFor) and never falls back to the ordinary approval
	// allowlist, so an allowlisted wallet node cannot replace on-chain public parameters.
	// A TMS with no allowlist gets the same answer as a caller missing from one, so an unauthorized
	// caller cannot probe which TMSs this node endorses for.
	var (
		authorizer *Authorizer
		err        error
	)
	switch req.Kind {
	case KindSetup:
		if r.setupAuthorizerFor == nil {
			logger.Warnf("refusing setup endorsement request from [%s]: no setup allowlist configured for tms [%s]", caller, req.TMSID)

			return nil, nil, errors.Wrapf(ErrUnauthorized, "identity [%s]", caller)
		}
		authorizer, err = r.setupAuthorizerFor(req.TMSID)
	case KindApproval:
		if r.authorizerFor == nil {
			logger.Warnf("refusing endorsement request from [%s]: no allowlist configured for tms [%s]", caller, req.TMSID)

			return nil, nil, errors.Wrapf(ErrUnauthorized, "identity [%s]", caller)
		}
		authorizer, err = r.authorizerFor(req.TMSID)
	default:
		return nil, nil, errors.Errorf("unsupported request kind [%q]", req.Kind)
	}
	if err != nil || authorizer == nil {
		logger.Warnf("refusing %s endorsement request from [%s]: no allowlist for tms [%s]: %v", req.Kind, caller, req.TMSID, err)

		return nil, nil, errors.Wrapf(ErrUnauthorized, "identity [%s]", caller)
	}
	if err := authorizer.Authorize(caller); err != nil {
		return nil, nil, err
	}

	var factory deltaBuilder
	switch req.Kind {
	case KindSetup:
		if r.setupFactoryFor == nil {
			return nil, nil, errors.Errorf("this endorser does not serve setup requests")
		}
		f, err := r.setupFactoryFor(req.TMSID)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "this endorser does not serve tms [%s]", req.TMSID)
		}
		if f == nil {
			return nil, nil, errors.Errorf("this endorser does not serve tms [%s]", req.TMSID)
		}
		factory = f
	case KindApproval:
		// A TMS this endorser cannot resolve is one it does not serve, so refusing here is the same
		// check the fixed TMS identity used to make, expressed through what it can actually validate.
		f, err := r.factoryFor(req.TMSID)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "this endorser does not serve tms [%s]", req.TMSID)
		}
		if f == nil {
			return nil, nil, errors.Errorf("this endorser does not serve tms [%s]", req.TMSID)
		}
		factory = f
	default:
		return nil, nil, errors.Errorf("unsupported request kind [%q]", req.Kind)
	}

	delta, err := factory.Build(ctx, req)
	if err != nil {
		return nil, nil, err
	}

	domain, err := r.domainFor(req.TMSID)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "this endorser does not serve tms [%s]", req.TMSID)
	}

	sig, err := r.signer.Sign(eip712.Digest(domain, delta))
	if err != nil {
		return nil, nil, err
	}

	return delta, sig, nil
}

// compile-time check that *token.Validator satisfies RequestValidator, so the production wiring
// (tms.Validator()) can be injected directly.
var _ RequestValidator = (*token2.Validator)(nil)
