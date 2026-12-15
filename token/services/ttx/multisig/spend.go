/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package multisig

import (
	"context"
	"slices"
	"time"

	token2 "github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/json"
	"github.com/LFDT-Panurus/panurus/token/services/identity/multisig"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// defaultSpendRequestTimeout is applied by NewRequestSpendView so callers that never
// call WithTimeout are still protected against an unresponsive co-signer.
const defaultSpendRequestTimeout = 30 * time.Second

// SpendRequest is the request to spend a token
type SpendRequest struct {
	Token *token.UnspentToken
}

// ReceiveSpendRequest receives an incoming multisig SpendRequest on the current session.
func ReceiveSpendRequest(context view.Context, _ ...ttx.TxOption) (*SpendRequest, error) {
	logger.DebugfContext(context.Context(), "receive a new spendRequest...")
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

// Bytes serializes the SpendRequest as JSON.
func (r *SpendRequest) Bytes() ([]byte, error) {
	return json.Marshal(r)
}

// String returns a human-readable representation of the requested token.
func (r *SpendRequest) String() string {
	if r.Token == nil {
		return ""
	}

	return r.Token.String()
}

// ReceiveSpendRequestView receives a SpendRequest from the context's session.
type ReceiveSpendRequestView struct{}

// NewReceiveSpendRequestView returns a new ReceiveSpendRequestView.
func NewReceiveSpendRequestView() *ReceiveSpendRequestView {
	return &ReceiveSpendRequestView{}
}

// Call implements view.View. It receives and validates that the requested token has a valid multisig owner.
func (f *ReceiveSpendRequestView) Call(context view.Context) (any, error) {
	tx := &SpendRequest{}
	s := session.NewTypedSessionFromContext(context)
	if err := s.ReceiveTypedWithTimeout(ttx.TypeSpendRequest, tx, time.Minute*4); err != nil {
		logger.ErrorfContext(context.Context(), "failed receiving request: %s", err)

		return nil, err
	}
	if tx.Token == nil {
		return nil, errors.New("invalid multisig spend request: token is nil")
	}
	if tx.Token.Id.TxId == "" {
		return nil, errors.New("invalid multisig spend request: token id is empty")
	}
	identities, ok, err := multisig.Unwrap(tx.Token.Owner)
	if err != nil {
		return nil, errors.Wrap(err, "invalid multisig spend request: failed to unwrap owner")
	}
	if !ok {
		return nil, errors.New("invalid multisig spend request: token owner is not a valid multisig identity")
	}
	if err := validateMultisigComponents(context.Context(), identities); err != nil {
		return nil, errors.Wrap(err, "invalid multisig spend request")
	}

	return tx, nil
}

// SpendResponse is the response to a SpendRequest.
type SpendResponse struct {
	Err string `json:"Err,omitempty"`
}

// RequestSpendView sends a SpendRequest to all parties and waits for their responses
type RequestSpendView struct {
	unspentToken *token.UnspentToken
	parties      []view.Identity
	options      *token2.ServiceOptions

	err     error
	timeout time.Duration
}

// NewRequestSpendView creates a RequestSpendView for the given multisig token.
func NewRequestSpendView(unspentToken *token.UnspentToken, opts ...token2.ServiceOption) *RequestSpendView {
	if unspentToken == nil {
		return &RequestSpendView{err: errors.New("unspentToken is nil")}
	}

	serviceOptions, err := token2.CompileServiceOptions(opts...)
	if err != nil {
		return &RequestSpendView{err: errors.Wrap(err, "failed to compile service options")}
	}

	identities, ok, err := multisig.Unwrap(unspentToken.Owner)
	if err != nil {
		return &RequestSpendView{err: errors.Wrap(err, "failed to unwrap identities")}
	}
	if !ok {
		return &RequestSpendView{err: errors.New("unwrapping failed")}
	}
	if err := validateMultisigComponents(context.Background(), identities); err != nil {
		return &RequestSpendView{err: errors.Wrap(err, "invalid multisig owner")}
	}

	return &RequestSpendView{
		unspentToken: unspentToken,
		parties:      ttx.ToViewIdentities(identities),
		options:      serviceOptions,
		timeout:      defaultSpendRequestTimeout,
	}
}

// Call implements view.View.
func (c *RequestSpendView) Call(vctx view.Context) (any, error) {
	if c.err != nil {
		return nil, c.err
	}

	// send Transaction to each remote party (deduplicated by session) and wait for responses
	request := &SpendRequest{Token: c.unspentToken}

	logger.DebugfContext(vctx.Context(), "Notify %d parties about request", len(c.parties))
	logger.DebugfContext(vctx.Context(), "Request (%d parties): [%v]", len(c.parties), request)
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
		logger.DebugfContext(vctx.Context(), "notify party [%s] about request...", party)
		if slices.Contains(areMe, uid) {
			// it is me, skip
			logger.DebugfContext(vctx.Context(), "notify party [%s] about request, it is me, skipping...", party)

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
		go c.collectSpendRequestAnswers(withViewContext(vctx, workerCtx), tgt.party, tgt.sess, request, timeout, collector)
	}

	logger.DebugfContext(vctx.Context(), "Wait for %d answers", len(targets))
	for range targets {
		answers, err := collector.Collect(workerCtx, 1)
		if err != nil {
			return nil, errors.Wrap(err, "failed waiting for multisig answers")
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

// WithTimeout sets the maximum duration to wait for co-signers to respond.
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

func (c *RequestSpendView) collectSpendRequestAnswers(
	context view.Context,
	party view.Identity,
	backendSession view.Session,
	request *SpendRequest,
	timeout time.Duration,
	collector *utils.AnswersCollector[string, *SpendResponse]) {
	s := session.NewTypedSession(context, backendSession)

	logger.DebugfContext(context.Context(), "send request to [%v]", party)
	if err := s.SendTyped(context.Context(), request, ttx.TypeSpendRequest); err != nil {
		collector.Send(party.UniqueID(), nil, errors.Wrapf(err, "failed to send request to [%s]", party))

		return
	}
	response := &SpendResponse{}
	if err := s.ReceiveTypedWithTimeout(ttx.TypeSpendResponse, response, timeout); err != nil {
		collector.Send(party.UniqueID(), nil, errors.Wrapf(err, "failed to receive response from [%s]", party))

		return
	}
	logger.DebugfContext(context.Context(), "received response from [%v]: [%v]", party, response.Err)

	collector.Send(party.UniqueID(), response, nil)
}

// ReceiveSpendTxView is the co-owner's view: it ACKs the SpendRequest and
// returns the assembled transaction received from the initiator without
// endorsing it. The caller is responsible for inspecting the transaction
// (e.g. confirming it consumes the expected token and does not include
// other tokens owned by this node) and, if the checks pass, running
// ttx.NewEndorseView(tx) to produce the signature.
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
// returns the unsigned spend transaction so the caller can inspect it
// before deciding whether to endorse.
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
		return nil, errors.Wrap(err, "failed to send response")
	}
	logger.DebugfContext(context.Context(), "spend response sent")

	tx, err := ttx.ReceiveTransaction(context)
	if err != nil {
		return nil, errors.Wrap(err, "failed to receive transaction")
	}
	logger.DebugfContext(context.Context(), "multisig tx received with id [%s]", tx.ID())

	return tx, nil
}
