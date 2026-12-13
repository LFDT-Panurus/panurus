/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	driver2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/pagination"
	common2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
)

type EndorserStore = common.EndorserStore

// newEndorserStore creates a new EndorserStore for SQLite
func newEndorserStore(dbs *common2.RWDB, tables common.TableNames) (*EndorserStore, error) {
	return common.NewEndorserStore(
		dbs.ReadDB,
		newBusyRetryWriteDB(dbs.WriteDB),
		tables,
		NewConditionInterpreter(),
		pagination.NewDefaultInterpreter(),
		common.QueryTimeout(dbs.QueryTimeout),
	)
}

var _ driver2.EndorserStore = (*EndorserStore)(nil)
