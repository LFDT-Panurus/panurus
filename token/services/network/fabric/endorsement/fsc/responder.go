/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"slices"
	"time"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/rws/translator"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/endorser"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
)

const (
	TransientTMSIDKey        = "tmsID"
	TransientTokenRequestKey = "token_request"

	ChaincodeVersion = "1.0"
	InvokeFunction   = "invoke"
	SetupFunction    = "setup"
)

// rollbackTimeout bounds the compensating rollback that undoes a validation
// record after a failed endorsement. The rollback runs on a context detached
// from the request's (see rollbackValidationRecord), so it needs its own
// deadline rather than inheriting the request's.
const rollbackTimeout = 30 * time.Second

const (
	rateLimitComponent = "fsc_endorser"
	anonymousPeerID    = "__anonymous__"
)

var (
	errLedgerRead         = errors.New("ledger read failed")
	errLocalInfra         = errors.New("local infrastructure error")
	errVerifyTokenRequest = errors.New("token request verification failed")
	errStaleLocalPP       = errors.New("local public parameters stale")
)

// Request models an in-flight request being processed by ResponderView. It carries the
// fields common to every protocol handled by ResponderView plus the fields that are
// specific to a given responderBehaviour; only the fields relevant to the selected
// behaviour are populated.
type Request struct {
	Tx     *endorser.Transaction
	Rws    *fabric.RWSet
	TMSID  token2.TMSID
	Anchor string
	Tms    *token2.ManagementService

	// approval-specific fields, populated by approvalBehaviour
	RequestRaw       []byte
	Actions          []any
	Meta             map[string][]byte
	ApprovalMetadata map[string][]byte
	PublicParamsHash tdriver.PPHash
	// Storage is resolved once by approvalBehaviour.validate and reused by persist and
	// rollback, so the store is looked up a single time per request rather than re-resolved
	// after the endorsement signature has been released.
	Storage Storage

	// setup-specific fields, populated by setupBehaviour
	PublicParamsRaw []byte
	// PublicParamsSig is the detached issuer signature over PublicParamsRaw, present only
	// on re-setup (i.e. when Tms is non-nil).
	PublicParamsSig *PublicParamsSignature
}

// responderBehaviour models the protocol-specific steps of ResponderView. ResponderView
// itself implements the phases that are common to every protocol (receiving the transaction,
// validating the proposal, and endorsing it); a responderBehaviour is selected by chaincode
// function name and supplies the remaining, protocol-specific steps.
type responderBehaviour interface {
	// function returns the chaincode function name this behaviour handles.
	function() string
	// checkTransientCount validates the number of transient fields carried by tx.
	checkTransientCount(tx *endorser.Transaction) error
	// extractTransient extracts the behaviour-specific transient data into request. It runs
	// after the common TMS ID transient has been parsed.
	extractTransient(tx *endorser.Transaction, request *Request) error
	// validate performs behaviour-specific validation of the request, after validateProposal
	// has already validated the proposal itself. It is responsible for looking up the TMS for
	// request.TMSID (via request.Tms) and deciding whether an absent TMS is a failure.
	validate(ctx view.Context, request *Request) error
	// translate writes the behaviour-specific actions into the request's RWSet.
	translate(ctx context.Context, request *Request) error
	// persist records any behaviour-specific state that must survive the request. It runs
	// *before* the proposal is endorsed, so the record is durable before the endorsement
	// signature is released to the client: "endorsement released => record durable" holds,
	// and the record's primary key makes single-approval atomic. Behaviours with nothing to
	// persist return nil.
	persist(ctx context.Context, request *Request) error
	// rollback undoes whatever persist wrote. It runs when endorsement fails, so that a
	// request whose endorsement did not complete is left retryable instead of permanently
	// marked as processed. Behaviours with nothing to roll back return nil.
	rollback(ctx context.Context, request *Request) error
	// recordValidationFailure persists, for auditing purposes, that validation of the request
	// failed with validateErr. It runs when validate returns an error (other than the
	// already-processed rejection), is best-effort, and must never make the request
	// non-retryable: the record it writes is kept separately from the validation record and is
	// never consulted by the already-processed check. Behaviours with nothing to record return
	// nil.
	recordValidationFailure(ctx context.Context, request *Request, validateErr error) error
}

// ResponderView is the responder of the FSC endorsement protocols. It receives a
// transaction, validates the proposal and the transaction content, and endorses it. The
// protocol-specific steps (transient parsing, content validation, and translation into
// RWSet writes) are delegated to a responderBehaviour selected by chaincode function name.
type ResponderView struct {
	endorserService EndorserService
	channelProvider ChannelProvider
	behaviours      map[string]responderBehaviour
	// tmsEnabled reports whether this node endorses for the given TMS. A nil value allows every TMS.
	tmsEnabled func(token2.TMSID) bool
	// rateLimiter enforces per-peer failure-weighted rate limiting before expensive verification.
	rateLimiter ratelimit.Limiter
}

