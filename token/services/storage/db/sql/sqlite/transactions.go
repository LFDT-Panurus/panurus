/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/pagination"
	common2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"

	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
)

// newAuditTransactionStore returns the SQLite audit transaction store for the given RWDB and
// table names.
func newAuditTransactionStore(dbs *common2.RWDB, tableNames common3.TableNames) (*common3.TransactionStore, error) {
	return common3.NewAuditTransactionStore(dbs.ReadDB, newBusyRetryWriteDB(dbs.WriteDB), tableNames, NewConditionInterpreter(), pagination.NewDefaultInterpreter(), common3.QueryTimeout(dbs.QueryTimeout))
}

// newTransactionStore returns the SQLite owner transaction store for the given RWDB and table
// names.
func newTransactionStore(dbs *common2.RWDB, tableNames common3.TableNames) (*common3.TransactionStore, error) {
	return common3.NewOwnerTransactionStore(dbs.ReadDB, newBusyRetryWriteDB(dbs.WriteDB), tableNames, NewConditionInterpreter(), pagination.NewDefaultInterpreter(), common3.QueryTimeout(dbs.QueryTimeout))
}
