/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"bytes"
	"context"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/network"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
	"google.golang.org/protobuf/proto"
)

const (
	// TokenNamespace is the default token namespace identifier.
	TokenNamespace = "tns"
)

// Payload contains the core data of a token transaction including the transaction ID,
// signer identity, token request, and network envelope. It represents the serializable
// portion of a transaction that can be transmitted over the network.
type Payload struct {
	TxID      network.TxID
	ID        string
	tmsID     token.TMSID
	Signer    view.Identity
	Transient network.TransientMap

	TokenRequest *token.Request
	Envelope     *network.Envelope
}

// Transaction models a token transaction
type Transaction struct {
	*Payload

	TMS              TokenManagementServiceWithExtensions
	NetworkProvider  GetNetworkFunc
	Opts             *TxOptions
	EndpointResolver *endpoint.Service
	// hints are the unproven routes to the counterparties' identities, see routeHints.
	hints routeHints
	// FromRaw contains the raw material used to unmarshall this transaction.
	// It is nil if the transaction was created from scratch.
	FromRaw              []byte
	FromSignatureRequest *SignatureRequest
}

// NewAnonymousTransaction returns a new Transaction whose envelope will be signed by an anonymous identities.
// Options can be further used to customize the transaction.
func NewAnonymousTransaction(context view.Context, opts ...TxOption) (*Transaction, error) {
	txOpts, err := CompileOpts(opts...)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed compiling tx options")
	}
	tms, err := token.GetManagementService(
		context,
		token.WithTMSID(txOpts.TMSID),
	)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get token management service")
	}
	net := network.GetInstance(context, tms.Network(), tms.Channel())
	if net == nil {
		return nil, errors.New("failed to get network")
	}
	id, err := net.AnonymousIdentity()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed getting anonymous identity for transaction")
	}

	return NewTransaction(context, id, opts...)
}

// NewTransaction returns a new token transaction whose envelope will be signed by the signer bound to the given identity..
// Options can be further used to customize the transaction.
// The given identity must be recognizable by the target network.
// For example, in case of fabric, the signer must be a valid fabric identity.
// If the passed signer is nil, then the default identity is used.
func NewTransaction(context view.Context, signer view.Identity, opts ...TxOption) (*Transaction, error) {
	txOpts, err := CompileOpts(opts...)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed compiling tx options")
	}

	tms, err := dep.GetManagementService(
		context,
		token.WithTMSID(txOpts.TMSID),
	)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get token management service")
	}

	networkProvider, err := dep.GetNetworkProvider(context)
	if err != nil {
		return nil, errors.Join(err, ErrDepNotAvailableInContext)
	}

	networkService, err := networkProvider.GetNetwork(tms.Network(), tms.Channel())
	if err != nil {
		return nil, errors.Wrap(err, "failed to get network")
	}

	if txOpts.AnonymousTransaction && signer.IsNone() {
		// set the signer to anonymous
		id, err := networkService.AnonymousIdentity()
		if err != nil {
			return nil, errors.WithMessagef(err, "failed getting anonymous identity for transaction")
		}
		signer = id
	}

	var txID network.TxID
	if len(txOpts.NetworkTxID.Creator) != 0 {
		txID = txOpts.NetworkTxID
		signer = txID.Creator
	} else {
		if signer.IsNone() {
			signer = networkService.LocalMembership().DefaultIdentity()
		}
		txID = network.TxID{Creator: signer}
	}
	id := networkService.ComputeTxID(&txID)
	tr, err := tms.NewRequest(token.RequestAnchor(id))
	if err != nil {
		return nil, errors.WithMessagef(err, "failed init token request")
	}

	es, err := endpoint.GetService(context)
	if err != nil {
		return nil, errors.WithMessage(err, "failed getting endpoint service")
	}

	tx := &Transaction{
		Payload: &Payload{
			Signer:       signer,
			TokenRequest: tr,
			Envelope:     nil,
			TxID:         txID,
			ID:           id,
			tmsID:        tms.ID(),
			Transient:    map[string][]byte{},
		},
		TMS:              tms,
		NetworkProvider:  networkProvider.GetNetwork,
		Opts:             txOpts,
		EndpointResolver: es,
	}
	context.OnError(tx.Release)

	return tx, nil
}

