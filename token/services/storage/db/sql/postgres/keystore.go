/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"context"
	"database/sql"

	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/postgres"

	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
)

// KeystoreStore wraps sqlstore.KeystoreStore to add advisory lock to schema creation
type KeystoreStore struct {
	*common3.KeystoreStore
	writeDB *sql.DB
	lockID  int64
}

// GetSchema overrides the base GetSchema to prefix with advisory lock
func (s *KeystoreStore) GetSchema() string {
	baseSchema := s.KeystoreStore.GetSchema()

	return prefixSchemaWithLock(baseSchema, s.lockID)
}

// CreateSchema overrides the base CreateSchema to ensure GetSchema is called on the correct receiver
func (s *KeystoreStore) CreateSchema(ctx context.Context) error {
	return sqlstore.InitSchema(ctx, s.writeDB, s.GetSchema())
}

// NewKeystoreStore returns a new KeystoreStore for the given RWDB and table names.
func NewKeystoreStore(dbs *sqlstore.RWDB, tableNames common3.TableNames) (*KeystoreStore, error) {
	baseStore, err := common3.NewKeystoreStore(dbs.ReadDB, dbs.WriteDB, tableNames, NewConditionInterpreter(), &fscPostgres.ErrorMapper{}, common3.QueryTimeout(dbs.QueryTimeout))
	if err != nil {
		return nil, err
	}

	return &KeystoreStore{
		KeystoreStore: baseStore,
		writeDB:       dbs.WriteDB,
		lockID:        createTableLockID("keystore"),
	}, nil
}
