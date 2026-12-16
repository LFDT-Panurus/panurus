/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"context"

	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	events "github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
)

type setupTokenStore struct {
	dbdriver.TokenStore
	storeCalls int
	stored     []byte
}

func (s *setupTokenStore) StorePublicParams(_ context.Context, value []byte) error {
	s.storeCalls++
	s.stored = append([]byte(nil), value...)

	return nil
}

type setupPublisher struct{}

func (*setupPublisher) Publish(context.Context, events.Event) {}
