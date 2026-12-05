/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package signers

import (
	"database/sql"

	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/postgres"
	qcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/sqlite"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	scommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/postgres"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

// Stores groups the stores and raw database handles needed by the skicleanup commands.
type Stores struct {
	Identity *sqlcommon.IdentityStore
	Token    *sqlcommon.TokenStore
	// ReadDB is the database handle shared by Identity and Token.
	// Close closes it through the stores; do not close it separately.
	ReadDB *sql.DB
	// TableNames are the resolved SQL table names.
	TableNames sqlcommon.TableNames
	// CondInterpreter formats query conditions for the configured driver.
	CondInterpreter qcommon.CondInterpreter
}

// Close closes both underlying store connections.
func (s *Stores) Close() error {
	var errs []error
	if err := s.Identity.Close(); err != nil {
		errs = append(errs, errors.Wrap(err, "identity store close"))
	}
	if err := s.Token.Close(); err != nil {
		errs = append(errs, errors.Wrap(err, "token store close"))
	}
	if len(errs) > 0 {
		return errors.Wrap(errors.Join(errs...), "close errors")
	}

	return nil
}

// NewStores opens the database described by cfg and returns an IdentityStore
// and a TokenStore pointing at the existing schema (no CREATE TABLE is issued).
func NewStores(cfg Config) (*Stores, error) {
	storeCfg := sqlcommon.StorageConfig{
		TableNames: cfg.TableNames,
		SkipPrefix: cfg.SkipPrefix,
	}
	tableNames, err := sqlcommon.GetTableNamesWithConfig(cfg.TablePrefix, storeCfg)
	if err != nil {
		return nil, errors.Wrap(err, "derive table names")
	}

	switch cfg.Driver {
	case "sqlite":
		return newSQLiteStores(cfg.DataSource, tableNames)
	case "postgres":
		return newPostgresStores(cfg.DataSource, tableNames)
	default:
		return nil, errors.Errorf("unsupported driver: %s", cfg.Driver)
	}
}

func newSQLiteStores(dataSource string, tableNames sqlcommon.TableNames) (*Stores, error) {
	db, err := sql.Open("sqlite", dataSource)
	if err != nil {
		return nil, errors.Wrap(err, "open sqlite db")
	}

	dbs := &scommon.RWDB{ReadDB: db, WriteDB: db}

	identityStore, err := sqlcommon.NewNoCacheIdentityStore(
		dbs.ReadDB, dbs.WriteDB,
		tableNames,
		sqlite.NewConditionInterpreter(),
		&fscSqlite.ErrorMapper{}, 0,
	)
	if err != nil {
		_ = db.Close()

		return nil, errors.Wrap(err, "create sqlite identity store")
	}

	tokenStore, err := sqlite.NewTokenStore(dbs, tableNames)
	if err != nil {
		_ = db.Close()

		return nil, errors.Wrap(err, "create sqlite token store")
	}

	return &Stores{
		Identity:        identityStore,
		Token:           tokenStore,
		ReadDB:          db,
		TableNames:      tableNames,
		CondInterpreter: sqlite.NewConditionInterpreter(),
	}, nil
}

func newPostgresStores(dataSource string, tableNames sqlcommon.TableNames) (*Stores, error) {
	db, err := sql.Open("pgx", dataSource)
	if err != nil {
		return nil, errors.Wrap(err, "open postgres db")
	}

	dbs := &scommon.RWDB{ReadDB: db, WriteDB: db}

	identityStore, err := sqlcommon.NewNoCacheIdentityStore(
		dbs.ReadDB, dbs.WriteDB,
		tableNames,
		postgres.NewConditionInterpreter(),
		&fscPostgres.ErrorMapper{}, 0,
	)
	if err != nil {
		_ = db.Close()

		return nil, errors.Wrap(err, "create postgres identity store")
	}

	// For the postgres token store we use the base common constructor directly
	// (no notifier needed for read-only diagnostic use).
	tokenStore, err := sqlcommon.NewTokenStoreWithNotifier(
		dbs.ReadDB, dbs.WriteDB,
		tableNames,
		postgres.NewConditionInterpreter(),
		nil, 0,
	)
	if err != nil {
		_ = db.Close()

		return nil, errors.Wrap(err, "create postgres token store")
	}

	return &Stores{
		Identity:        identityStore,
		Token:           tokenStore,
		ReadDB:          db,
		TableNames:      tableNames,
		CondInterpreter: postgres.NewConditionInterpreter(),
	}, nil
}
