/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"bytes"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	token2 "github.com/LFDT-Panurus/panurus/token/token"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/endpoint"
)

type UpgradeTokensAgreement struct {
	Challenge []byte
	TMSID     token.TMSID
}

type UpgradeTokensRequest struct {
	TMSID token.TMSID // The TMSID this request refers to

	ID     token.TokensUpgradeChallenge // The unique ID of this request, it used as challenge of the upgrade protocol
	Tokens []token2.LedgerToken         // The tokens to be upgraded
	Proof  token.TokensUpgradeProof     // The proof

	RecipientData RecipientData // The info about the recipient of the new issues tokens
	NotAnonymous  bool          // Should be the transaction anonymous

	// Signature is the key-ownership attestation over the issuer's challenge (ID),
	// built via buildAttestationMessage. The issuer binds RecipientData.Identity
	// to the caller only after it verifies it.
	Signature []byte
}

// UpgradeTokensInitiatorView is the initiator view to request an issuer the upgrade of tokens.
// The view prepares an instance of UpgradeTokensRequest and send it to the issuer.
type UpgradeTokensInitiatorView struct {
	Issuer       view.Identity
	TokenType    token2.Type
	Amount       uint64
	TMSID        token.TMSID
	Wallet       string
	NotAnonymous bool

	RecipientData *RecipientData
	Tokens        []token2.LedgerToken
	// Signers holds the signers of externally held wallets, by wallet id.
	// It is required when RecipientData is set.
	Signers map[string]ExternalWalletSigner
}

// NewRequestTokensUpgradeView creates an UpgradeTokensInitiatorView for upgrading tokens via issuer.
func NewRequestTokensUpgradeView(issuer view.Identity, wallet string, tokens []token2.LedgerToken, notAnonymous bool) *UpgradeTokensInitiatorView {
	return &UpgradeTokensInitiatorView{Issuer: issuer, Wallet: wallet, Tokens: tokens, NotAnonymous: notAnonymous}
}

// RequestTokensUpgrade runs UpgradeTokensInitiatorView with the passed arguments.
// The view will generate a recipient identity and pass it to the issuer.
func RequestTokensUpgrade(context view.Context, issuer view.Identity, wallet string, tokens []token2.LedgerToken, notAnonymous bool, opts ...token.ServiceOption) (view.Identity, view.Session, error) {
	return RequestTokensUpgradeForRecipient(context, issuer, wallet, tokens, notAnonymous, nil, opts...)
}

// RequestTokensUpgradeForRecipient runs UpgradeTokensInitiatorView with the passed arguments.
// The view will send the passed recipient data to the issuer.
func RequestTokensUpgradeForRecipient(
	context view.Context,
	issuer view.Identity,
	wallet string,
	tokens []token2.LedgerToken,
	notAnonymous bool,
	recipientData *RecipientData,
	opts ...token.ServiceOption) (view.Identity,
	view.Session,
	error,
) {
	options, err := CompileServiceOptions(opts...)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to compile options")
	}
	endorsementOpts, err := CompileCollectEndorsementsOpts(opts...)
	if err != nil {
		return nil, nil, errors.WithMessagef(err, "failed to compile collect endorsement options")
	}
	v := NewRequestTokensUpgradeView(
		issuer,
		wallet,
		tokens,
		notAnonymous,
	).WithTMSID(options.TMSID()).WithRecipientData(recipientData)
	v.Signers = endorsementOpts.ExternalWalletSigners
	resultBoxed, err := context.RunView(v)
	if err != nil {
		return nil, nil, err
	}
	result, ok := resultBoxed.([]any)
	if !ok || len(result) != 2 {
		return nil, nil, errors.Errorf("unexpected upgrade result [%T]", resultBoxed)
	}
	ir, ok := result[0].(*UpgradeTokensRequest)
	if !ok {
		return nil, nil, errors.Errorf("unexpected upgrade request type [%T]", result[0])
	}
	sess, ok := result[1].(view.Session)
	if !ok {
		return nil, nil, errors.Errorf("unexpected session type [%T]", result[1])
	}

	return view.Identity(ir.RecipientData.Identity), sess, nil
}

