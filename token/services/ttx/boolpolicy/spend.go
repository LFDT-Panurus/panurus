/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package boolpolicy provides a spend-coordination protocol for policy identity tokens.
// For OR policies a single co-owner can spend unilaterally; for AND policies all
// co-owners must endorse. The RequestSpendView / ReceiveSpendTxView pair mirrors the
// multisig spend protocol and is reused for the AND case.
package boolpolicy

import (
	"context"
	"slices"
	"time"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/json"
	"github.com/LFDT-Panurus/panurus/token/services/identity/boolpolicy"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// defaultSpendRequestTimeout is applied by NewRequestSpendView so callers that never
// call WithTimeout are still protected against an unresponsive co-owner.
const defaultSpendRequestTimeout = 30 * time.Second

// SpendRequest carries a policy token selected for spending to co-owners.
type SpendRequest struct {
	Token *token.UnspentToken
}

// Bytes serialises the request.
func (r *SpendRequest) Bytes() ([]byte, error) {
	return json.Marshal(r)
}

// String returns a brief description.
func (r *SpendRequest) String() string {
	if r.Token == nil {
		return ""
	}

	return r.Token.String()
}

// ReceiveSpendRequest receives an incoming SpendRequest on the current session.
func ReceiveSpendRequest(context view.Context) (*SpendRequest, error) {
	logger.DebugfContext(context.Context(), "receive a new policy spendRequest...")
	requestBoxed, err := context.RunView(NewReceiveSpendRequestView(), view.WithSameContext())
	if err != nil {
		return nil, err
	}
	request, ok := requestBoxed.(*SpendRequest)
	if !ok {
		return nil, errors.Errorf("received spendRequest of wrong type [%T]", requestBoxed)
	}

	return request, nil
}

// ReceiveSpendRequestView is the responder-side view that reads a SpendRequest.
type ReceiveSpendRequestView struct{}

// NewReceiveSpendRequestView returns a new ReceiveSpendRequestView.
func NewReceiveSpendRequestView() *ReceiveSpendRequestView {
	return &ReceiveSpendRequestView{}
}

// Call implements view.View.
func (f *ReceiveSpendRequestView) Call(context view.Context) (any, error) {
	tx := &SpendRequest{}
	s := session.NewTypedSessionFromContext(context)
	if err := s.ReceiveTypedWithTimeout(ttx.TypeSpendRequest, tx, time.Minute*4); err != nil {
		logger.ErrorfContext(context.Context(), "failed receiving request: %s", err)

		return nil, err
	}
	if tx.Token == nil {
		return nil, errors.New("invalid policy spend request: token is nil")
	}
	if tx.Token.Id.TxId == "" {
		return nil, errors.New("invalid policy spend request: token id is empty")
	}
	pi, ok, err := boolpolicy.Unwrap(tx.Token.Owner)
	if err != nil {
		return nil, errors.Wrap(err, "invalid policy spend request: failed to unwrap owner")
	}
	if !ok {
		return nil, errors.New("invalid policy spend request: token owner is not a valid policy identity")
	}
	if _, err := validatePolicyIdentity(context.Context(), pi); err != nil {
		return nil, errors.Wrap(err, "invalid policy spend request")
	}

	return tx, nil
}

// SpendResponse is the ACK returned by a co-owner after receiving a SpendRequest.
type SpendResponse struct {
	Err string `json:"Err,omitempty"`
}

// RequestSpendView sends a SpendRequest to all co-owners of a policy token and
// collects their acknowledgements.  This is needed for AND policies; OR-policy
// spends can skip this step.
type RequestSpendView struct {
	unspentToken *token.UnspentToken
	parties      []view.Identity
	options      *token2.ServiceOptions

	err     error
	timeout time.Duration
}

// NewRequestSpendView creates a RequestSpendView for the given policy token.
func NewRequestSpendView(unspentToken *token.UnspentToken, opts ...token2.ServiceOption) *RequestSpendView {
	if unspentToken == nil {
		return &RequestSpendView{err: errors.New("unspentToken is nil")}
	}
	serviceOptions, err := token2.CompileServiceOptions(opts...)
	if err != nil {
		return &RequestSpendView{err: errors.Wrap(err, "failed to compile service options")}
	}
	pi, ok, err := boolpolicy.Unwrap(unspentToken.Owner)
	if err != nil {
		return &RequestSpendView{err: errors.Wrap(err, "failed to unwrap policy identity")}
	}
	if !ok {
		return &RequestSpendView{err: errors.New("token is not a policy identity")}
	}
	ast, err := validatePolicyIdentity(context.Background(), pi)
	if err != nil {
		return &RequestSpendView{err: err}
	}
	// If the caller passed ttx.WithPolicySigners(...), contact only that quorum subset
	// and verify that it actually satisfies the policy expression.
	endorseOpts, err := ttx.CompileCollectEndorsementsOpts(opts...)
	if err != nil {
		return &RequestSpendView{err: errors.Wrap(err, "failed to compile endorsement options")}
	}
	var allowed map[string]struct{}
	if len(endorseOpts.PolicySigners) > 0 {
		allowed = make(map[string]struct{}, len(endorseOpts.PolicySigners))
		for _, id := range endorseOpts.PolicySigners {
			allowed[id.UniqueID()] = struct{}{}
		}
	}
	selected := make([]bool, len(pi.Identities))
	parties := make([]view.Identity, 0, len(pi.Identities))
	for i, b := range pi.Identities {
		id := view.Identity(b)
		if allowed != nil {
			if _, ok := allowed[id.UniqueID()]; !ok {
				continue
			}
			selected[i] = true
		} else if !policyReferencesIndex(ast, i) {
			continue
		} else {
			selected[i] = true
		}
		parties = append(parties, id)
	}
	if allowed != nil && !ast.Eval(selected) {
		return &RequestSpendView{err: errors.Errorf("selected policy signers do not satisfy policy [%s]", pi.Policy)}
	}

	return &RequestSpendView{
		unspentToken: unspentToken,
		parties:      parties,
		options:      serviceOptions,
		timeout:      defaultSpendRequestTimeout,
	}
}

// WithTimeout sets the maximum time to wait for all co-owners to respond.
// Non-positive durations are ignored and fall back to the default timeout.
func (c *RequestSpendView) WithTimeout(timeout time.Duration) *RequestSpendView {
	if timeout > 0 {
		c.timeout = timeout
	}

	return c
}

type embeddedViewContext = view.Context

type contextOverrideViewContext struct {
	embeddedViewContext
	ctx context.Context //nolint:containedctx // implements view.Context.Context() to propagate worker cancellation
}

func (c contextOverrideViewContext) Context() context.Context {
	return c.ctx
}

func withViewContext(vctx view.Context, ctx context.Context) contextOverrideViewContext {
	return contextOverrideViewContext{embeddedViewContext: vctx, ctx: ctx}
}

// Call implements view.View.
func (c *RequestSpendView) Call(vctx view.Context) (any, error) {
	if c.err != nil {
		return nil, c.err
	}
	request := &SpendRequest{Token: c.unspentToken}
	tms, err := token2.GetManagementService(vctx, token2.WithTMSID(c.options.TMSID()))
	if err != nil {
		return nil, errors.Wrapf(err, "failed getting TMS for [%s]", c.options.TMSID())
	}
	areMe, err := tms.SigService().AreMe(vctx.Context(), ttx.ToTokenIdentities(c.parties)...)
	if err != nil {
		return nil, errors.Wrap(err, "failed checking which parties are me")
	}
	type remoteTarget struct {
		party view.Identity
		sess  view.Session
	}
	var targets []remoteTarget
	seenParty := make(map[string]struct{}, len(c.parties))
	seenSess := make(map[string]struct{}, len(c.parties))
	for _, party := range c.parties {
		if party.IsNone() {
			continue
		}
		uid := party.UniqueID()
		if _, dup := seenParty[uid]; dup {
			continue
		}
		seenParty[uid] = struct{}{}
		if slices.Contains(areMe, uid) {
			continue
		}
		backendSession, err := vctx.GetSession(c, party, vctx.Initiator())
		if err != nil {
			return nil, errors.Wrapf(err, "failed to create session with [%s]", party)
		}
		if sid := backendSession.Info().ID; sid != "" {
			if _, dup := seenSess[sid]; dup {
				continue
			}
			seenSess[sid] = struct{}{}
		}
		targets = append(targets, remoteTarget{party: party, sess: backendSession})
	}
	if len(targets) == 0 {
		return nil, nil
	}

	timeout := c.timeout
	if timeout <= 0 {
		timeout = defaultSpendRequestTimeout
	}
	workerCtx, cancel := context.WithTimeout(vctx.Context(), timeout)
	defer cancel()

	collector := utils.NewAnswersCollector[string, *SpendResponse](len(targets), timeout)
	for _, tgt := range targets {
		go c.collectAnswers(withViewContext(vctx, workerCtx), tgt.party, tgt.sess, request, timeout, collector)
	}
	for range targets {
		answers, err := collector.Collect(workerCtx, 1)
		if err != nil {
			return nil, errors.Wrap(err, "failed waiting for policy answers")
		}
		a := answers[0]
		if a.Err != nil {
			return nil, errors.Wrapf(a.Err, "failure from [%s]", a.Key)
		}
		if a.Value != nil && a.Value.Err != "" {
			return nil, errors.Errorf("failure from [%s]: %s", a.Key, a.Value.Err)
		}
	}

	return nil, nil
}

func (c *RequestSpendView) collectAnswers(context view.Context, party view.Identity, backendSession view.Session, request *SpendRequest, timeout time.Duration, collector *utils.AnswersCollector[string, *SpendResponse]) {
	s := session.NewTypedSession(context, backendSession)
	if err := s.SendTyped(context.Context(), request, ttx.TypeSpendRequest); err != nil {
		collector.Send(party.UniqueID(), nil, errors.Wrapf(err, "failed to send request to [%s]", party))

		return
	}
	response := &SpendResponse{}
	if err := s.ReceiveTypedWithTimeout(ttx.TypeSpendResponse, response, timeout); err != nil {
		collector.Send(party.UniqueID(), nil, errors.Wrapf(err, "failed to receive response from [%s]", party))

		return
	}
	logger.DebugfContext(context.Context(), "received response from [%v]", party)
	collector.Send(party.UniqueID(), response, nil)
}

// ReceiveSpendTxView is the co-owner's view for AND-policy spends: it ACKs
// the SpendRequest and returns the assembled transaction received from the
// initiator without endorsing it. The caller inspects the transaction and,
// if the checks pass, runs ttx.NewEndorseView(tx) to produce the signature.
//
// Splitting receive from endorse lets the application decide which
// business-logic checks to apply rather than baking a fixed policy into
// the library.
type ReceiveSpendTxView struct {
	request *SpendRequest
}

// NewReceiveSpendTxView returns a new ReceiveSpendTxView for the given request.
func NewReceiveSpendTxView(request *SpendRequest) *ReceiveSpendTxView {
	return &ReceiveSpendTxView{request: request}
}

// ReceiveSpendTx is a convenience wrapper that runs ReceiveSpendTxView and
// returns the unsigned spend transaction so the caller can inspect it before
// deciding whether to endorse.
func ReceiveSpendTx(context view.Context, request *SpendRequest) (*Transaction, error) {
	resultBoxed, err := context.RunView(NewReceiveSpendTxView(request), view.WithSameContext())
	if err != nil {
		return nil, errors.Wrap(err, "failed to receive spend transaction")
	}
	result, ok := resultBoxed.(*ttx.Transaction)
	if !ok {
		return nil, errors.Errorf("received result of wrong type [%T]", resultBoxed)
	}

	return &Transaction{Transaction: result}, nil
}

// Call implements view.View. It sends the SpendResponse ACK, receives the
// assembled transaction, and returns it without endorsing. Endorsement is
// the caller's responsibility once any business-logic checks pass.
func (a *ReceiveSpendTxView) Call(context view.Context) (any, error) {
	s := session.NewTypedSessionFromContext(context)
	if err := s.SendTyped(context.Context(), &SpendResponse{}, ttx.TypeSpendResponse); err != nil {
		return nil, errors.Wrap(err, "failed to send spend response")
	}
	tx, err := ttx.ReceiveTransaction(context)
	if err != nil {
		return nil, errors.Wrap(err, "failed to receive transaction")
	}

	return tx, nil
}
