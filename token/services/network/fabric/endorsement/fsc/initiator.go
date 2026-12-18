/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fsc

import (
	"encoding/json"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/network/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/services/endorser"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view"
)

// TransientApprovalMetadataKey is the transient map key used to carry optional application-level
// approval metadata from the initiator to the responder.
const TransientApprovalMetadataKey = "approval_metadata"

// RequestApprovalView is the initiator of the request approval protocol
type RequestApprovalView struct {
	TMSID      token.TMSID
	TxID       driver.TxID
	RequestRaw []byte
	// Nonce, if not nil it will be appended to the messages to sign.
	// This is to be used only for testing.
	Nonce []byte
	// Endorsers are the identities of the FSC node that play the role of endorser
	Endorsers []view.Identity
	// Metadata carries optional application-level key-value pairs forwarded to the approver via transient data.
	Metadata driver.TransientMap

	// EndorserService is the endorser service
	EndorserService EndorserService
	// TokenManagementSystemProvider
	TokenManagementSystemProvider TokenManagementSystemProvider
}

// NewRequestApprovalView returns a new instance of RequestApprovalView
func NewRequestApprovalView(
	TMSID token.TMSID,
	txID driver.TxID,
	requestRaw []byte,
	nonce []byte,
	endorsers []view.Identity,
	endorserService EndorserService,
	metadata driver.TransientMap,
) *RequestApprovalView {
	return &RequestApprovalView{
		TMSID:           TMSID,
		TxID:            txID,
		RequestRaw:      requestRaw,
		Nonce:           nonce,
		Endorsers:       endorsers,
		EndorserService: endorserService,
		Metadata:        metadata,
	}
}

// ApprovalTimeout bounds how long the initiator waits for endorsement collection.
const ApprovalTimeout = 2 * time.Minute

type networkTransactionService interface {
	NewTransactionForNetwork(ctx view.Context, network string, opts ...fabric.TransactionOption) (*endorser.Transaction, error)
}

// newTransactionForTMS creates the endorser transaction of txID on the network of tmsID. The
// creator must be the one txID was computed from, so an empty creator is an error. Without a
// network in tmsID, FSC's endorser.NewTransaction would substitute the default identity; with
// one, EndorserService.NewTransactionForNetwork would keep the creator empty. Either way the
// transaction would get an ID other than the one the caller tracks.
func newTransactionForTMS(ctx view.Context, es EndorserService, tmsID token.TMSID, txID driver.TxID) (*endorser.Transaction, error) {
	if len(txID.Creator) == 0 {
		return nil, errors.New("transaction creator is empty")
	}
	opts := []fabric.TransactionOption{
		fabric.WithChannel(tmsID.Channel),
		fabric.WithCreator(txID.Creator),
		fabric.WithNonce(txID.Nonce),
	}
	if nes, ok := es.(networkTransactionService); ok && len(tmsID.Network) != 0 {
		return nes.NewTransactionForNetwork(ctx, tmsID.Network, opts...)
	}

	return es.NewTransaction(ctx, opts...)
}

func (r *RequestApprovalView) Call(ctx view.Context) (any, error) {
	logger.DebugfContext(ctx.Context(), "request approval from tms id [%s]", r.TMSID)

	tx, err := newTransactionForTMS(ctx, r.EndorserService, r.TMSID, r.TxID)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to create endorser transaction")
	}

	tx.SetProposal(fdriver.ProposalSpec{Chaincode: r.TMSID.Namespace, Version: ChaincodeVersion, Function: InvokeFunction})
	if err := tx.EndorseProposal(ctx.Context()); err != nil {
		return nil, errors.WithMessagef(err, "failed to endorse proposal")
	}

	// transient fields
	if err := tx.SetTransientState(TransientTMSIDKey, r.TMSID); err != nil {
		return nil, errors.WithMessagef(err, "failed to set TMS ID transient")
	}
	if err := tx.SetTransient(TransientTokenRequestKey, r.RequestRaw); err != nil {
		return nil, errors.WithMessagef(err, "failed to set token request transient")
	}
	if len(r.Metadata) > 0 {
		metadataRaw, err := json.Marshal(r.Metadata)
		if err != nil {
			return nil, errors.WithMessagef(err, "failed to marshal approval metadata")
		}
		if err := tx.SetTransient(TransientApprovalMetadataKey, metadataRaw); err != nil {
			return nil, errors.WithMessagef(err, "failed to set approval metadata transient")
		}
	}

	logger.DebugfContext(ctx.Context(), "request endorsement on tx [%s] to [%v]...", tx.ID(), r.Endorsers)
	err = r.EndorserService.CollectEndorsements(ctx, tx, ApprovalTimeout, r.Endorsers...)
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to collect endorsements")
	}
	logger.DebugfContext(ctx.Context(), "request endorsement done")

	// Return envelope
	env, err := tx.Envelope()
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to retrieve envelope for endorsement")
	}
	logger.DebugfContext(ctx.Context(), "envelope ready")

	return env, nil
}
