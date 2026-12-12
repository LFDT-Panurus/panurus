/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	driver2 "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	utilsession "github.com/LFDT-Panurus/panurus/token/services/utils/session"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// EndorseView is used to accept tokens with, possibly, the need to generate some signature for the tokens that belong to this node.
// This is a view executed by a responder.
// This view is to be used in conjunction with CollectEndorsementsView.
// Usually, EndorseView is preceded by an invocation of `tx.ReceiveTransaction(context)` or alike.
type EndorseView struct {
	tx *Transaction
	// set when signature collection consumed the distribution message; receiveTransaction
	// takes it from here rather than reading the session again
	pendingMessage *jsession.Envelope
	// receiveBudget bounds signature collection and distribution together; zero means
	// DefaultReceiveTransactionTimeout
	receiveBudget time.Duration
	// deadline is set from receiveBudget when signature collection starts
	deadline time.Time
	// now reads the clock for deadline checks; nil means time.Now
	now func() time.Time
}

// NewEndorseView returns an instance of the EndorseView embedding the passed transaction.
// The view expects that the transaction has been already checked by the business logic for containing the expected context.
func NewEndorseView(tx *Transaction) *EndorseView {
	return &EndorseView{tx: tx}
}

// Call handles the signature requests with the respect to the transaction this view has been constructed with.
// It expects to deal with messages coming from CollectEndorsementsView.
// Here are the steps:
// - Storage of the transaction's records.
// - Generation of the required signatures.
// - Reception of the endorsed transaction
// - Acknowledgement of the reception of the endorsed transaction
// - Finalization
func (s *EndorseView) Call(context view.Context) (any, error) {
	// validate input
	if s.tx == nil {
		return nil, errors.Wrapf(ErrInvalidInput, "transaction is nil")
	}

	// store transaction in the token transaction database
	if err := StoreTransactionRecords(context, s.tx); err != nil {
		return nil, errors.Wrapf(err, "failed storing transaction records %s", s.tx.ID())
	}

	// handle signature requests
	if err := s.handleSignatureRequests(context); err != nil {
		return nil, errors.Join(err, ErrHandlingSignatureRequests)
	}

	// receive endorsed transaction
	receivedTx, err := s.receiveTransaction(context)
	if err != nil {
		return nil, errors.Wrapf(err, "failed receiving transaction")
	}

	// acknowledge reception.
	if err := s.ack(context, receivedTx); err != nil {
		return nil, errors.Wrapf(err, "failed acknowledging transaction")
	}

	// cache the token request into the tokens db, should we use the received token request?
	sp, err := GetStorageProvider(context)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to storage provider")
	}
	if err := sp.CacheRequest(context.Context(), s.tx.TMSID(), s.tx.TokenRequest); err != nil {
		logger.Warnf("failed to cache token request [%s], this might cause delay, investigate when possible: [%s]", s.tx.TokenRequest.Anchor, err)
	}

	return s.tx, nil
}

// SigFanOutTimeout bounded how long the endorser waited for each signature request.
//
// Deprecated: EndorseView no longer uses it. Signature collection is bounded by
// DefaultReceiveTransactionTimeout.
const SigFanOutTimeout = 1 * time.Minute