// NewTransactionFromBytes unmarshals the given bytes into a Transaction, if possible.
func NewTransactionFromBytes(context view.Context, raw []byte) (*Transaction, error) {
	provider, err := dep.GetNetworkProvider(context)
	if err != nil {
		return nil, errors.Join(err, ErrDepNotAvailableInContext)
	}
	networkProvider := provider.GetNetwork
	payload := &Payload{
		Transient:    map[string][]byte{},
		TokenRequest: token.NewRequest(nil, ""),
	}
	if err := unmarshal(networkProvider, payload, raw); err != nil {
		return nil, errors.Join(err, ErrTxUnmarshalling)
	}
	logger.DebugfContext(context.Context(), "unmarshalling tx, id [%s]", payload.TxID)
	// check there exists a tms for this payload
	tms, err := dep.GetManagementService(context, token.WithTMSID(payload.tmsID))
	if err != nil {
		return nil, errors.Wrap(err, "failed to get token management service")
	}
	if !tms.ID().Equal(payload.tmsID) {
		return nil, errors.Errorf("failed to find tms for tmsID [%s], got [%s]", payload.tmsID, tms.ID())
	}
	// check transaction id
	if len(payload.ID) == 0 {
		return nil, errors.New("invalid transaction, transaction id is empty")
	}
	if payload.ID != string(payload.TokenRequest.ID()) {
		return nil, errors.Errorf("invalid transaction, transaction ids do not match [%s][%s]", payload.ID, payload.TokenRequest.ID())
	}
	if payload.Envelope != nil {
		if envTxID := payload.Envelope.TxID(); envTxID != "" && envTxID != payload.ID {
			return nil, errors.Errorf("invalid transaction, envelope tx id [%s] does not match transaction id [%s]", envTxID, payload.ID)
		}
	}
	if len(payload.TxID.Creator) != 0 && len(payload.TxID.Nonce) != 0 {
		nws, err := networkProvider(payload.tmsID.Network, payload.tmsID.Channel)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get network to verify transaction id")
		}
		txIDCopy := payload.TxID
		if computed := nws.ComputeTxID(&txIDCopy); computed != "" && computed != payload.ID {
			return nil, errors.Errorf("invalid transaction, computed tx id [%s] does not match payload id [%s]", computed, payload.ID)
		}
	}

	// finalize
	if err := tms.SetTokenManagementService(payload.TokenRequest); err != nil {
		return nil, errors.WithMessagef(err, "failed to set token management service")
	}
	var es *endpoint.Service
	if s, err := context.GetService(&endpoint.Service{}); err == nil {
		es, _ = s.(*endpoint.Service)
	}
	tx := &Transaction{
		Payload:          payload,
		TMS:              tms,
		NetworkProvider:  networkProvider,
		Opts:             &TxOptions{},
		EndpointResolver: es,
		FromRaw:          raw,
	}
	context.OnError(tx.Release)

	return tx, nil
}

// NewTransactionFromSignatureRequest calls NewTransactionFromBytes with the content of the signature request.
// It sets the transaction's `FromSignatureRequest` upon a success in the deserialization.
func NewTransactionFromSignatureRequest(context view.Context, sr *SignatureRequest) (*Transaction, error) {
	if sr == nil {
		return nil, errors.New("signature request is nil")
	}
	tx, err := NewTransactionFromBytes(context, sr.TX)
	if err != nil {
		return nil, err
	}
	tx.FromSignatureRequest = sr

	return tx, nil
}

// ReceiveTransaction reads from the context's session a message and tries to unmarshal the message payload as a Transaction.
func ReceiveTransaction(context view.Context, opts ...TxOption) (*Transaction, error) {
	opt, err := CompileOpts(opts...)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to parse options")
	}
	logger.DebugfContext(context.Context(), "receive a new transaction...")

	txBoxed, err := context.RunView(NewReceiveTransactionView(opts...), view.WithSameContext())
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to receive transaction")
	}

	cctx, ok := txBoxed.(*Transaction)
	if !ok {
		return nil, errors.Errorf("received transaction of wrong type [%T]", txBoxed)
	}
	logger.DebugfContext(context.Context(), "received transaction with id [%s]", cctx.ID())
	if !opt.NoTransactionVerification {
		// Check that the transaction is valid
		if err := cctx.IsValid(context.Context()); err != nil {
			return nil, errors.WithMessagef(err, "invalid transaction %s", cctx.ID())
		}
	}

	return cctx, nil
}