func newResponderView(
	endorserService EndorserService,
	channelProvider ChannelProvider,
	behaviours ...responderBehaviour,
) *ResponderView {
	m := make(map[string]responderBehaviour, len(behaviours))
	for _, behaviour := range behaviours {
		m[behaviour.function()] = behaviour
	}

	return &ResponderView{
		endorserService: endorserService,
		channelProvider: channelProvider,
		behaviours:      m,
	}
}

// NewResponderView returns a new instance of ResponderView configured to handle both
// protocols supported by this package: token request approval and public parameters
// setup/update. The chaincode function name carried by the incoming transaction selects
// which behaviour handles it.
func NewResponderView(
	keyTranslator translator.KeyTranslator,
	getTranslator TMSTranslatorProviderFunc,
	endorserService EndorserService,
	tokenManagementSystemProvider TokenManagementSystemProvider,
	storageProvider StorageProvider,
	channelProvider ChannelProvider,
	ppValidator PublicParamsValidator,
	tmsEnabled func(token2.TMSID) bool,
) *ResponderView {
	v := newResponderView(
		endorserService,
		channelProvider,
		&approvalBehaviour{
			keyTranslator:                 keyTranslator,
			getTranslator:                 getTranslator,
			storageProvider:               storageProvider,
			tokenManagementSystemProvider: tokenManagementSystemProvider,
		},
		&setupBehaviour{
			keyTranslator:                 keyTranslator,
			getTranslator:                 getTranslator,
			ppValidator:                   ppValidator,
			tokenManagementSystemProvider: tokenManagementSystemProvider,
		},
	)
	v.tmsEnabled = tmsEnabled

	return v
}

func peerIDFromSession(ctx view.Context) string {
	if ctx == nil || ctx.Session() == nil {
		return ""
	}
	caller := ctx.Session().Info().Caller
	if caller.IsNone() {
		return anonymousPeerID
	}

	return caller.UniqueID()
}

func shouldPenalizeValidationErr(ctx context.Context, err error) bool {
	if err == nil || (ctx != nil && ctx.Err() != nil) {
		return false
	}
	if errors.Is(err, ErrAlreadyProcessed) || errors.Is(err, errLedgerRead) || errors.Is(err, errLocalInfra) || errors.Is(err, errStaleLocalPP) {
		return false
	}

	return errors.Is(err, errVerifyTokenRequest) || errors.Is(err, ErrValidatePublicParams)
}

func (r *ResponderView) Call(context view.Context) (any, error) {
	done := func(bool) {}
	if r.rateLimiter != nil {
		peerID := peerIDFromSession(context)
		var rlErr error
		done, rlErr = r.rateLimiter.Allow(rateLimitComponent, peerID)
		if rlErr != nil {
			logger.DebugfContext(context.Context(), "rate limiting endorsement request from peer [%s]: %s", peerID, rlErr)

			return nil, errors.Join(ErrValidateProposal, rlErr)
		}
	}
	penalize := false
	defer func() { done(penalize) }()

	// receive
	request, behaviour, err := r.receive(context)
	if err != nil {
		return nil, errors.Join(ErrReceivedProposal, err)
	}
	defer request.Rws.Done()

	// validate proposal
	if err := validateProposal(context, r.channelProvider, request.Tx, request.TMSID, request.Anchor); err != nil {
		if context.Context().Err() == nil && !errors.Is(err, errLocalInfra) {
			penalize = true
		}

		return nil, errors.Join(ErrValidateProposal, err)
	}

	// validate the request content
	if err := behaviour.validate(context, request); err != nil {
		penalize = shouldPenalizeValidationErr(context.Context(), err)
		// Audit the failed request before returning. This is skipped for the already-processed
		// rejection: that is not a failure of this request's content but a replay of a request
		// that was already evaluated (and already recorded), so there is nothing new to audit.
		// Recording is best-effort and runs on a context detached from the request's — see
		// recordValidationFailure — so that a validation failure caused by the request context
		// being cancelled is still audited rather than lost to that same cancellation. A
		// recording failure is logged, not returned: it must not mask the validation error, and
		// it never affects retryability.
		if !errors.Is(err, ErrAlreadyProcessed) {
			if recErr := recordValidationFailure(context.Context(), behaviour, request, err); recErr != nil {
				logger.Errorf("failed to record validation failure for [%s]: %s", request.Anchor, recErr)
			}
		}

		return nil, errors.Join(ErrValidateProposal, err)
	}
	// Release the pessimistic reservation immediately once validation succeeds so honest
	// peers do not hold concurrency slots across DB persistence and endorsement send.
	done(false)

	// persist behaviour-specific state *before* endorsing: endorsing releases the signed
	// proposal response to the client (session.Send inside the FSC endorsement responder), so
	// the already-processed marker must be durable first. Otherwise a client could hold a
	// valid endorsement for an anchor this endorser kept no record of, and replay it.
	if err := behaviour.persist(context.Context(), request); err != nil {
		return nil, errors.Join(ErrValidateProposal, err)
	}

	// endorse
	res, err := r.endorse(context, request, behaviour)
	if err != nil {
		// Rolling back here is only safe because an endorsement error means the signed proposal
		// response was NOT released to the client: EndorserService.Endorse runs FSC's
		// endorsement responder (endorser.NewEndorsementOnProposalResponderView), whose last
		// fallible step is session.Send — it returns nil on a successful send and only errors
		// when it failed to produce or send the response, with no post-send step that could
		// error after the signature went out. So on error nothing was released, and deleting the
		// record cannot strand an endorsement the client already holds; it just leaves the
		// request retryable. (If a future fabric-smart-client bump lets Endorse error after
		// sending, this rollback would reopen the replay window and must be reconsidered.)
		//
		// A rollback failure is logged, not returned: it must not mask the endorsement error,
		// and the worst case is a request that stays marked as processed (fail-closed).
		if rbErr := rollbackValidationRecord(context.Context(), behaviour, request); rbErr != nil {
			logger.Errorf("failed to roll back validation record for [%s] after endorsement failure: %s", request.Anchor, rbErr)
		}

		return nil, errors.Join(ErrEndorseProposal, err)
	}

	return res, nil
}

