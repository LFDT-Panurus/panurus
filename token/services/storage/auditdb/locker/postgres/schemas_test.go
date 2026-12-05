/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres_test

import (
	"path/filepath"
	"testing"

	lockerpostgres "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/postgres"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate/migratetest"
)

// TestSteps checks the steps of the lease table against the golden file: a released step must not
// change. Run it with FSC_UPDATE_STEPS=1 to record the steps that a change adds.
func TestSteps(t *testing.T) {
	for _, s := range lockerpostgres.Schemas() {
		migratetest.CheckSteps(t, filepath.Join("testdata", "steps", "postgres-auditor-eid-leases.steps"), s.Steps)
	}
}
