/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package wrapper

import (
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/auditor"
	"github.com/LFDT-Panurus/panurus/token"
	auditor2 "github.com/LFDT-Panurus/panurus/token/services/auditor"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// AuditServiceProvider adapts the token management, auditor, and audit store
// managers to the dep/auditor.ServiceProvider interface.
type AuditServiceProvider struct {
	tmsProvider              *token.ManagementServiceProvider
	auditorServiceManager    *auditor2.ServiceManager
	auditStoreServiceManager auditdb.StoreServiceManager
}

// NewAuditServiceProvider returns a new AuditServiceProvider.
func NewAuditServiceProvider(
	tmsProvider *token.ManagementServiceProvider,
	auditorServiceManager *auditor2.ServiceManager,
	auditStoreServiceManager auditdb.StoreServiceManager,
) *AuditServiceProvider {
	return &AuditServiceProvider{
		tmsProvider:              tmsProvider,
		auditorServiceManager:    auditorServiceManager,
		auditStoreServiceManager: auditStoreServiceManager,
	}
}

// AuditorService resolves the normalized TMS ID and returns its auditor
// service and audit store service.
func (t *AuditServiceProvider) AuditorService(tmsID token.TMSID) (auditor.Service, auditor.StoreService, error) {
	if t == nil || t.tmsProvider == nil || t.auditorServiceManager == nil || t.auditStoreServiceManager == nil {
		return nil, nil, errors.New("audit service provider dependencies cannot be nil")
	}
	tms, err := t.tmsProvider.GetManagementService(token.WithTMSID(tmsID))
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to get tms for [%s]", tmsID)
	}
	if tms == nil {
		return nil, nil, errors.Errorf("nil tms for [%s]", tmsID)
	}
	tmsID = tms.ID()
	service, err := t.auditorServiceManager.Auditor(tmsID)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "no auditor found for TMSID: %s", tmsID)
	}
	if service == nil {
		return nil, nil, errors.Errorf("nil auditor service for TMSID: %s", tmsID)
	}
	storeService, err := t.auditStoreServiceManager.StoreServiceByTMSId(tmsID)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to get auditor DB for TMSID: %s", tmsID)
	}
	if storeService == nil {
		return nil, nil, errors.Errorf("nil auditor DB for TMSID: %s", tmsID)
	}

	return service, storeService, nil
}
