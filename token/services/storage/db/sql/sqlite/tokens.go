/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	scommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"

	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
)

// NewTokenStore returns the SQLite token store for the given RWDB and table names. Its writes
// retry on SQLITE_BUSY, and it has no notifier.
func NewTokenStore(
	dbs *scommon.RWDB,
	tableNames sqlcommon.TableNames,
) (*sqlcommon.TokenStore, error) {
	return sqlcommon.NewTokenStoreWithNotifier(
		dbs.ReadDB,
		newBusyRetryWriteDB(dbs.WriteDB),
		tableNames,
		NewConditionInterpreter(),
		nil,
		sqlcommon.QueryTimeout(dbs.QueryTimeout),
	)
}