// ID returns the ID of this transaction. It is equal to the underlying transaction's ID.
func (t *Transaction) ID() string {
	return t.Payload.ID
}

// Network returns the network ID of this transaction.
func (t *Transaction) Network() string {
	return t.tmsID.Network
}

// Channel returns the channel ID of this transaction.
func (t *Transaction) Channel() string {
	return t.tmsID.Channel
}

// Namespace returns the namespace ID of this transaction.
func (t *Transaction) Namespace() string {
	return t.tmsID.Namespace
}

// Request returns the underlying TokenRequest of this transaction.
func (t *Transaction) Request() *token.Request {
	return t.TokenRequest
}

// NetworkTxID returns the network transaction ID of this transaction.
// The network transaction ID is the identifier the underlying network understands.
func (t *Transaction) NetworkTxID() network.TxID {
	return t.TxID
}

// Bytes returns the serialized version of the transaction.
// If eIDs is not nil, then metadata is filtered by the passed eIDs.
func (t *Transaction) Bytes(ctx context.Context, eIDs ...string) ([]byte, error) {
	logger.Debugf("marshalling tx, id [%s], for EIDs [%x]", t.TxID, eIDs)

	return marshal(ctx, t, eIDs...)
}

// Issue appends a new Issue action to the TokenRequest of this transaction
func (t *Transaction) Issue(ctx context.Context, wallet *token.IssuerWallet, receiver view.Identity, typ token2.Type, q uint64, opts ...token.IssueOption) error {
	_, err := t.TokenRequest.Issue(ctx, wallet, token.Identity(receiver), typ, q, opts...)

	return err
}

// Transfer appends a new Transfer action to the TokenRequest of this transaction
func (t *Transaction) Transfer(ctx context.Context, wallet *token.OwnerWallet, typ token2.Type, values []uint64, owners []view.Identity, opts ...token.TransferOption) error {
	_, err := t.TokenRequest.Transfer(ctx, wallet, typ, values, ToTokenIdentities(owners), opts...)

	return err
}

// Redeem appends a new Redeem action to the TokenRequest of this transaction
func (t *Transaction) Redeem(ctx context.Context, wallet *token.OwnerWallet, typ token2.Type, value uint64, opts ...token.TransferOption) error {
	// build the redeem action
	action, err := t.TokenRequest.Redeem(ctx, wallet, typ, value, opts...)
	if err != nil {
		return err
	}

	// check if the opts contain the issuer's network identity,
	// if yes, then bind it to the issuer identity in the redeem action

	// compile the options
	options, err := token.CompileTransferOptions(opts...)
	if err != nil {
		return errors.Wrap(err, "failed to compile transfer options")
	}
	issuerNetworkIdentity, err := GetFSCIssuerIdentityFromOpts(options.Attributes)
	if err != nil {
		return errors.Wrap(err, "failed to get issuer identity")
	}
	if !issuerNetworkIdentity.IsNone() {
		if t.EndpointResolver == nil {
			return errors.Errorf("cannot bind issuer identity [%s]: endpoint resolver is nil", action.GetIssuer())
		}
		if err := t.EndpointResolver.Bind(ctx, issuerNetworkIdentity, view.Identity(action.GetIssuer())); err != nil {
			return errors.Wrapf(err, "failed to bind issuer identity [%s]", action.GetIssuer())
		}
	}

	return nil
}

// Upgrade performs an upgrade operation of the passed ledger tokens.
// A proof and its challenge will be used to verify that the request of upgrade is legit.
// If the proof verifies then the passed wallet will be used to issue a new amount of tokens
// matching those whose upgrade has been requested.
func (t *Transaction) Upgrade(
	ctx context.Context,
	wallet *token.IssuerWallet,
	receiver token.Identity,
	challenge token.TokensUpgradeChallenge,
	tokens []token2.LedgerToken,
	proof token.TokensUpgradeProof,
	opts ...token.IssueOption,
) error {
	_, err := t.TokenRequest.Upgrade(ctx, wallet, receiver, challenge, tokens, proof, opts...)

	return err
}

