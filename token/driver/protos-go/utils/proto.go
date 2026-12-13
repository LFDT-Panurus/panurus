/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package utils

import (
	driver "github.com/LFDT-Panurus/panurus/token/driver/protos-go/v1"
	"github.com/LFDT-Panurus/panurus/token/token"
)

func ToTokenID(id *token.ID) (*driver.TokenID, error) {
	if id == nil {
		return nil, nil
	}

	return &driver.TokenID{
		TxId:  id.TxId,
		Index: id.Index,
	}, nil
}
