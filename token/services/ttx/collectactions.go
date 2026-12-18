/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"context"
	"math/big"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	session2 "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
)

// Actions holds a list of transfer actions to collect from parties.
type Actions struct {
	Transfers []*ActionTransfer
}

// ActionTransfer describe a transfer operation
type ActionTransfer struct {
	// From is the sender
	From view.Identity
	// Type of tokens to transfer
	Type token2.Type
	// Amount to transfer
	Amount uint64
	// Recipient is the recipient of the transfer
	Recipient view.Identity
}

type collectActionsView struct {
	tx      *Transaction
	actions *Actions
}

// NewCollectActionsView returns an instance of collectActionsView.
// The view does the following:
// For each action, the view contact the recipient by sending as first message the transaction.
// Then, the view waits for the answer and append it to the transaction.
func NewCollectActionsView(tx *Transaction, actions ...*ActionTransfer) *collectActionsView {
	return &collectActionsView{
		tx: tx,
		actions: &Actions{
			Transfers: actions,
		},
	}
}

func (c *collectActionsView) Call(context view.Context) (any, error) {
	if c.tx == nil || c.tx.Payload == nil || c.tx.TokenRequest == nil {
		return nil, errors.New("transaction is nil or uninitialized")
	}
	ts := c.tx.TokenService()
	if ts == nil {
		return nil, errors.New("token management service is nil")
	}

	for _, actionTransfer := range c.actions.Transfers {
		if actionTransfer == nil {
			return nil, errors.New("action transfer is nil")
		}
		if w, err := ts.WalletManager().OwnerWallet(context.Context(), actionTransfer.From); err == nil {
			if err := c.collectLocal(context, actionTransfer, w); err != nil {
				return nil, err
			}
		} else {
			if err := c.collectRemote(context, actionTransfer); err != nil {
				return nil, err
			}
		}
	}

	return c.tx, nil
}

func (c *collectActionsView) collectLocal(context view.Context, actionTransfer *ActionTransfer, w *token.OwnerWallet) error {
	party := actionTransfer.From
	logger.DebugfContext(context.Context(), "collect local from [%s]", party)

	es, err := endpoint.GetService(context)
	if err != nil {
		return errors.Wrap(err, "failed getting endpoint service")
	}
	longTermIdentity, _, _, err := es.Resolve(context.Context(), party)
	if err != nil {
		return errors.Wrapf(err, "cannot resolve long term network identity for [%s]", party)
	}

	return bindNewActions(context.Context(), c.tx, identityBinder{bind: es.Bind}, token.Identity(longTermIdentity), func() error {
		if err := c.tx.Transfer(context.Context(), w, actionTransfer.Type, []uint64{actionTransfer.Amount}, []view.Identity{actionTransfer.Recipient}); err != nil {
			return errors.Wrap(err, "failed creating transfer for action")
		}

		return nil
	})
}