// handleSignatureRequests processes the signature requests for the transaction this view has been constructed with.
// It expects to deal with messages coming from CollectEndorsementsView.
func (s *EndorseView) handleSignatureRequests(context view.Context) error {
	// Process signature requests
	logger.DebugfContext(context.Context(), "check expected number of requests to sign for tx id [%s]", s.tx.ID())
	ctx, err := withIdentityNestingLimits(context, context.Context())
	if err != nil {
		return errors.Wrapf(err, "failed collecting requests of signature")
	}
	requiredSigners, err := extractRequiredSigners(ctx, s.tx.TMS.SigService(), s.tx.Request())
	if err != nil {
		return errors.Wrapf(err, "failed collecting requests of signature")
	}
	// the owner signers that this node signs for with a derived key, such as the combined
	// owner of the inputs of a transfer
	derivedSigners, err := s.extractDerivedSigners(ctx, requiredSigners)
	if err != nil {
		return errors.Wrapf(err, "failed collecting requests of signature")
	}
	requiredSigners = append(requiredSigners, derivedSigners...)

	logger.DebugfContext(context.Context(), "expect up to [%d] requests to sign for tx id [%s]", len(requiredSigners), s.tx.ID())

	typedSession := jsession.NewTypedSessionFromContext(context)

	tokenRequestToSign, err := s.tx.TokenRequest.MarshalToSign()
	if err != nil {
		return errors.Wrap(err, "failed to marshal token request to sign")
	}

	// an upper bound, not a count: the initiator may send fewer (WithPolicySigners). Counted
	// per signer, since a cross-phase signer is asked twice.
	pending := make(map[string]int, len(requiredSigners))
	for _, signerIdentity := range requiredSigners {
		pending[signerIdentity.UniqueID()]++
	}
	// a request already received for a signer this node did not derive would otherwise go
	// unanswered while both sides wait out their timeouts
	if req := s.tx.FromSignatureRequest; req != nil && pending[req.Signer.UniqueID()] <= 0 {
		return errors.Wrapf(ErrSignerIdentityMismatch, "signature request's signer [%s] is not a required signer of this node", req.Signer)
	}
	// one deadline for collection and distribution, so N requests cannot take N budgets
	budget := s.receiveBudget
	if budget == 0 {
		budget = DefaultReceiveTransactionTimeout
	}
	s.deadline = s.clock().Add(budget)
	for i := range requiredSigners {
		more, err := s.handleSignatureRequestFor(context, typedSession, i, pending, tokenRequestToSign)
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}

	return nil
}

// handleSignatureRequestFor answers one signature request, reporting whether more may follow.
func (s *EndorseView) handleSignatureRequestFor(context view.Context, typedSession *jsession.TypedSession, i int, pending map[string]int, tokenRequestToSign []byte) (bool, error) {
	signatureRequest := &SignatureRequest{}

	if i == 0 && s.tx.FromSignatureRequest != nil {
		signatureRequest = s.tx.FromSignatureRequest
	} else {
		logger.DebugfContext(context.Context(), "receiving signature request...")
		// The remaining collection budget, not a shorter per-request deadline: the initiator
		// may send fewer requests (WithPolicySigners), making this the receive that takes
		// the distributed transaction.
		env, err := s.receiveEnvelope(typedSession)
		if err != nil {
			return false, errors.Wrap(err, "failed reading signature request")
		}
		switch env.Type {
		case TypeSignatureRequest:
		case TypeTransaction, TypeTransactionResponse:
			// the initiator moved on to distribution: fewer requests than expected, not a timeout
			logger.DebugfContext(context.Context(), "signature collection ended early with a [%s] message, no further requests expected", env.Type)
			s.pendingMessage = env

			return false, nil
		default:
			return false, errors.Join(errors.Errorf("unexpected message type [%s]", env.Type), jsession.ErrTypeMismatch)
		}
		if err := json.Unmarshal(env.Body, signatureRequest); err != nil {
			return false, errors.Wrap(err, "failed unmarshalling signature request")
		}
	}

	signerIdentity := signatureRequest.Signer
	if pending[signerIdentity.UniqueID()] <= 0 {
		outstanding := 0
		for _, n := range pending {
			outstanding += n
		}

		return false, errors.Wrapf(
			ErrSignerIdentityMismatch,
			"signature request's signer [%s] is not an outstanding required signer, [%d] still pending",
			signerIdentity,
			outstanding,
		)
	}
	pending[signerIdentity.UniqueID()]--

	// sign the token request with the expected identity
	sigService := s.tx.TokenService().SigService()
	signer, err := sigService.GetSigner(context.Context(), token.Identity(signerIdentity))
	if err != nil {
		// no registered signer: the metadata may describe it as an owner signer
		derived, derr := deriveOwnerSigner(context.Context(), sigService, s.tx.Request(), token.Identity(signerIdentity))
		if derr != nil || derived == nil {
			return false, errors.Wrapf(err, "cannot find signer for [%s]", signerIdentity)
		}
		signer = derived
	}
	sigma, err := signer.Sign(tokenRequestToSign)
	if err != nil {
		return false, errors.Wrapf(err, "failed signing request")
	}
	logger.DebugfContext(context.Context(), "Send back signature [%s][%s]", signerIdentity, utils.Hashable(sigma))
	if err := typedSession.SendTyped(context.Context(), &SignaturePayload{Signature: sigma}, TypeSignature); err != nil {
		return false, errors.Wrapf(err, "failed sending signature back")
	}

	return true, nil
}

