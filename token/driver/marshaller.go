/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	protosv1 "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	"github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1/request"
	"github.com/LFDT-Panurus/panurus/token/token"
)

// toTokenID converts *driver.TokenID to *token.ID
func toTokenID(id *protosv1.TokenID) *token.ID {
	if id == nil {
		return nil
	}

	return &token.ID{
		TxId:  id.TxId,
		Index: id.Index,
	}
}

// toIdentity converts *driver.Identity to Identity
func toIdentity(id *protosv1.Identity) Identity {
	if id == nil {
		return nil
	}

	return id.Raw
}

// toProtoAuditableIdentitySliceFromAuditable converts []AuditableIdentity to []*request.AuditableIdentity
func toProtoAuditableIdentitySliceFromAuditable(identities []AuditableIdentity) ([]*request.AuditableIdentity, error) {
	res := make([]*request.AuditableIdentity, len(identities))
	for i, id := range identities {
		proto, err := id.ToProtos()
		if err != nil {
			return nil, err
		}
		res[i] = proto
	}

	return res, nil
}

// fromProtoAuditableIdentitySliceToAuditable converts []*request.AuditableIdentity to []AuditableIdentity
func fromProtoAuditableIdentitySliceToAuditable(identities []*request.AuditableIdentity) ([]AuditableIdentity, error) {
	res := make([]AuditableIdentity, len(identities))
	for i, id := range identities {
		if err := res[i].FromProtos(id); err != nil {
			return nil, err
		}
	}

	return res, nil
}