// rollbackValidationRecord runs behaviour.rollback on a context detached from the request's.
//
// The endorsement most often fails precisely because the request's context was cancelled (the
// client disconnected or the deadline fired). Rolling back on that same, now-cancelled context
// would make DeleteValidationRecord fail immediately, leaving the anchor permanently marked as
// processed — the opposite of the retryability this rollback exists to provide. context.WithoutCancel
// keeps the request's values (tracing, logging) while dropping its cancellation, and the rollback
// still gets its own bounded deadline so it cannot hang.
func rollbackValidationRecord(ctx context.Context, behaviour responderBehaviour, request *Request) error {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()

	return behaviour.rollback(rbCtx, request)
}

// recordValidationFailure runs behaviour.recordValidationFailure on a context detached from the
// request's, for the same reason rollbackValidationRecord does: a validation failure is often a
// consequence of the request's context being cancelled (client disconnected or deadline fired),
// and the audit write must not inherit that cancellation or it would fail immediately and the
// failed request would go unrecorded. context.WithoutCancel keeps the request's values (tracing,
// logging) while dropping its cancellation, and the write still gets its own bounded deadline.
func recordValidationFailure(ctx context.Context, behaviour responderBehaviour, request *Request, validateErr error) error {
	recCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()

	return behaviour.recordValidationFailure(recCtx, request, validateErr)
}

func (r *ResponderView) receive(ctx view.Context) (*Request, responderBehaviour, error) {
	logger.DebugfContext(ctx.Context(), "Waiting for transaction on context [%s]", ctx.ID())
	tx, err := r.endorserService.ReceiveTx(ctx)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to received transaction for approval")
	}
	logger.DebugfContext(ctx.Context(), "Received transaction [%s] for endorsement on context [%s]", tx.ID(), ctx.ID())
	defer logger.DebugfContext(ctx.Context(), "Return endorsement result for TX [%s]", tx.ID())

	// the function name determines which behaviour handles this request; it must be known
	// before the behaviour-specific transient checks below can run
	fn, parms := tx.FunctionAndParameters()
	behaviour, ok := r.behaviours[fn]
	if !ok {
		return nil, nil, errors.Wrapf(ErrInvalidProposal, "invalid function [%s][%v]", fn, slices.Sorted(maps.Keys(r.behaviours)))
	}

	// validate transient

	if err := behaviour.checkTransientCount(tx); err != nil {
		return nil, nil, err
	}

	// TMS ID
	var tmsID token2.TMSID
	if err := tx.GetTransientState(TransientTMSIDKey, &tmsID); err != nil {
		return nil, nil, errors.Wrapf(errors.Join(err, ErrInvalidTransient), "empty tms id")
	}
	if len(tmsID.Network) == 0 || len(tmsID.Channel) == 0 || len(tmsID.Namespace) == 0 {
		return nil, nil, errors.Wrapf(ErrInvalidTransient, "invalid tms id [%s]", tmsID)
	}
	if tx.Network() != tmsID.Network || tx.Channel() != tmsID.Channel {
		return nil, nil, errors.Wrapf(ErrInvalidProposal, "tx network/channel [%s:%s] does not match tms id [%s]", tx.Network(), tx.Channel(), tmsID)
	}
	if r.tmsEnabled != nil && !r.tmsEnabled(tmsID) {
		return nil, nil, errors.Wrapf(ErrInvalidProposal, "this node is not an endorser for tms [%s]", tmsID)
	}
	logger.DebugfContext(ctx.Context(), "evaluate token request on TMS [%s]", tmsID)

	// request anchor
	requestAnchor := tx.ID()

	request := &Request{
		Tx:     tx,
		TMSID:  tmsID,
		Anchor: requestAnchor,
	}

	// behaviour-specific transient fields
	if err := behaviour.extractTransient(tx, request); err != nil {
		return nil, nil, err
	}

	// rws
	rws, err := tx.RWSet(ctx.Context())
	if err != nil {
		return nil, nil, errors.Wrapf(errors.Join(ErrInvalidProposal, err), "failed to get rws for tx [%s]", tx.ID())
	}
	defer func() {
		// if an error occurred, then call Done on the rwset
		if rws != nil {
			rws.Done()
		}
	}()

	// the rws must be empty
	if len(rws.Namespaces()) != 0 {
		return nil, nil, errors.Wrapf(ErrInvalidProposal, "non empty namespaces")
	}

	if name, version := tx.Chaincode(); name != tmsID.Namespace || version != ChaincodeVersion {
		return nil, nil, errors.Wrapf(ErrInvalidProposal, "invalid chaincode")
	}
	if len(parms) != 0 {
		return nil, nil, errors.Wrapf(ErrInvalidProposal, "invalid parameters")
	}

	// copy rws to make sure Done is not invoked on it, see defer above
	request.Rws = rws
	rws = nil

	return request, behaviour, nil
}