// receiveTransaction is used to intercept the last round of transaction distribution from CollectEndorsementsView.
// Indeed, after having collected the auditor signatures, if needed, and the approval,
// CollectEndorsementsView distributes the token request with the additional signatures.
func (s *EndorseView) receiveTransaction(context view.Context) ([]byte, error) {
	logger.DebugfContext(context.Context(), "receive transaction...")
	tx, err := s.nextTransaction(context)
	if err != nil {
		return nil, errors.Wrapf(err, "failed receiving transaction")
	}

	if err := validateEndorsedTransaction(s.tx, tx); err != nil {
		return nil, err
	}

	return tx.FromRaw, nil
}

// nextTransaction returns the distributed transaction, reusing a pendingMessage if set.
// It reads under the collection deadline and accepts only transaction envelopes.
func (s *EndorseView) nextTransaction(context view.Context) (*Transaction, error) {
	env := s.pendingMessage
	s.pendingMessage = nil
	if env == nil {
		var err error
		env, err = s.receiveEnvelope(jsession.NewTypedSessionFromContext(context))
		if err != nil {
			return nil, err
		}
	}
	switch env.Type {
	case TypeTransaction, TypeTransactionResponse:
	case TypeSignatureRequest:
		// the initiator asked for more signatures than this node derived
		return nil, errors.Wrapf(ErrSignerIdentityMismatch, "unexpected signature request, no required signer outstanding")
	default:
		return nil, errors.Join(errors.Errorf("unexpected message type [%s]", env.Type), jsession.ErrTypeMismatch)
	}

	tx, err := transactionFromEnvelope(context, env)
	if err != nil {
		return nil, err
	}
	if err := tx.IsValid(context.Context()); err != nil {
		return nil, errors.WithMessagef(err, "invalid transaction %s", tx.ID())
	}

	return tx, nil
}

// receiveEnvelope reads the next envelope with the time left before s.deadline.
func (s *EndorseView) receiveEnvelope(typedSession *jsession.TypedSession) (*jsession.Envelope, error) {
	remaining := s.deadline.Sub(s.clock())
	if remaining <= 0 {
		return nil, errors.Join(utilsession.ErrTimeout, ErrTimeout)
	}
	env, err := typedSession.ReceiveOneOfTyped(remaining, TypeSignatureRequest, TypeTransaction, TypeTransactionResponse)
	if err != nil {
		if errors.Is(err, utilsession.ErrTimeout) {
			return nil, errors.Join(err, ErrTimeout)
		}

		return nil, err
	}

	return env, nil
}

// clock returns the current time from s.now, or time.Now when unset.
func (s *EndorseView) clock() time.Time {
	if s.now != nil {
		return s.now()
	}

	return time.Now()
}

