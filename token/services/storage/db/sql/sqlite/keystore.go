/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	common2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"

	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
)

// newKeystoreStore returns the SQLite keystore store for the given RWDB and table names.
func newKeystoreStore(dbs *common2.RWDB, tableNames common3.TableNames) (*common3.KeystoreStore, error) {
	return common3.NewKeystoreStore(dbs.ReadDB, newBusyRetryWriteDB(dbs.WriteDB), tableNames, NewConditionInterpreter(), &fscSqlite.ErrorMapper{}, common3.QueryTimeout(dbs.QueryTimeout))
}