// validateProposal performs the common proposal-level validation shared by all responders in this
// package: it checks that the creator identity is present and known to the network via MSP, that
// ACL checks pass, and that the proposal signature verifies against the claimed creator.
func validateProposal(ctx view.Context, channelProvider ChannelProvider, tx *endorser.Transaction, tmsID token2.TMSID, anchor string) error {
	logger.DebugfContext(ctx.Context(), "Validate proposal for TX [%s]", anchor)

	if tx == nil || tx.Transaction == nil {
		return errors.Errorf("transaction is nil for tx [%s]", anchor)
	}

	// Get the signed proposal from the underlying Fabric transaction
	signedProposal := tx.Transaction.SignedProposal()

	// The creator identity must be present
	creator := tx.Transaction.Creator()
	if len(creator) == 0 {
		return errors.Errorf("creator is empty for tx [%s]", anchor)
	}

	// The proposal bytes and signature must be present.
	// ProposalBytes safely returns nil when the underlying driver signed proposal is nil.
	proposalBytes := signedProposal.ProposalBytes()
	if len(proposalBytes) == 0 {
		return errors.Errorf("proposal bytes are empty for tx [%s]", anchor)
	}
	signature := signedProposal.Signature()
	if len(signature) == 0 {
		return errors.Errorf("proposal signature is empty for tx [%s]", anchor)
	}

	// The proposal header and payload should be present.
	// FSC's fabric.Proposal wrapper does not nil-check its inner driver.Proposal,
	// so extract header and payload defensively.
	header, payload, ok := safeProposalParts(tx.Transaction.Proposal())
	if !ok {
		return errors.Errorf("proposal is nil for tx [%s]", anchor)
	}
	if len(header) == 0 {
		return errors.Errorf("proposal header is empty for tx [%s]", anchor)
	}
	if len(payload) == 0 {
		return errors.Errorf("proposal payload is empty for tx [%s]", anchor)
	}

	// Verify the creator is known to the network via MSP.
	// In the Fabric protocol, the endorser is responsible for checking that the proposal signer
	// is recognized by at least one MSP in the channel configuration.
	mspManager, err := channelProvider.GetMSPManager(tmsID.Network, tmsID.Channel)
	if err != nil {
		return errors.Join(errLocalInfra, errors.Wrapf(err, "failed to get MSP manager for tx [%s]", anchor))
	}
	if err := mspManager.IsValid(creator); err != nil {
		return errors.Wrapf(err, "creator identity is not valid for tx [%s]", anchor)
	}

	acl, err := channelProvider.GetACLProvider(tmsID.Network, tmsID.Channel)
	if err != nil {
		return errors.Join(errLocalInfra, errors.Wrapf(err, "failed to get ACL provider for tx [%s]", anchor))
	}
	if err := acl.CheckACL(tx.SignedProposal()); err != nil {
		return errors.Wrapf(err, "failed to check ACL for tx [%s]", anchor)
	}

	// Verify the proposal signature using the creator's verifier.
	// This ensures the proposal was indeed signed by the claimed creator.
	verifier, err := mspManager.GetVerifier(creator)
	if err != nil {
		return errors.Wrapf(err, "failed to get verifier for creator for tx [%s]", anchor)
	}
	if err := verifier.Verify(proposalBytes, signature); err != nil {
		return errors.Wrapf(err, "proposal signature verification failed for tx [%s]", anchor)
	}

	logger.DebugfContext(ctx.Context(), "Proposal validated successfully for TX [%s]", anchor)

	return nil
}