// Call executes the upgrade initiator handshake with the issuer.
func (r *UpgradeTokensInitiatorView) Call(context view.Context) (any, error) {
	logger.DebugfContext(context.Context(), "Request token upgrade using wallet [%s]", r.Wallet)

	// fail before any proof or session work when caller-supplied recipient data cannot be attested
	if r.RecipientData != nil {
		if signer, ok := r.Signers[r.Wallet]; !ok || signer == nil {
			return nil, errors.Errorf("no signer for wallet [%s]", r.Wallet)
		}
	}

	s, err := jsession.NewTypedSessionForCaller(context, context.Initiator(), r.Issuer)
	if err != nil {
		logger.Errorf("failed to get session to [%s]: [%s]", r.Issuer, err)

		return nil, errors.Wrapf(err, "failed to get session to [%s]", r.Issuer)
	}

	// first agreement
	agreement := &UpgradeTokensAgreement{TMSID: r.TMSID}
	logger.DebugfContext(context.Context(), "Send upgrade agreement")
	err = s.SendTyped(context.Context(), agreement, TypeUpgradeAgreement)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to send upgrade agreement")
	}

	if err := s.ReceiveTypedWithTimeout(TypeUpgradeAgreement, agreement, 1*time.Minute); err != nil {
		return nil, errors.Wrapf(err, "failed to receive upgrade agreement")
	}
	if len(agreement.Challenge) == 0 {
		return nil, errors.New("upgrade agreement missing challenge")
	}

	// prepare request
	logger.DebugfContext(context.Context(), "Send upgrade request")

	// - recipient identity
	tmsID, recipientData, err := r.getRecipientData(context)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get recipient identity")
	}
	// - proof
	tms, err := token.GetManagementService(context, token.WithTMSID(*tmsID))
	if err != nil {
		return nil, errors.Wrapf(err, "tms not found for [%s]", tmsID)
	}
	proof, err := tms.TokensService().GenUpgradeProof(context.Context(), agreement.Challenge, r.Tokens)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to generate proof")
	}

	// - key-ownership attestation over the issuer's challenge
	sig, err := r.attest(context, s, *tmsID, recipientData, agreement.Challenge)
	if err != nil {
		return nil, err
	}

	wr := &UpgradeTokensRequest{
		ID:            agreement.Challenge,
		TMSID:         *tmsID,
		RecipientData: *recipientData,
		Tokens:        r.Tokens,
		Proof:         proof,
		NotAnonymous:  r.NotAnonymous,
		Signature:     sig,
	}
	err = s.SendTyped(context.Context(), wr, TypeUpgradeRequest)
	if err != nil {
		logger.Errorf("failed to send upgrade request: [%s]", err)

		return nil, errors.Wrapf(err, "failed to send upgrade request")
	}

	return []any{wr, s.Session()}, nil
}

// attest signs the key-ownership attestation for the recipient identity.
// Caller-supplied recipient data is signed by the external wallet signer, otherwise by the wallet.
func (r *UpgradeTokensInitiatorView) attest(context view.Context, s interface{ Info() view.SessionInfo }, tmsID token.TMSID, recipientData *RecipientData, challenge []byte) ([]byte, error) {
	issuerNode, err := peerNode(context, s, r.Issuer)
	if err != nil {
		return nil, err
	}
	scope := attestationScope{Tag: tagUpgrade, SignerNode: context.Me(), VerifierNode: issuerNode}
	message, err := buildAttestationMessage(scope, tmsID, nil, recipientData.Identity, false, "", challenge, s.Info().ID, context.ID())
	if err != nil {
		return nil, errors.Wrapf(err, "failed to build attestation message")
	}
	if r.RecipientData != nil {
		signer, ok := r.Signers[r.Wallet]
		if !ok || signer == nil {
			return nil, errors.Errorf("no signer for wallet [%s]", r.Wallet)
		}

		return signer.Sign(view.Identity(recipientData.Identity), message)
	}
	w := GetWallet(context, r.Wallet, token.WithTMSID(tmsID))
	if w == nil {
		return nil, errors.Errorf("wallet [%s:%s] not found", r.Wallet, tmsID)
	}

	return signRecipientAttestation(context.Context(), w, message, recipientData.Identity, true)
}

// WithWallet sets the wallet to use to retrieve a recipient identity if it has not been passed already
func (r *UpgradeTokensInitiatorView) WithWallet(wallet string) *UpgradeTokensInitiatorView {
	r.Wallet = wallet

	return r
}

// WithTMSID sets the TMS ID to be used
func (r *UpgradeTokensInitiatorView) WithTMSID(id token.TMSID) *UpgradeTokensInitiatorView {
	r.TMSID = id

	return r
}

// WithRecipientData sets the recipient data to use
func (r *UpgradeTokensInitiatorView) WithRecipientData(data *RecipientData) *UpgradeTokensInitiatorView {
	r.RecipientData = data

	return r
}

func (r *UpgradeTokensInitiatorView) getRecipientData(context view.Context) (*token.TMSID, *RecipientData, error) {
	if r.RecipientData != nil {
		if w := GetWallet(context, r.Wallet, token.WithTMSID(r.TMSID)); w != nil {
			if err := w.RegisterRecipient(context.Context(), r.RecipientData); err != nil {
				return nil, nil, errors.Wrapf(err, "failed to register recipient data")
			}

			return new(w.TMS().ID()), r.RecipientData, nil
		}
		tms, err := token.GetManagementService(context, token.WithTMSID(r.TMSID))
		if err != nil {
			return nil, nil, errors.Wrap(err, "failed to get token management service")
		}

		return new(tms.ID()), r.RecipientData, nil
	}

	w := GetWallet(
		context,
		r.Wallet,
		token.WithTMSID(r.TMSID),
	)
	if w == nil {
		logger.Errorf("failed to get wallet [%s]", r.Wallet)

		return nil, nil, errors.Errorf("wallet [%s:%s] not found", r.Wallet, r.TMSID)
	}
	recipientData, err := w.GetRecipientData(context.Context())
	if err != nil {
		logger.Errorf("failed to get recipient data: [%s]", err)

		return nil, nil, errors.Wrapf(err, "failed to get recipient data")
	}

	return new(w.TMS().ID()), recipientData, nil
}