func (c *collectActionsView) collectRemote(context view.Context, actionTransfer *ActionTransfer) error {
	party := actionTransfer.From
	logger.DebugfContext(context.Context(), "collect remote from [%s]", party)

	ts, err := session2.NewTypedSessionForCaller(context, context.Initiator(), party)
	if err != nil {
		return errors.Wrap(err, "failed getting session")
	}

	// Send transaction, actions, action
	txRaw, err := c.tx.Bytes(context.Context())
	if err != nil {
		return errors.Wrap(err, "failed marshalling transaction")
	}
	if err := ts.SendTyped(context.Context(), &TransactionPayload{Raw: txRaw}, TypeTransaction); err != nil {
		return errors.Wrap(err, "failed sending transaction")
	}
	if err := ts.SendTyped(context.Context(), c.actions, TypeActions); err != nil {
		return errors.Wrapf(err, "failed sending actions")
	}
	if err := ts.SendTyped(context.Context(), actionTransfer, TypeActionTransfer); err != nil {
		return errors.Wrapf(err, "failed sending action")
	}

	// Wait to receive a content back
	var txResponse TransactionPayload
	if err := ts.ReceiveTyped(TypeTransactionResponse, &txResponse); err != nil {
		return errors.Wrap(err, "failed reading message")
	}
	txPayload := &Payload{
		Transient:    map[string][]byte{},
		TokenRequest: token.NewRequest(nil, ""),
	}
	err = unmarshal(c.tx.NetworkProvider, txPayload, txResponse.Raw)
	if err != nil {
		return errors.Wrap(err, "failed unmarshalling reply")
	}

	// Check transaction identity and TMSID match before adopting response
	if txPayload.ID != c.tx.ID() || string(txPayload.TokenRequest.ID()) != c.tx.ID() {
		return errors.Errorf("response transaction ID mismatch: got [%s/%s], expected [%s]", txPayload.ID, txPayload.TokenRequest.ID(), c.tx.ID())
	}
	if !txPayload.tmsID.Equal(c.tx.TMSID()) {
		return errors.Errorf("response TMSID mismatch: got [%s], expected [%s]", txPayload.tmsID, c.tx.TMSID())
	}
	if err := c.tx.TokenService().SetTokenManagementService(txPayload.TokenRequest); err != nil {
		return errors.Wrap(err, "failed setting token management service")
	}
	if err := txPayload.TokenRequest.IsValid(context.Context()); err != nil {
		return errors.Wrap(err, "failed verifying response")
	}
	if err := c.checkNewActions(context, party, txPayload.TokenRequest); err != nil {
		return err
	}
	if err := verifyCollectedActionTransfer(context.Context(), c.tx.TokenRequest, txPayload.TokenRequest, actionTransfer); err != nil {
		return errors.Wrap(err, "counterparty response did not fulfill requested transfer action")
	}

	es, err := endpoint.GetService(context)
	if err != nil {
		return errors.Wrap(err, "failed getting endpoint service")
	}

	return c.appendResponse(context.Context(), es, party, txPayload)
}

// verifyCollectedActionTransfer verifies that incoming appends exactly one new transfer action
// over existing (no piggybacked extra actions) and increases outputs to actionTransfer.Recipient
// of actionTransfer.Type by at least actionTransfer.Amount.
func verifyCollectedActionTransfer(ctx context.Context, existing, incoming *token.Request, actionTransfer *ActionTransfer) error {
	if existing == nil || existing.Actions == nil || incoming == nil || incoming.Actions == nil {
		return errors.New("token request or actions are nil")
	}
	if actionTransfer == nil {
		return errors.New("action transfer is nil")
	}
	existingCount := len(existing.Actions.Actions)
	incomingActions := incoming.Actions.Actions
	if len(incomingActions) != existingCount+1 {
		return errors.Errorf("expected exactly one new action, got [%d] (had [%d])", len(incomingActions), existingCount)
	}
	if len(incoming.Transfers()) != len(existing.Transfers())+1 {
		return errors.Errorf("expected exactly one new transfer action, got [%d] (had [%d])", len(incoming.Transfers()), len(existing.Transfers()))
	}
	if actionTransfer.Amount == 0 {
		return nil
	}
	beforeOut, err := existing.Outputs(ctx)
	if err != nil {
		return errors.Wrap(err, "failed reading existing outputs")
	}
	afterOut, err := incoming.Outputs(ctx)
	if err != nil {
		return errors.Wrap(err, "failed reading incoming outputs")
	}
	recipient := token.Identity(actionTransfer.Recipient)
	beforeSum := beforeOut.ByRecipient(recipient).ByType(actionTransfer.Type).Sum()
	afterSum := afterOut.ByRecipient(recipient).ByType(actionTransfer.Type).Sum()
	delta := new(big.Int).Sub(afterSum, beforeSum)
	expected := new(big.Int).SetUint64(actionTransfer.Amount)
	if delta.Cmp(expected) < 0 {
		return errors.Errorf("transferred amount [%s] of type [%s] to [%s] is less than requested [%d]", delta.String(), actionTransfer.Type, recipient.UniqueID(), actionTransfer.Amount)
	}

	return nil
}