// safeProposalParts extracts Header and Payload from a fabric.Proposal without
// panicking if its unexported inner driver.Proposal is nil.
func safeProposalParts(proposal *fabric.Proposal) (header, payload []byte, ok bool) {
	if proposal == nil {
		return nil, nil, false
	}
	defer func() {
		if recover() != nil {
			header = nil
			payload = nil
			ok = false
		}
	}()

	return proposal.Header(), proposal.Payload(), true
}

func (r *ResponderView) endorse(ctx view.Context, request *Request, behaviour responderBehaviour) (any, error) {
	// endorse
	logger.DebugfContext(ctx.Context(), "Endorse TX [%s]", request.Anchor)
	endorserID, err := r.endorserService.EndorserID(request.TMSID)
	if err != nil {
		return nil, err
	}

	// write actions into the transaction
	logger.DebugfContext(ctx.Context(), "Translate TX [%s]", request.Anchor)
	if err := behaviour.translate(ctx.Context(), request); err != nil {
		return nil, err
	}

	logger.DebugfContext(ctx.Context(), "Endorse proposal for TX [%s]", request.Anchor)
	endorsementResult, err := r.endorserService.Endorse(ctx, request.Tx, endorserID)
	if err != nil {
		logger.Errorf("failed to respond to endorsement [%s]", err)
	}
	logger.DebugfContext(ctx.Context(), "Finished endorsement on TX [%s]", request.Anchor)

	return endorsementResult, err
}

// approvalBehaviour implements responderBehaviour for the token request approval protocol.
type approvalBehaviour struct {
	keyTranslator                 translator.KeyTranslator
	getTranslator                 TMSTranslatorProviderFunc
	storageProvider               StorageProvider
	tokenManagementSystemProvider TokenManagementSystemProvider
}

func (b *approvalBehaviour) function() string { return InvokeFunction }

func (b *approvalBehaviour) checkTransientCount(tx *endorser.Transaction) error {
	// 2 required (tmsID + token_request) plus 1 optional (approval_metadata)
	if n := len(tx.Transaction.Transient()); n < 2 || n > 3 {
		return errors.Wrapf(ErrInvalidTransient, "invalid number of transient fields, expected 2 or 3, got %d", n)
	}

	return nil
}

func (b *approvalBehaviour) extractTransient(tx *endorser.Transaction, request *Request) error {
	// token request
	requestRaw := tx.GetTransient(TransientTokenRequestKey)
	if len(requestRaw) == 0 {
		return errors.Wrapf(ErrInvalidTransient, "empty token request")
	}

	// approval metadata (optional)
	var approvalMetadata map[string][]byte
	if raw := tx.GetTransient(TransientApprovalMetadataKey); len(raw) > 0 {
		if err := json.Unmarshal(raw, &approvalMetadata); err != nil {
			return errors.Wrapf(ErrInvalidTransient, "failed to unmarshal approval metadata")
		}
	}

	request.RequestRaw = requestRaw
	request.ApprovalMetadata = approvalMetadata

	return nil
}

func (b *approvalBehaviour) validate(context view.Context, request *Request) error {
	logger.DebugfContext(context.Context(), "Validate TX [%s]", request.Anchor)
	defer logger.DebugfContext(context.Context(), "Finished validation of TX [%s]", request.Anchor)

	tms, err := b.tokenManagementSystemProvider.GetManagementService(token2.WithTMSID(request.TMSID))
	if err != nil {
		return errors.Wrapf(err, "no tms found for [%s]", request.TMSID)
	}
	if !tms.ID().Equal(request.TMSID) {
		return errors.Errorf("tms ids do not match, expected [%s], got [%s]", request.TMSID, tms.ID())
	}
	request.Tms = tms
	request.PublicParamsHash = tms.PublicParametersManager().PublicParamsHash()

	// Resolve the store once here and reuse it in persist/rollback, so it is looked up a
	// single time per request rather than re-resolved after the endorsement signature has
	// been released.
	db, err := b.storageProvider.GetStorage(request.TMSID)
	if err != nil {
		return errors.WithMessagef(err, "failed to retrieve db [%s]", request.TMSID)
	}
	request.Storage = db

	// Reject a request this endorser has already approved before doing any (expensive)
	// verification: a validation record is written once a request has been approved and just
	// before it is endorsed (see persist), keyed by its anchor, so its presence means the
	// request was already processed. This makes re-approval a fast, explicit rejection rather
	// than wasted work that only fails later at the validation-record insert.
	if processed, err := db.AlreadyProcessed(context.Context(), request.Anchor); err != nil {
		// AlreadyProcessed already wraps the underlying failure with the
		// "failed to check whether [X] was already processed" context.
		return err
	} else if processed {
		return errors.Wrapf(ErrAlreadyProcessed, "request [%s] was already processed", request.Anchor)
	}

	getState := func(id token.ID) ([]byte, error) {
		key, err := b.keyTranslator.CreateOutputKey(id.TxId, id.Index)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to create token key for id [%s]", id)
		}

		val, err := request.Rws.GetDirectState(context.Context(), request.TMSID.Namespace, key)
		if err != nil {
			return nil, errors.Join(errLedgerRead, err)
		}

		return val, nil
	}

	logger.DebugfContext(context.Context(), "Get validator for TX [%s]", request.Anchor)
	validator, err := request.Tms.Validator()
	if err != nil {
		return errors.WithMessagef(err, "failed to get validator [%s]", request.TMSID)
	}
	logger.DebugfContext(context.Context(), "Unmarshal and verify with metadata for TX [%s]", request.Anchor)
	actions, meta, err := validator.UnmarshallAndVerifyWithMetadata(
		context.Context(),
		token2.NewLedgerFromGetter(getState),
		token2.RequestAnchor(request.Anchor),
		request.RequestRaw,
	)
	if err != nil {
		return errors.Join(errVerifyTokenRequest, errors.WithMessagef(err, "failed to verify token request for [%s]", request.Anchor))
	}
	request.Actions = actions
	request.Meta = meta

	return nil
}

