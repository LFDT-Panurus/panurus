/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package endorsertx reads committed endorser transactions the way Fabric's committer does.
package endorsertx

import (
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/protobuf/proto"
)

// Results returns the rwset results of an endorser transaction. It reads only what
// Fabric's committer reads to validate and commit one: the single action, its proposal response
// payload and its chaincode action (Fabric core/common/validation/msgvalidation.go
// validateEndorserTransaction, protoutil.GetActionFromEnvelopeMsg). The invocation spec is not
// read: Fabric does not check it, so a VALID transaction need not carry a chaincode id or
// arguments there.
func Results(payl *common.Payload) ([]byte, error) {
	if payl == nil {
		return nil, errors.New("payload is nil")
	}
	tx := &peer.Transaction{}
	if err := proto.Unmarshal(payl.Data, tx); err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the transaction")
	}
	if len(tx.Actions) != 1 {
		return nil, errors.Errorf("expected one transaction action, got [%d]", len(tx.Actions))
	}
	if tx.Actions[0] == nil {
		return nil, errors.New("transaction action is nil")
	}
	ccPayload := &peer.ChaincodeActionPayload{}
	if err := proto.Unmarshal(tx.Actions[0].Payload, ccPayload); err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the chaincode action payload")
	}
	if ccPayload.Action == nil {
		return nil, errors.New("chaincode action payload has no action")
	}
	prp := &peer.ProposalResponsePayload{}
	if err := proto.Unmarshal(ccPayload.Action.ProposalResponsePayload, prp); err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the proposal response payload")
	}
	if prp.Extension == nil {
		return nil, errors.New("proposal response payload has no extension")
	}
	action := &peer.ChaincodeAction{}
	if err := proto.Unmarshal(prp.Extension, action); err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the chaincode action")
	}

	return action.Results, nil
}