// checkNewActions rejects a response that would make this node sign for an action it did not author.
// CollectEndorsementsView signs for every signer it controls, so the actions that the response
// adds must be transfers whose signers, composite ones expanded, are all remote.
// The check on the signers is done on the request metadata, the same data that signing uses.
func (c *collectActionsView) checkNewActions(context view.Context, party view.Identity, incoming *token.Request) error {
	if c.tx.TokenRequest.Actions == nil {
		return errors.New("existing token request actions are nil")
	}
	existing := len(c.tx.TokenRequest.Actions.Actions)
	if incoming.Actions == nil || len(incoming.Actions.Actions) < existing {
		return errors.Errorf("[%s] returned fewer actions than the request has", party)
	}
	if incoming.Metadata == nil {
		return errors.Errorf("[%s] returned nil token request metadata", party)
	}
	for i, action := range incoming.Actions.Actions[existing:] {
		if action == nil {
			return errors.Errorf("[%s] added a nil action at [%d]", party, existing+i)
		}
		if action.Type == request.ActionType_ACTION_TYPE_ISSUE {
			return errors.Errorf("[%s] added an issue action at [%d], only transfers can be collected", party, existing+i)
		}
		if action.Type != request.ActionType_ACTION_TYPE_TRANSFER {
			return errors.Errorf("[%s] added an unsupported action type [%s] at [%d], only transfers can be collected", party, action.Type, existing+i)
		}
	}

	for _, s := range incoming.IssueSignersWithActions() {
		if int(s.ActionID) >= existing {
			return errors.Errorf("[%s] added an issue action at [%d], only transfers can be collected", party, s.ActionID)
		}
	}
	var signers []token.Identity
	for _, s := range incoming.TransferSignersWithActions() {
		if int(s.ActionID) >= existing {
			signers = append(signers, s.Signer)
		}
	}
	nesting, err := withIdentityNestingLimits(context, context.Context())
	if err != nil {
		return err
	}
	var flat []token.Identity
	if err := appendSignerGroup(nesting, &flat, signers); err != nil {
		return errors.Wrapf(err, "failed expanding the signers of the actions added by [%s]", party)
	}
	for _, signer := range flat {
		mine, err := c.isControlledLocally(context, incoming, signer)
		if err != nil {
			return errors.Wrapf(err, "failed checking if signer [%s] added by [%s] is local", signer, party)
		}
		if mine {
			return errors.Errorf("[%s] added an action that requires the signature of the local identity [%s]", party, signer)
		}
	}

	return nil
}

// isControlledLocally returns true if this node can sign for id, as CollectEndorsementsView would.
// An error means that this could not be determined: the caller must not treat it as "not local".
func (c *collectActionsView) isControlledLocally(context view.Context, incoming *token.Request, id token.Identity) (bool, error) {
	if id.IsNone() {
		return false, nil
	}
	ctx := context.Context()
	ts := c.tx.TokenService()
	mine, err := ts.SigService().IsMe(ctx, id)
	if err != nil || mine {
		return mine, err
	}
	if _, err := ts.SigService().GetSigner(ctx, id); err == nil {
		return true, nil
	}
	if _, err := ts.WalletManager().OwnerWallet(ctx, id); err == nil {
		return true, nil
	}
	signer, err := deriveOwnerSigner(ctx, ts.SigService(), incoming, id)
	if err != nil {
		return false, err
	}
	if signer != nil {
		return true, nil
	}

	return false, nil
}

// appendResponse appends the response of party to the transaction.
// The counterparty sent the identities in its actions, so none is proven to belong to it:
// it records routing hints for this transaction only, and writes nothing to the endpoint store.
// A signer is bound once its signature verifies, see CollectEndorsementsView.bindProven.
func (c *collectActionsView) appendResponse(ctx context.Context, es *endpoint.Service, party view.Identity, txPayload *Payload) error {
	longTermIdentity, _, _, err := es.Resolve(ctx, party)
	if err != nil {
		return errors.Wrapf(err, "cannot resolve long term network identity for [%s]", party)
	}

	return bindNewActions(ctx, c.tx, &c.tx.hints, token.Identity(longTermIdentity), func() error {
		if err := c.tx.appendPayload(txPayload); err != nil {
			return errors.Wrap(err, "failed appending payload")
		}

		return nil
	})
}