// persist writes the validation record for an approved request. It runs *before* the request
// is endorsed (see ResponderView.Call), so the record — and therefore the already-processed
// marker checked by validate — is durable before the endorsement signature is released to
// the client, and the record's primary key makes single-approval atomic. If endorsement then
// fails, rollback removes the record.
func (b *approvalBehaviour) persist(ctx context.Context, request *Request) error {
	logger.DebugfContext(ctx, "Append validation record for TX [%s]", request.Anchor)
	if err := request.Storage.AppendValidationRecord(
		ctx,
		request.Anchor,
		request.RequestRaw,
		request.Meta,
		request.PublicParamsHash,
	); err != nil {
		return errors.WithMessagef(err, "failed to append metadata for [%s]", request.Anchor)
	}

	return nil
}

// rollback removes the validation record written by persist. It runs when endorsement fails,
// so an anchor whose endorsement did not complete is left retryable instead of permanently
// rejected by the already-processed check.
func (b *approvalBehaviour) rollback(ctx context.Context, request *Request) error {
	logger.DebugfContext(ctx, "Delete validation record for TX [%s]", request.Anchor)
	if err := request.Storage.DeleteValidationRecord(ctx, request.Anchor); err != nil {
		return errors.WithMessagef(err, "failed to delete validation record for [%s]", request.Anchor)
	}

	return nil
}

// recordValidationFailure appends an audit-only record of the failed request. The store is
// normally the one validate already resolved onto request.Storage; if validation failed before
// that point (e.g. the TMS or the store itself could not be resolved), it is looked up here
// from the request's TMS ID, which is parsed before validation runs. A request with no raw
// payload (an impossible state on this path, since extractTransient rejects an empty request)
// is skipped rather than written as an empty, meaningless record.
func (b *approvalBehaviour) recordValidationFailure(ctx context.Context, request *Request, validateErr error) error {
	if len(request.RequestRaw) == 0 {
		return nil
	}

	store := request.Storage
	if store == nil {
		var err error
		if store, err = b.storageProvider.GetStorage(request.TMSID); err != nil {
			return errors.WithMessagef(err, "failed to retrieve db [%s] to record validation failure", request.TMSID)
		}
	}

	// request.PublicParamsHash is the hash this endorser resolved from its own TMS at the start
	// of validate. It records which public parameters the rejection was evaluated against, so
	// the rejection can be replayed as it happened. It may be empty when validation failed
	// before that point (e.g. the TMS could not be resolved), which the store allows for a
	// rejected row.
	logger.DebugfContext(ctx, "Record validation failure for TX [%s]", request.Anchor)
	if err := store.RecordValidationFailure(ctx, request.Anchor, request.RequestRaw, request.PublicParamsHash, validateErr.Error()); err != nil {
		return errors.WithMessagef(err, "failed to record validation failure for [%s]", request.Anchor)
	}

	return nil
}

func (b *approvalBehaviour) translate(ctx context.Context, request *Request) error {
	// prepare the rws as usual
	txID := request.Anchor
	w, err := b.getTranslator(request.TMSID, txID, request.Rws)
	if err != nil {
		return errors.Wrapf(err, "failed to get translator for tx [%s]", request.Anchor)
	}
	for _, action := range request.Actions {
		if err := w.Write(ctx, action); err != nil {
			return errors.Wrapf(err, "failed to write token action for tx [%s]", txID)
		}
	}
	if err := w.AddPublicParamsDependency(); err != nil {
		return errors.Wrapf(err, "failed to add public params dependency")
	}
	if _, err := w.CommitTokenRequest(request.Meta[common.TokenRequestToSign], true); err != nil {
		return errors.Wrapf(err, "failed to write token request")
	}

	return nil
}