func validateEndorsedTransaction(expected, received *Transaction) error {
	if expected == nil || expected.Payload == nil || received == nil || received.Payload == nil {
		return errors.New("invalid endorsed transaction: transaction or payload is nil")
	}
	if expected.TokenRequest == nil || received.TokenRequest == nil {
		return errors.New("invalid endorsed transaction: token request is nil")
	}
	m1, err := expected.TokenRequest.MarshalToSign()
	if err != nil {
		return errors.Wrap(err, "failed to marshal token request to sign from the local transaction")
	}
	m2, err := received.TokenRequest.MarshalToSign()
	if err != nil {
		return errors.Wrap(err, "failed to marshal token request to sign from the remote transaction")
	}
	if !bytes.Equal(m1, m2) {
		return errors.New("invalid endorsed transaction: token request changed")
	}
	if expected.ID() != received.ID() || !expected.TMSID().Equal(received.TMSID()) {
		return errors.New("invalid endorsed transaction: transaction identity changed")
	}
	if !bytes.Equal(expected.TxID.Nonce, received.TxID.Nonce) || !bytes.Equal(expected.TxID.Creator, received.TxID.Creator) {
		return errors.New("invalid endorsed transaction: network transaction identity changed")
	}
	if !bytes.Equal(expected.Signer, received.Signer) {
		return errors.New("invalid endorsed transaction: network signer changed")
	}
	if !equalTransient(expected.Transient, received.Transient) {
		return errors.New("invalid endorsed transaction: transient data changed")
	}

	return nil
}

func equalTransient(left, right map[string][]byte) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		other, ok := right[key]
		if !ok || !bytes.Equal(value, other) {
			return false
		}
	}

	return true
}

// ack sends back an acknowledgement message to the initiator of the endorsement collection process.
func (s *EndorseView) ack(context view.Context, msg []byte) error {
	inSession := context.Session()
	// Send back an acknowledgement
	idProvider, err := dep.GetNetworkIdentityProvider(context)
	if err != nil {
		return errors.Wrapf(err, "failed getting identity provider")
	}
	defaultIdentity := idProvider.DefaultIdentity()
	logger.DebugfContext(context.Context(), "signing ack response [%s] with identity [%s]", utils.Hashable(msg), defaultIdentity)
	signer, err := idProvider.GetSigner(defaultIdentity)
	if err != nil {
		return errors.WithMessagef(err, "failed to get signer for default identity")
	}
	sigma, err := signer.Sign(msg)
	if err != nil {
		return errors.WithMessagef(err, "failed to sign ack response")
	}
	logger.DebugfContext(context.Context(), "ack response: [%s] from [%s]", utils.Hashable(sigma), defaultIdentity)
	if err := jsession.NewTypedSession(context, inSession).SendTyped(context.Context(), &SignaturePayload{Signature: sigma}, TypeSignature); err != nil {
		return errors.WithMessagef(err, "failed sending ack")
	}

	return nil
}

// withIdentityNestingLimits returns ctx carrying the node's configured bounds on composite
// identity nesting, so signer expansion matches what the validator accepts. A node without a
// ResourceLimitsProvider gets the defaults, as unseeded identity paths do.
func withIdentityNestingLimits(sp token.ServiceProvider, ctx context.Context) (context.Context, error) {
	provider, err := dep.GetResourceLimitsProvider(sp)
	if err != nil {
		logger.DebugfContext(ctx, "no resource limits provider, using the default identity nesting limits: %s", err)
		d := utils.DefaultResourceLimits()

		return driver2.WithIdentityNestingLimits(ctx, d.MaxIdentityDepth, d.MaxIdentityComponents), nil
	}
	limits, err := provider.ResourceLimits()
	if err != nil {
		return nil, errors.Wrap(err, "failed resolving resource limits")
	}

	return driver2.WithIdentityNestingLimits(ctx, limits.MaxIdentityDepth, limits.MaxIdentityComponents), nil
}

// extractDerivedSigners returns the transfer signers, not in known, that the request metadata
// describes as owner signers and that this node can derive a signer for.
func (s *EndorseView) extractDerivedSigners(ctx context.Context, known []token.Identity) ([]token.Identity, error) {
	seen := collections.NewSet[string]()
	for _, id := range known {
		seen.Add(id.UniqueID())
	}
	sigService := s.tx.TokenService().SigService()
	var res []token.Identity
	for _, id := range s.tx.Request().TransferSigners() {
		if id.IsNone() || seen.Contains(id.UniqueID()) {
			continue
		}
		seen.Add(id.UniqueID())
		signer, err := deriveOwnerSigner(ctx, sigService, s.tx.Request(), id)
		if err != nil {
			return nil, err
		}
		if signer != nil {
			res = append(res, id)
		}
	}

	return res, nil
}