// bindNewActions runs add, then binds the external identities of the actions that add
// appended to tx's request to longTerm. Actions already in the request are left untouched.
func bindNewActions(ctx context.Context, tx *Transaction, binder token.Binder, longTerm token.Identity, add func() error) error {
	if tx == nil || tx.Payload == nil || tx.TokenRequest == nil || tx.TokenRequest.Metadata == nil {
		return errors.New("transaction or token request metadata is nil")
	}
	from := len(tx.TokenRequest.Metadata.Actions)
	if err := add(); err != nil {
		return err
	}
	if tx.TokenRequest == nil || tx.TokenRequest.Metadata == nil {
		return errors.New("token request metadata is nil after adding action")
	}
	// add may replace tx.TokenRequest, so read it back
	if err := tx.TokenRequest.BindActionsFrom(ctx, binder, longTerm, from, len(tx.TokenRequest.Metadata.Actions)); err != nil {
		return errors.Wrapf(err, "failed binding to [%s]", longTerm)
	}

	return nil
}

type receiveActionsView struct{}

// ReceiveAction runs the receiveActionsView.
// The view does the following: It receives the transaction, the collection of actions, and the requested action.
func ReceiveAction(context view.Context) (*Transaction, *ActionTransfer, error) {
	res, err := context.RunView(&receiveActionsView{})
	if err != nil {
		return nil, nil, err
	}
	result, ok := res.([]any)
	if !ok || len(result) != 2 {
		return nil, nil, errors.Errorf("unexpected receive action result [%T]", res)
	}
	tx, ok := result[0].(*Transaction)
	if !ok {
		return nil, nil, errors.Errorf("unexpected transaction type [%T]", result[0])
	}
	action, ok := result[1].(*ActionTransfer)
	if !ok {
		return nil, nil, errors.Errorf("unexpected action transfer type [%T]", result[1])
	}

	return tx, action, nil
}

func (r *receiveActionsView) Call(context view.Context) (any, error) {
	// transaction
	txBoxed, err := context.RunView(NewReceiveTransactionView(), view.WithSameContext())
	if err != nil {
		return nil, err
	}
	cctx, ok := txBoxed.(*Transaction)
	if !ok {
		return nil, errors.Errorf("received transaction of wrong type [%T]", txBoxed)
	}

	// Check that the transaction is valid
	if err := cctx.IsValid(context.Context()); err != nil {
		return nil, errors.WithMessagef(err, "invalid transaction %s", cctx.ID())
	}

	// actions
	ts := session2.NewTypedSessionFromContext(context)
	actions := &Actions{}
	if err := ts.ReceiveTyped(TypeActions, actions); err != nil {
		return nil, errors.Wrap(err, "failed receiving actions")
	}

	// action
	action := &ActionTransfer{}
	if err := ts.ReceiveTyped(TypeActionTransfer, action); err != nil {
		return nil, errors.Wrap(err, "failed receiving action")
	}

	return []any{cctx, action}, nil
}

type collectActionsResponderView struct {
	tx     *Transaction
	action *ActionTransfer
}

// NewCollectActionsResponderView returns an instance of the collectActionsResponderView.
// The view does the following: Sends back the transaction.
func NewCollectActionsResponderView(tx *Transaction, action *ActionTransfer) *collectActionsResponderView {
	return &collectActionsResponderView{tx: tx, action: action}
}

func (s *collectActionsResponderView) Call(context view.Context) (any, error) {
	response, err := s.tx.Bytes(context.Context())
	if err != nil {
		return nil, errors.Wrap(err, "failed marshalling ephemeral transaction")
	}

	if err := session2.NewTypedSessionFromContext(context).SendTyped(context.Context(), &TransactionPayload{Raw: response}, TypeTransactionResponse); err != nil {
		return nil, errors.Wrap(err, "failed sending back response")
	}

	return nil, nil
}
