/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
)

// Schemas returns the schema steps of the lease table, for the default table name. It builds the
// locker without a database, so `node version --json` can report it, and the tests check its
// steps against a golden file.
func Schemas() []migrate.Schema {
	return []migrate.Schema{
		migrate.NewSchema("panurus-auditor-eid-leases", migrate.Postgres, func() (migrate.Versioned, error) {
			return &Locker{table: "fsc_eid_leases"}, nil
		}),
	}
}
