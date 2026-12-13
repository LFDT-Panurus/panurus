/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package audit

// The aliases below expose unexported identifiers to the package's external tests.

// AuditContext exposes auditContext.
type AuditContext = auditContext

// TransferAuditValidate exposes transferAuditValidate.
var TransferAuditValidate = transferAuditValidate
