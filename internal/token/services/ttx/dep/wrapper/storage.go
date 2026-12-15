/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// StorageProvider adapts *ttx.ServiceManager to ttx.StorageProvider.
type StorageProvider struct {
	sm *ttx.ServiceManager
}

// NewStorageProvider returns a new StorageProvider.
func NewStorageProvider(sm *ttx.ServiceManager) *StorageProvider {
	return &StorageProvider{sm: sm}
}

// GetStorage returns the ttx.Storage service for the given TMS ID.
func (s *StorageProvider) GetStorage(id token.TMSID) (ttx.Storage, error) {
	if s == nil || s.sm == nil {
		return nil, errors.New("service manager cannot be nil")
	}
	svc, err := s.sm.ServiceByTMSId(id)
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, errors.Errorf("nil storage service for tms [%s]", id)
	}

	return svc, nil
}

// CacheRequest caches the given token request for the specified TMS ID.
func (s *StorageProvider) CacheRequest(ctx context.Context, tmsID token.TMSID, request *token.Request) error {
	if s == nil || s.sm == nil {
		return errors.New("service manager cannot be nil")
	}

	return s.sm.CacheRequest(ctx, tmsID, request)
}
