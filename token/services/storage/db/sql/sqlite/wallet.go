/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	common2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"

	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
)

// newWalletStore returns the SQLite wallet store for the given RWDB and table names.
func newWalletStore(dbs *common2.RWDB, tableNames common3.TableNames) (*common3.WalletStore, error) {
	return common3.NewWalletStore(dbs.ReadDB, newBusyRetryWriteDB(dbs.WriteDB), tableNames, NewConditionInterpreter(), common3.QueryTimeout(dbs.QueryTimeout))
}
