/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/ttx"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// TokenManagementService adapts *token.ManagementService to
// dep.TokenManagementServiceWithExtensions.
type TokenManagementService struct {
	*token.ManagementService
}

// SetTokenManagementService binds the underlying *token.ManagementService to req.
func (t *TokenManagementService) SetTokenManagementService(req *token.Request) error {
	if req == nil {
		return errors.Wrap(ttx.ErrInvalidInput, "request cannot be nil")
	}
	if t == nil || t.ManagementService == nil {
		return errors.New("token management service cannot be nil")
	}
	req.SetTokenService(t.ManagementService)

	return nil
}

// TokenManagementServiceProvider adapts *token.ManagementServiceProvider to
// dep.TokenManagementServiceProvider.
type TokenManagementServiceProvider struct {
	tmsProvider *token.ManagementServiceProvider
}

// NewTokenManagementServiceProvider returns a new TokenManagementServiceProvider.
func NewTokenManagementServiceProvider(tmsProvider *token.ManagementServiceProvider) *TokenManagementServiceProvider {
	return &TokenManagementServiceProvider{tmsProvider: tmsProvider}
}

// TokenManagementService resolves and wraps the ManagementService matching opts.
func (t *TokenManagementServiceProvider) TokenManagementService(opts ...token.ServiceOption) (dep.TokenManagementServiceWithExtensions, error) {
	if t == nil || t.tmsProvider == nil {
		return nil, errors.New("token management service provider cannot be nil")
	}
	tms, err := t.tmsProvider.GetManagementService(opts...)
	if err != nil {
		return nil, err
	}
	if tms == nil {
		return nil, errors.New("nil token management service")
	}

	return &TokenManagementService{ManagementService: tms}, nil
}