// Outputs returns the outputs of this transaction over all the actions.
// The output stream returned can by further filter via the methods it exposes.
func (t *Transaction) Outputs(ctx context.Context) (*token.OutputStream, error) {
	return t.TokenRequest.Outputs(ctx)
}

// Inputs returns the inputs of this transaction over all the transfer actions.
// The input stream returned can be further filtered via the methods it exposes.
// It fails if any transfer action omits input sender metadata (or input token ID metadata
// on a non-graph-hiding action), so it rejects filtered copies.
func (t *Transaction) Inputs(ctx context.Context) (*token.InputStream, error) {
	return t.TokenRequest.Inputs(ctx)
}

// InputsAndOutputs returns the inputs and outputs of this transaction over all the actions.
// The input and output streams returned can by further filter via the methods they expose.
// The map returned contains the application metadata for all the involved tokens.
// Because it skips inputs and outputs whose metadata is absent (for filtered copies),
// do NOT use it for pre-endorsement authorization checks — use Inputs or Request().AuditRecord instead.
func (t *Transaction) InputsAndOutputs(ctx context.Context) (*token.InputStream, *token.OutputStream, token.ActionMetadata, error) {
	return t.TokenRequest.InputsAndOutputs(ctx)
}

// IsValid checks that the transaction is well-formed.
// This means checking that the embedded TokenRequest is valid.
func (t *Transaction) IsValid(ctx context.Context) error {
	if t.TokenRequest == nil {
		return errors.New("invalid transaction: nil token request")
	}

	return t.TokenRequest.IsValid(ctx)
}

// MarshallToAudit returns the marshalled version of this transaction for audit purposes.
func (t *Transaction) MarshallToAudit() ([]byte, error) {
	return t.TokenRequest.MarshalToAudit()
}

// Selector returns the default token selector for this transaction
func (t *Transaction) Selector() (token.Selector, error) {
	sm, err := t.TokenService().SelectorManager()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to get selector manager")
	}

	return sm.NewSelector(t.ID())
}

// CloseSelector closes the token selector for this transaction.
func (t *Transaction) CloseSelector() error {
	sm, err := t.TokenService().SelectorManager()
	if err != nil {
		return errors.WithMessagef(err, "failed to get selector manager")
	}

	return sm.Close(t.ID())
}

// Release releases all the resources held by this transaction.
// In particular, all the tokens locked by this transaction are unlocked.
func (t *Transaction) Release() {
	logger.Debugf("releasing resources for tx [%s]", t.ID())
	sm, err := t.TokenService().SelectorManager()
	if err != nil {
		logger.Warnf("failed to get token selector [%s]", err)
	} else {
		// we need to unlock even if the context that created this transaction has been canceled
		if err := sm.Unlock(context.Background(), t.ID()); err != nil {
			logger.Warnf("failed releasing tokens locked by [%s], [%s]", t.ID(), err)
		}
	}
}

// TokenService returns the token management service associated to this transaction.
func (t *Transaction) TokenService() TokenManagementServiceWithExtensions {
	return t.TMS
}

// ApplicationMetadata returns the application metadata value for the given key.
func (t *Transaction) ApplicationMetadata(k string) []byte {
	return t.TokenRequest.ApplicationMetadata(k)
}

// SetApplicationMetadata sets the application metadata key-value pair.
func (t *Transaction) SetApplicationMetadata(k string, v []byte) {
	t.TokenRequest.SetApplicationMetadata(k, v)
}

// TMSID returns the TMSID of this transaction.
func (t *Transaction) TMSID() token.TMSID {
	return t.tmsID
}

// appendPayload merges the given payload into this transaction. The incoming token
// request must be a superset-extension of the current one (i.e. its actions start with
// exactly the actions already present in this transaction, in the same order) since that
// is what the collect-actions protocol produces; violating this invariant is treated as
// an error rather than silently accepted. Transient entries from the payload are merged in;
// a key already set on this transaction with a different value is treated as an error
// rather than silently resolved.
func (t *Transaction) appendPayload(payload *Payload) error {
	if err := t.mergeTokenRequest(payload.TokenRequest); err != nil {
		return errors.Wrap(err, "failed merging token request")
	}
	if err := t.mergeTransient(payload.Transient); err != nil {
		return errors.Wrap(err, "failed merging transient")
	}

	return nil
}