// extractRequiredSigners extracts from the given token request a list of identities that can generate a signature over it.
func extractRequiredSigners(ctx context.Context, sigService dep.SignatureService, request *token.Request) ([]token.Identity, error) {
	issuerSigners := request.IssueSigners()
	transferSigners := request.TransferSigners()
	res := make([]token.Identity, 0, len(issuerSigners)+len(transferSigners))
	if err := appendSignerGroup(ctx, &res, issuerSigners); err != nil {
		return nil, errors.Wrapf(err, "failed collecting issue signers")
	}
	if err := appendSignerGroup(ctx, &res, transferSigners); err != nil {
		return nil, errors.Wrapf(err, "failed collecting transfer signers")
	}
	subset := make([]token.Identity, 0, len(res))
	for _, res := range res {
		isMe, err := sigService.IsMe(ctx, res)
		if err != nil {
			return nil, errors.Wrapf(err, "failed checking if signer [%s] is me", res)
		}
		if isMe {
			subset = append(subset, res)
		}
	}

	return subset, nil
}

// appendSignerGroup appends one group's signers, deduplicated within the group to match
// requestSignatures' remoteSeen. Each composite occurrence is its own group; ctx bounds depth.
func appendSignerGroup(ctx context.Context, res *[]token.Identity, signers []token.Identity) error {
	seen := collections.NewSet[string]()
	for _, signer := range signers {
		components, composite, err := unwrapComposite(signer)
		if err != nil {
			return err
		}
		if !composite {
			if seen.Contains(signer.UniqueID()) {
				continue
			}
			seen.Add(signer.UniqueID())
			*res = append(*res, signer)

			continue
		}
		inner, err := enterCompositeSigner(ctx, signer, len(components))
		if err != nil {
			return err
		}
		if err := appendSignerGroup(inner, res, components); err != nil {
			return err
		}
	}

	return nil
}

// enterCompositeSigner checks a composite signer against the depth and component-count bounds
// in ctx, and returns the context for its components.
func enterCompositeSigner(ctx context.Context, signer token.Identity, components int) (context.Context, error) {
	if maxComponents := driver2.MaxIdentityComponentsFrom(ctx); components > maxComponents {
		return nil, errors.Wrapf(driver2.ErrTooManyIdentityComponents, "composite signer [%s] has %d components, the maximum is %d", signer, components, maxComponents)
	}
	inner, err := driver2.EnterCompositeIdentity(ctx)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot expand composite signer [%s]", signer)
	}

	return inner, nil
}

// unwrapComposite returns the component identities of a composite identity (multisig or
// policy) and true; it returns false when the identity is not a composite type.
// An identity typed as multisig or policy whose body does not decode is an error, as in
// CollectEndorsementsView: handling it as a plain signer would silently drop it from the
// required signers.
func unwrapComposite(signer token.Identity) ([]token.Identity, bool, error) {
	idType, typed := typeOf(signer)
	if !typed {
		return nil, false, nil
	}
	switch idType {
	case multisig.Multisig:
		multiSigners, _, err := multisig.Unwrap(signer)
		if err != nil {
			return nil, false, errors.Wrapf(err, "failed unwrapping multi-sig identity [%s]", signer)
		}
		if len(multiSigners) == 0 {
			return nil, false, nil
		}

		return multiSigners, true, nil
	case boolpolicy.Policy:
		pi, _, err := boolpolicy.Unwrap(signer)
		if err != nil {
			return nil, false, errors.Wrapf(err, "failed unwrapping policy identity [%s]", signer)
		}
		components := make([]token.Identity, len(pi.Identities))
		for i, b := range pi.Identities {
			components[i] = token.Identity(b)
		}

		return components, true, nil
	default:
		return nil, false, nil
	}
}

// typeOf returns the type of the given typed identity, or false when it is not a typed identity.
func typeOf(id token.Identity) (identity.Type, bool) {
	ti, err := identity.UnmarshalTypedIdentity(id)
	if err != nil {
		return 0, false
	}

	return ti.Type, true
}
