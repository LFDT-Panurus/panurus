/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package endorsertx reads committed endorser transactions the way Fabric's committer does.
package endorsertx

import (
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/fabric/core/protoutil"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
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
	tx, err := protoutil.UnmarshalTransaction(payl.Data)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the transaction")
	}
	if len(tx.Actions) != 1 {
		return nil, errors.Errorf("expected one transaction action, got [%d]", len(tx.Actions))
	}
	if tx.Actions[0] == nil {
		return nil, errors.New("transaction action is nil")
	}
	ccPayload, err := protoutil.UnmarshalChaincodeActionPayload(tx.Actions[0].Payload)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the chaincode action payload")
	}
	if ccPayload.Action == nil {
		return nil, errors.New("chaincode action payload has no action")
	}
	prp, err := protoutil.UnmarshalProposalResponsePayload(ccPayload.Action.ProposalResponsePayload)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the proposal response payload")
	}
	if prp.Extension == nil {
		return nil, errors.New("proposal response payload has no extension")
	}
	action, err := protoutil.UnmarshalChaincodeAction(prp.Extension)
	if err != nil {
		return nil, errors.Wrapf(err, "failed unmarshalling the chaincode action")
	}

	return action.Results, nil
}