// mergeTokenRequest adopts the incoming token request, provided its protocol version,
// signatures, and existing action metadata match and its actions are a superset-extension
// of the current one.
func (t *Transaction) mergeTokenRequest(incoming *token.Request) error {
	if incoming == nil {
		return nil
	}
	if t.TokenRequest == nil || t.TokenRequest.Actions == nil {
		return errors.New("existing token request or its actions are nil")
	}
	if incoming.Actions == nil {
		return errors.New("incoming token request has nil actions")
	}
	existingVersion := effectiveProtocolVersion(t.TokenRequest.Actions.Version)
	incomingVersion := effectiveProtocolVersion(incoming.Actions.Version)
	if existingVersion != driver.ProtocolV1 && existingVersion != driver.ProtocolV2 {
		return errors.Errorf("existing token request has unsupported protocol version [%d]", existingVersion)
	}
	if existingVersion != incomingVersion {
		return errors.Errorf("incoming token request has protocol version [%d], expected [%d]", incomingVersion, existingVersion)
	}
	if len(incoming.Actions.Signatures) != len(t.TokenRequest.Actions.Signatures) {
		return errors.Errorf("incoming token request has unexpected signatures count [%d], expected [%d]", len(incoming.Actions.Signatures), len(t.TokenRequest.Actions.Signatures))
	}
	for i, sig := range t.TokenRequest.Actions.Signatures {
		if !equalRequestSignature(sig, incoming.Actions.Signatures[i]) {
			return errors.Errorf("incoming token request modifies signature at index [%d]", i)
		}
	}

	existingActions := t.TokenRequest.Actions.Actions
	if len(existingActions) == 0 {
		if err := checkActionsMetadataUnchanged(t.TokenRequest.Metadata, incoming.Metadata, 0, len(incoming.Actions.Actions)); err != nil {
			return err
		}
		t.TokenRequest = incoming

		return nil
	}

	incomingActions := incoming.Actions.Actions
	if len(incomingActions) < len(existingActions) {
		return errors.Errorf("incoming token request has fewer actions [%d] than the existing one [%d]", len(incomingActions), len(existingActions))
	}
	for i, action := range existingActions {
		other := incomingActions[i]
		if action.Type != other.Type || !bytes.Equal(action.Raw, other.Raw) {
			return errors.Errorf("incoming token request diverges from the existing one at action [%d]", i)
		}
	}

	if err := checkActionsMetadataUnchanged(t.TokenRequest.Metadata, incoming.Metadata, len(existingActions), len(incomingActions)); err != nil {
		return err
	}

	t.TokenRequest = incoming

	return nil
}

// effectiveProtocolVersion resolves a TokenRequest.Version, mapping 0 to ProtocolV2.
func effectiveProtocolVersion(version uint32) uint32 {
	if version == 0 {
		return driver.ProtocolV2
	}

	return version
}

// equalRequestSignature reports whether two RequestSignature entries are identical.
func equalRequestSignature(a, b *driver.RequestSignature) bool {
	if a == nil || b == nil {
		return a == b
	}
	if (a.Action == nil) != (b.Action == nil) || (a.Auditor == nil) != (b.Auditor == nil) {
		return false
	}
	if a.Action != nil && (a.Action.ActionID != b.Action.ActionID || !bytes.Equal(a.Action.Signature, b.Action.Signature)) {
		return false
	}
	if a.Auditor != nil && (!a.Auditor.Identity.Equal(b.Auditor.Identity) || !bytes.Equal(a.Auditor.Signature, b.Auditor.Signature)) {
		return false
	}

	return true
}

