/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric

import (
	"context"

	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/events"
)

type setupTokenStore struct {
	dbdriver.TokenStore
	storeCalls int
}

func (s *setupTokenStore) StorePublicParams(context.Context, []byte) error {
	s.storeCalls++

	return nil
}

type setupPublisher struct{}

func (*setupPublisher) Publish(events.Event) {}