// UpgradeTokensResponderView this is the view used by the issuer to receive a upgrade request
type UpgradeTokensResponderView struct{}

// NewReceiveUpgradeRequestView creates a responder view to receive token upgrade requests.
func NewReceiveUpgradeRequestView() *UpgradeTokensResponderView {
	return &UpgradeTokensResponderView{}
}

// ReceiveTokensUpgradeRequest runs UpgradeTokensResponderView and returns the verified upgrade request.
func ReceiveTokensUpgradeRequest(context view.Context) (*UpgradeTokensRequest, error) {
	requestBoxed, err := context.RunView(NewReceiveUpgradeRequestView())
	if err != nil {
		return nil, err
	}
	ir, ok := requestBoxed.(*UpgradeTokensRequest)
	if !ok {
		return nil, errors.Errorf("unexpected upgrade request type [%T]", requestBoxed)
	}

	return ir, nil
}

// Call executes the upgrade responder handshake on the issuer node.
func (r *UpgradeTokensResponderView) Call(context view.Context) (any, error) {
	s := jsession.NewTypedSessionFromContext(context)
	agreement := &UpgradeTokensAgreement{}
	if err := s.ReceiveTypedWithTimeout(TypeUpgradeAgreement, agreement, 1*time.Minute); err != nil {
		return nil, errors.Wrapf(err, "failed to receive upgrade agreement")
	}
	logger.DebugfContext(context.Context(), "Received upgrade agreement")
	// sample agreement ID
	tms, err := token.GetManagementService(context, token.WithTMSID(agreement.TMSID))
	if err != nil {
		return nil, errors.Wrapf(err, "tms not found for [%s]", agreement.TMSID)
	}
	challenge, err := tms.TokensService().NewUpgradeChallenge()
	if err != nil {
		return nil, errors.Wrapf(err, "failed to generate upgrade challenge")
	}
	agreement.Challenge = challenge
	agreement.TMSID = tms.ID()

	// send the agreement back
	if err := s.SendTyped(context.Context(), agreement, TypeUpgradeAgreement); err != nil {
		return nil, errors.Wrapf(err, "failed to send upgrade agreement")
	}
	// receive the response
	request := &UpgradeTokensRequest{}
	if err := s.ReceiveTypedWithTimeout(TypeUpgradeRequest, request, 1*time.Minute); err != nil {
		return nil, errors.Wrapf(err, "failed to receive upgrade request")
	}

	// check the ID is the same
	if !bytes.Equal(agreement.Challenge, request.ID) {
		return nil, errors.Errorf("agreement ID mismatch [%v] != [%v]", agreement.Challenge, request.ID)
	}
	// check the TMS is the same
	if !agreement.TMSID.Equal(request.TMSID) {
		return nil, errors.Errorf("agreement TMSID mismatch [%v] != [%v]", agreement.TMSID, request.TMSID)
	}

	// verify the key-ownership attestation over the challenge this node sampled
	caller := s.Info().Caller
	scope := attestationScope{Tag: tagUpgrade, SignerNode: caller, VerifierNode: context.Me()}
	message, err := buildAttestationMessage(scope, request.TMSID, nil, request.RecipientData.Identity, false, "", agreement.Challenge, s.Info().ID, context.ID())
	if err != nil {
		return nil, errors.Wrapf(err, "failed to build attestation message")
	}
	if err := verifyRecipientAttestation(context.Context(), tms, message, &request.RecipientData, request.Signature, false); err != nil {
		return nil, err
	}

	// register recipient data
	if err := tms.WalletManager().RegisterRecipientIdentity(context.Context(), &request.RecipientData); err != nil {
		return nil, errors.Wrapf(err, "failed to register recipient identity")
	}

	// Update the Endpoint Resolver. The attestation proved the caller's node holds the key.
	logger.DebugfContext(context.Context(), "update endpoint resolver for [%s], bind to [%s]", request.RecipientData.Identity, caller)
	es, err := endpoint.GetService(context)
	if err != nil {
		return nil, errors.Wrap(err, "failed getting endpoint service")
	}
	if err := es.BindProven(context.Context(), caller, view.Identity(request.RecipientData.Identity)); err != nil {
		logger.DebugfContext(context.Context(), "failed binding [%s] to [%s]", request.RecipientData.Identity, caller)

		return nil, errors.Wrapf(err, "failed binding [%s] to [%s]", request.RecipientData.Identity, caller)
	}

	return request, nil
}