// setupAction is a minimal translator.SetupAction implementation carrying the raw public
// parameters to be committed to the RWSet.
type setupAction struct {
	PublicParamsRaw []byte
}

// GetSetupParameters returns the raw public parameters carried by this action.
func (a *setupAction) GetSetupParameters() ([]byte, error) {
	return a.PublicParamsRaw, nil
}

// setupBehaviour implements responderBehaviour for the public parameters setup/update protocol.
type setupBehaviour struct {
	keyTranslator                 translator.KeyTranslator
	getTranslator                 TMSTranslatorProviderFunc
	ppValidator                   PublicParamsValidator
	tokenManagementSystemProvider TokenManagementSystemProvider
}

func (b *setupBehaviour) function() string { return SetupFunction }

func (b *setupBehaviour) checkTransientCount(tx *endorser.Transaction) error {
	// 2 required (tmsID + public_params) plus 1 optional (public_params_sig, on re-setup)
	if n := len(tx.Transaction.Transient()); n < 2 || n > 3 {
		return errors.Wrapf(ErrInvalidTransient, "invalid number of transient fields, expected 2 or 3, got %d", n)
	}

	return nil
}

func (b *setupBehaviour) extractTransient(tx *endorser.Transaction, request *Request) error {
	// public parameters
	publicParamsRaw := tx.GetTransient(TransientPublicParamsKey)
	if len(publicParamsRaw) == 0 {
		return errors.Wrapf(ErrInvalidTransient, "empty public params")
	}
	request.PublicParamsRaw = publicParamsRaw

	for k := range tx.Transaction.Transient() {
		switch k {
		case TransientTMSIDKey, TransientPublicParamsKey, TransientPublicParamsSigKey:
		default:
			return errors.Wrapf(ErrInvalidTransient, "unexpected transient field [%s]", k)
		}
	}

	// public parameters signature (optional, present only on re-setup)
	if sigRaw := tx.GetTransient(TransientPublicParamsSigKey); len(sigRaw) > 0 {
		var sig PublicParamsSignature
		if err := json.Unmarshal(sigRaw, &sig); err != nil {
			return errors.Wrapf(ErrInvalidTransient, "failed to unmarshal public params signature")
		}
		if len(sig.SignerIdentity) == 0 || len(sig.Signature) == 0 {
			return errors.Wrapf(ErrInvalidTransient, "incomplete public params signature")
		}
		request.PublicParamsSig = &sig
	}

	return nil
}