// checkActionsMetadataUnchanged returns an error if the metadata of any of the first n actions
// differs between existing and incoming, if incoming metadata reorders existing entries, or if
// incoming metadata refers to a non-existent action. A counterparty may only append metadata for its own actions.
func checkActionsMetadataUnchanged(existing, incoming *driver.TokenRequestMetadata, n, total int) error {
	if incoming != nil {
		for _, e := range incoming.Actions {
			if e != nil && int(e.ActionID) >= total {
				return errors.Errorf("incoming metadata refers to action [%d] out of range [0:%d]", e.ActionID, total)
			}
		}
	}
	entries := func(m *driver.TokenRequestMetadata) (map[uint32]*driver.ActionMetadataEntry, error) {
		res := map[uint32]*driver.ActionMetadataEntry{}
		seen := map[uint32]struct{}{}
		if m == nil {
			return res, nil
		}
		for _, e := range m.Actions {
			if e == nil {
				return nil, errors.New("nil action metadata entry")
			}
			if _, dup := seen[e.ActionID]; dup {
				return nil, errors.Errorf("duplicate metadata for action [%d]", e.ActionID)
			}
			if int(e.ActionID) < n {
				res[e.ActionID] = e
			}
			seen[e.ActionID] = struct{}{}
		}

		return res, nil
	}
	exs, err := entries(existing)
	if err != nil {
		return err
	}
	ins, err := entries(incoming)
	if err != nil {
		return err
	}
	if len(exs) != len(ins) {
		return errors.New("incoming token request adds or drops metadata of existing actions")
	}
	// Preserve prefix order for existing metadata entries so slice-based binding (BindActionsFrom)
	// cannot be tricked into re-binding an earlier party's action to a later counterparty.
	if existing != nil && len(existing.Actions) > 0 {
		if incoming == nil || len(incoming.Actions) < len(existing.Actions) {
			return errors.New("incoming token request drops existing action metadata entries")
		}
		for i, ex := range existing.Actions {
			if incoming.Actions[i].ActionID != ex.ActionID {
				return errors.Errorf("incoming token request reorders metadata at index [%d]: got action [%d], expected [%d]", i, incoming.Actions[i].ActionID, ex.ActionID)
			}
		}
	}
	if existing != nil {
		for k, v := range existing.Application {
			var got []byte
			var ok bool
			if incoming != nil {
				got, ok = incoming.Application[k]
			}
			if !ok || !bytes.Equal(v, got) {
				return errors.Errorf("incoming token request changes application metadata [%s]", k)
			}
		}
	}
	for id, ex := range exs {
		in, ok := ins[id]
		if !ok {
			return errors.Errorf("incoming token request drops the metadata of action [%d]", id)
		}
		exRaw, err := marshalActionMetadata(ex)
		if err != nil {
			return errors.Wrapf(err, "failed marshalling existing metadata of action [%d]", id)
		}
		inRaw, err := marshalActionMetadata(in)
		if err != nil {
			return errors.Wrapf(err, "failed marshalling incoming metadata of action [%d]", id)
		}
		if !bytes.Equal(exRaw, inRaw) {
			return errors.Errorf("incoming token request changes the metadata of action [%d]", id)
		}
	}

	return nil
}

// marshalActionMetadata returns a type-tagged deterministic encoding of the entry.
func marshalActionMetadata(e *driver.ActionMetadataEntry) ([]byte, error) {
	var tag byte
	var msg proto.Message
	var err error
	switch {
	case e.IssueMetadata != nil && e.TransferMetadata != nil:
		return nil, errors.Errorf("action metadata entry [%d] sets both issue and transfer metadata", e.ActionID)
	case e.IssueMetadata != nil:
		tag = 'I'
		msg, err = e.IssueMetadata.ToProtos()
	case e.TransferMetadata != nil:
		tag = 'T'
		msg, err = e.TransferMetadata.ToProtos()
	default:
		return []byte{0}, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	if err != nil {
		return nil, err
	}

	return append([]byte{tag}, raw...), nil
}

// mergeTransient copies entries from incoming into this transaction's transient map.
// If a key is already present with a different value, it returns an error rather than
// silently picking one side.
func (t *Transaction) mergeTransient(incoming network.TransientMap) error {
	if t.Transient == nil {
		t.Transient = network.TransientMap{}
	}
	for k, v := range incoming {
		if existing, ok := t.Transient[k]; ok {
			if !bytes.Equal(existing, v) {
				return errors.Errorf("incoming transient value for key [%s] diverges from the existing one", k)
			}

			continue
		}
		t.Transient[k] = v
	}

	return nil
}
