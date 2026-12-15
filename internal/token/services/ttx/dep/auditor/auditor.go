/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package auditor

import (
	"context"
	"reflect"

	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/db"
	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/auditor"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

var (
	serviceProviderType = reflect.TypeFor[*ServiceProvider]()
)

// Service models the auditor service
type Service interface {
	Validate(ctx context.Context, request *token.Request) error
	Audit(ctx context.Context, tx auditor.Transaction) (*token.InputStream, *token.OutputStream, error)
	Release(ctx context.Context, tx auditor.Transaction)
	GetTokenRequest(ctx context.Context, id string) ([]byte, error)
	Check(ctx context.Context) ([]string, error)
}

// StoreService models the audit storage service
type StoreService interface {
	Transactions(ctx context.Context, params db.QueryTransactionsParams, pagination db.Pagination) (*db.PageTransactionsIterator, error)
	NewPaymentsFilter() *auditdb.PaymentsFilter
	NewHoldingsFilter() *auditdb.HoldingsFilter
	SetStatus(ctx context.Context, id string, status driver.TxStatus, message string) error
}

// ServiceProvider provides instances of Service and StoreService.
type ServiceProvider interface {
	// AuditorService returns the auditor service and store service for the given tms id.
	AuditorService(tmsID token.TMSID) (Service, StoreService, error)
}

// GetServiceProvider retrieves the ServiceProvider from the given token.ServiceProvider.
func GetServiceProvider(sp token.ServiceProvider) (ServiceProvider, error) {
	if sp == nil {
		return nil, errors.New("service provider cannot be nil")
	}
	s, err := sp.GetService(serviceProviderType)
	if err != nil {
		return nil, err
	}
	provider, ok := s.(ServiceProvider)
	if !ok {
		return nil, errors.Errorf("unexpected service type [%T] for auditor service provider", s)
	}

	return provider, nil
}
