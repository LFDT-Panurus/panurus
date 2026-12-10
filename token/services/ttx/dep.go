/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep"
	dauditor "github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/auditor"
)

// TokenManagementService is the token management service the ttx service works with.
type TokenManagementService = dep.TokenManagementService

// TokenManagementServiceWithExtensions is a TokenManagementService that can also bind a token request to itself.
type TokenManagementServiceWithExtensions = dep.TokenManagementServiceWithExtensions

// TokenManagementServiceProvider returns the TokenManagementServiceWithExtensions of a TMS.
type TokenManagementServiceProvider = dep.TokenManagementServiceProvider

// NetworkProvider returns the network service of a network and channel.
type NetworkProvider = dep.NetworkProvider

// AuditService is the auditor service an Auditor delegates to.
type AuditService = dauditor.Service

// AuditStoreService is the audit store an Auditor reads from.
type AuditStoreService = dauditor.StoreService