// validate looks up the TMS for request.TMSID, if any, and enforces the setup invariants:
// the submitted public parameters must always parse and pass driver-level Validate(); on
// re-setup of a namespace that already has a TMS, the current public parameters must declare
// at least one issuer, and the submission must carry a detached signature over the
// domain-separated re-setup digest (binding TMSID, current params, and new params) produced
// by one of the current issuers. The new public parameters are not
// required to declare any issuers themselves. Driver name, version, and certification driver
// are allowed to change freely on re-setup: they are gated only by that signature, not by
// equality checks.
func (b *setupBehaviour) validate(ctx view.Context, request *Request) error {
	tms, err := b.tokenManagementSystemProvider.GetManagementService(token2.WithTMSID(request.TMSID))
	if err != nil {
		if !errors.Is(err, token2.ErrTMSNotFound) {
			return errors.Wrapf(err, "no tms found for [%s]", request.TMSID)
		}
		// no TMS yet for this namespace, this is a first-time initialization
	} else if !tms.ID().Equal(request.TMSID) {
		return errors.Errorf("tms ids do not match, expected [%s], got [%s]", request.TMSID, tms.ID())
	} else {
		request.Tms = tms
	}

	pp, err := b.ppValidator.PublicParametersFromBytes(request.PublicParamsRaw)
	if err != nil {
		return errors.Join(ErrValidatePublicParams, errors.Wrapf(err, "failed to unmarshal public params"))
	}
	if err := pp.Validate(); err != nil {
		return errors.Join(ErrValidatePublicParams, errors.Wrapf(err, "failed to validate public params"))
	}

	if b.keyTranslator == nil {
		return errors.Join(ErrValidatePublicParams, errLocalInfra, errors.New("key translator is not configured"))
	}
	setupKey, err := b.keyTranslator.CreateSetupKey()
	if err != nil {
		return errors.Join(ErrValidatePublicParams, errLocalInfra, errors.Wrapf(err, "failed to create setup key for [%s]", request.TMSID))
	}
	// Read via GetState (not GetDirectState) so the validated setupKey version is
	// recorded in the RWSet read-set, closing the TOCTOU window between validate and
	// translate and binding Fabric's MVCC check to the exact validated version.
	ledgerSetupRaw, err := request.Rws.GetState(ctx.Context(), request.TMSID.Namespace, setupKey)
	if err != nil {
		return errors.Join(ErrValidatePublicParams, errLedgerRead, errors.Wrapf(err, "failed to read current setup parameters from ledger for [%s]", request.TMSID))
	}

	if request.Tms == nil {
		if len(ledgerSetupRaw) != 0 {
			return errors.Join(ErrValidatePublicParams, errors.Errorf("public parameters already exist on ledger for [%s]", request.TMSID))
		}
		// first-time setup: empty issuers are allowed, no authorization signature required
		return nil
	}

	currentPP := request.Tms.PublicParameters()
	if currentPP == nil {
		return errors.Join(ErrValidatePublicParams, errLocalInfra, errors.Errorf("no current public parameters found for [%s]", request.TMSID))
	}
	currentIssuers := currentPP.Issuers()
	if len(currentIssuers) == 0 {
		return errors.Join(ErrValidatePublicParams, errors.Errorf("current public parameters for [%s] declare no issuers", request.TMSID))
	}

	if request.PublicParamsSig == nil {
		return errors.Join(ErrValidatePublicParams, errors.Errorf("missing public params signature for re-setup of [%s]", request.TMSID))
	}
	if !slices.ContainsFunc(currentIssuers, token2.Identity(request.PublicParamsSig.SignerIdentity).Equal) {
		return errors.Join(ErrValidatePublicParams, errors.Errorf("signer [%s] is not a current issuer of [%s]", request.PublicParamsSig.SignerIdentity, request.TMSID))
	}

	if len(ledgerSetupRaw) == 0 {
		return errors.Join(ErrValidatePublicParams, errors.Errorf("current public parameters missing on ledger for [%s]", request.TMSID))
	}
	currentPPHash, err := currentPublicParamsHash(request.Tms)
	if err != nil {
		return errors.Join(ErrValidatePublicParams, errLocalInfra, err)
	}
	ledgerPPHash := sha256.Sum256(ledgerSetupRaw)
	if !bytes.Equal(ledgerPPHash[:], currentPPHash) {
		return errors.Join(ErrValidatePublicParams, errStaleLocalPP, errors.Errorf("current public parameters in TMS do not match ledger state for [%s]", request.TMSID))
	}
	if bytes.Equal(ledgerSetupRaw, request.PublicParamsRaw) {
		return errors.Join(ErrValidatePublicParams, errors.Errorf("proposed public parameters are identical to current ledger state for [%s]", request.TMSID))
	}
	verifier, err := request.Tms.SigService().IssuerVerifier(ctx.Context(), token2.Identity(request.PublicParamsSig.SignerIdentity))
	if err != nil {
		return errors.Join(ErrValidatePublicParams, errLocalInfra, errors.Wrapf(err, "failed to get issuer verifier for [%s]", request.PublicParamsSig.SignerIdentity))
	}
	payload := publicParamsReSetupPayload(request.TMSID, currentPPHash, request.PublicParamsRaw)
	if err := verifier.Verify(payload, request.PublicParamsSig.Signature); err != nil {
		return errors.Join(ErrValidatePublicParams, errors.Wrapf(err, "public params signature verification failed for [%s]", request.TMSID))
	}

	return nil
}

func (b *setupBehaviour) translate(ctx context.Context, request *Request) error {
	w, err := b.getTranslator(request.TMSID, request.Anchor, request.Rws)
	if err != nil {
		return errors.Wrapf(err, "failed to get translator for tx [%s]", request.Anchor)
	}
	if request.Tms == nil {
		if err := w.AddNoPublicParamsDependency(); err != nil {
			return errors.Wrapf(err, "failed to add no public params dependency for tx [%s]", request.Anchor)
		}
	} else {
		if err := w.AddPublicParamsDependency(); err != nil {
			return errors.Wrapf(err, "failed to add public params dependency for tx [%s]", request.Anchor)
		}
	}
	if err := w.Write(ctx, &setupAction{PublicParamsRaw: request.PublicParamsRaw}); err != nil {
		return errors.Wrapf(err, "failed to write setup action for tx [%s]", request.Anchor)
	}

	return nil
}

// persist is a no-op: the setup protocol keeps no per-request validation record.
func (b *setupBehaviour) persist(ctx context.Context, request *Request) error {
	return nil
}

// rollback is a no-op: the setup protocol persists nothing, so there is nothing to undo.
func (b *setupBehaviour) rollback(ctx context.Context, request *Request) error {
	return nil
}

// recordValidationFailure is a no-op: the validation-failure audit log is specific to token
// request approval; the setup protocol keeps no such record.
func (b *setupBehaviour) recordValidationFailure(ctx context.Context, request *Request, validateErr error) error {
	return nil
}
