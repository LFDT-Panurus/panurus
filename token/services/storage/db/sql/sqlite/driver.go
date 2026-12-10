/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sqlite

import (
	"context"
	"strings"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	cache2 "github.com/LFDT-Panurus/panurus/token/services/utils/cache"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/lazy"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"

	driver3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	common2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
)

var logger = logging.MustGetLogger()

type configProvider interface {
	GetOpts(name driver2.PersistenceName, params ...string) (*fscSqlite.Config, error)
	// MigrateOptions returns the options of the schema migration of a persistence: the node id,
	// the lock timeout and, with skipCreateTable, WithCheckOnly.
	MigrateOptions(skipCreateTable bool) ([]migrate.Option, error)
	// SchemaManagementError is the error of an invalid schema management setting, or nil. The stores
	// fail to open while it is set.
	SchemaManagementError() error
	// ExternalSchema reports whether the DDL is managed outside Panurus: the stores then run no
	// DDL and check no version. See common2.ConfigKeySchemaManagement.
	ExternalSchema() bool
}

// schemaManagement adds the schema management mode of the node to a configuration provider.
type schemaManagement struct {
	fscConfigProvider
	external bool
	// invalid is the error of an invalid schema management setting.
	invalid error
}

// SchemaManagementError returns the error of an invalid schema management setting, or nil.
func (s schemaManagement) SchemaManagementError() error { return s.invalid }

// ExternalSchema reports whether the DDL is managed outside Panurus.
func (s schemaManagement) ExternalSchema() bool { return s.external }

// fscConfigProvider is what the drivers read from the configuration provider of FSC.
type fscConfigProvider interface {
	GetOpts(name driver2.PersistenceName, params ...string) (*fscSqlite.Config, error)
	MigrateOptions(skipCreateTable bool) ([]migrate.Option, error)
}

type Driver struct {
	cp               configProvider
	tableNamesConfig common2.TableNamesConfig

	TokenLock lazy.Provider[fscSqlite.Config, driver3.TokenLockStore]
	Wallet    lazy.Provider[fscSqlite.Config, *common2.WalletStore]
	Identity  lazy.Provider[fscSqlite.Config, *common2.IdentityStore]
	Token     lazy.Provider[fscSqlite.Config, *common2.TokenStore]
	AuditTx   lazy.Provider[fscSqlite.Config, *common2.TransactionStore]
	OwnerTx   lazy.Provider[fscSqlite.Config, *common2.TransactionStore]
	Endorser  lazy.Provider[fscSqlite.Config, *common2.EndorserStore]
	KeyStore  lazy.Provider[fscSqlite.Config, *common2.KeystoreStore]
}

func NewNamedDriver(config driver3.Config, dbProvider fscSqlite.DbProvider) driver3.NamedDriver {
	return driver3.NamedDriver{
		Name:   fscSqlite.Persistence,
		Driver: NewDriverWithDbProvider(config, dbProvider),
	}
}

func NewDriver(config driver3.Config) *Driver {
	return NewDriverWithDbProvider(config, fscSqlite.NewDbProvider())
}

func NewDriverWithDbProvider(config driver3.Config, dbProvider fscSqlite.DbProvider) *Driver {
	storageConfig, err := common2.LoadStorageConfig(config)
	if err != nil {
		logger.Warnf("failed to load storage config: %v — using defaults", err)
	}
	tableNamesConfig := storageConfig.TableNames
	limits := storageConfig.Limits

	d := &Driver{
		cp:               schemaManagement{newConfigProvider(config), storageConfig.ExternalSchema(), invalidSchemaManagement(err)},
		tableNamesConfig: tableNamesConfig,
	}

	d.TokenLock = newProviderWithKeyMapper(d.cp, dbProvider, NewTokenLockStore, tableNamesConfig, limits)
	d.Identity = newIdentityStoreProvider(d.cp, dbProvider, tableNamesConfig, limits)
	d.Wallet = newWalletStoreProvider(d, dbProvider, tableNamesConfig, limits)
	d.Token = newProviderWithKeyMapper(d.cp, dbProvider, NewTokenStore, tableNamesConfig, limits)
	d.AuditTx = newProviderWithKeyMapper(d.cp, dbProvider, newAuditTransactionStore, tableNamesConfig, limits)
	d.OwnerTx = newProviderWithKeyMapper(d.cp, dbProvider, newTransactionStore, tableNamesConfig, limits)
	d.Endorser = newProviderWithKeyMapper(d.cp, dbProvider, newEndorserStore, tableNamesConfig, limits)
	d.KeyStore = newProviderWithKeyMapper(d.cp, dbProvider, newKeystoreStore, tableNamesConfig, limits)

	return d
}

func newIdentityStoreProvider(cp configProvider, dbProvider fscSqlite.DbProvider, tableNamesConfig common2.TableNamesConfig, limits common2.Limits) lazy.Provider[fscSqlite.Config, *common2.IdentityStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscSqlite.Config) (*common2.IdentityStore, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common2.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return nil, err
		}

		p, err := common2.NewIdentityStoreWithNotifier(
			dbs.ReadDB,
			newBusyRetryWriteDB(dbs.WriteDB),
			tableNames,
			cache2.NewSecondChanceCache[bool](5000, 1),
			cache2.NewSecondChanceCache[[]byte](5000, 1),
			NewConditionInterpreter(),
			&fscSqlite.ErrorMapper{},
			nil,
			common2.QueryTimeout(dbs.QueryTimeout),
		)
		if err != nil {
			return nil, err
		}
		p.ApplyLimits(limits)
		if err := prepareSchema(cp, dbs, o, p); err != nil {
			return nil, err
		}

		return p, nil
	})
}

// newWalletStoreProvider returns a lazy provider for WalletStore. Wallets carries a hard
// FOREIGN KEY to IdentityConfigurations (conf_id), so its schema must be created after the
// Identity store's — lazy providers otherwise offer no ordering guarantee across stores.
func newWalletStoreProvider(d *Driver, dbProvider fscSqlite.DbProvider, tableNamesConfig common2.TableNamesConfig, limits common2.Limits) lazy.Provider[fscSqlite.Config, *common2.WalletStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscSqlite.Config) (*common2.WalletStore, error) {
		// Ensure IdentityConfigurations exists before creating Wallets' schema.
		if _, err := d.Identity.Get(o); err != nil {
			return nil, err
		}

		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common2.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return nil, err
		}
		p, err := newWalletStore(dbs, tableNames)
		if err != nil {
			return nil, err
		}
		p.ApplyLimits(limits)
		if err := prepareSchema(d.cp, dbs, o, p); err != nil {
			return nil, err
		}

		return p, nil
	})
}

func (d *Driver) NewTokenLock(name driver2.PersistenceName, params ...string) (driver3.TokenLockStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.TokenLock.Get(*opts)
}

func (d *Driver) NewWallet(name driver2.PersistenceName, params ...string) (driver3.WalletStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.Wallet.Get(*opts)
}

func (d *Driver) NewIdentity(name driver2.PersistenceName, params ...string) (driver3.IdentityStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.Identity.Get(*opts)
}

func (d *Driver) NewKeyStore(name driver2.PersistenceName, params ...string) (driver3.KeyStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.KeyStore.Get(*opts)
}

func (d *Driver) NewToken(name driver2.PersistenceName, params ...string) (driver3.TokenStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.Token.Get(*opts)
}

func (d *Driver) NewAuditTransaction(name driver2.PersistenceName, params ...string) (driver3.AuditTransactionStore, error) {
	opts, err := d.cp.GetOpts(name, append(params, "aud")...)
	if err != nil {
		return nil, err
	}

	return d.AuditTx.Get(*opts)
}

func (d *Driver) NewOwnerTransaction(name driver2.PersistenceName, params ...string) (driver3.TokenTransactionStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.OwnerTx.Get(*opts)
}

func (d *Driver) NewEndorser(name driver2.PersistenceName, params ...string) (driver3.EndorserStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.Endorser.Get(*opts)
}

func newProviderWithKeyMapper[V common.DBObject](
	cp configProvider,
	dbProvider fscSqlite.DbProvider,
	constructor common2.PersistenceConstructor[V],
	tableNamesConfig common2.TableNamesConfig,
	limits common2.Limits,
) lazy.Provider[fscSqlite.Config, V] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscSqlite.Config) (V, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return utils.Zero[V](), err
		}
		tableNames, err := common2.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return utils.Zero[V](), err
		}
		p, err := constructor(dbs, tableNames)
		if err != nil {
			return utils.Zero[V](), err
		}
		common2.ApplyLimits(p, limits)
		if err := prepareSchema(cp, dbs, o, p); err != nil {
			return utils.Zero[V](), err
		}

		return p, nil
	})
}

// newConfigProvider returns the configuration provider of the driver. The in-memory driver has no
// configuration: its stores take the persistence options from the memory driver of FSC, and their
// schema migration has no node id and no lock timeout to read.
func newConfigProvider(config driver3.Config) fscConfigProvider {
	cp := fscSqlite.NewConfigProvider(common.NewConfig(config))
	if config == nil {
		return withoutNodeConfig{cp}
	}

	return cp
}

// withoutNodeConfig is the configProvider of a driver that has no configuration: its migration
// options are the defaults, and only skipCreateTable is honoured.
type withoutNodeConfig struct {
	*fscSqlite.ConfigProvider
}

// MigrateOptions returns no option, or only WithCheckOnly with skipCreateTable.
func (withoutNodeConfig) MigrateOptions(skipCreateTable bool) ([]migrate.Option, error) {
	if skipCreateTable {
		return []migrate.Option{migrate.WithCheckOnly()}, nil
	}

	return nil, nil
}

// prepareSchema brings the schema of p up to date, see migrate.CreateSchema. With
// o.SkipCreateTable it runs no DDL: it fails with migrate.ErrPending if p has steps pending, which
// includes a store whose tables do not exist. With an external schema it does nothing: the DDL is
// managed outside Panurus, which neither checks nor records a version. An invalid schema management
// setting fails it. The steps run on the write pool of the data source, which has a single connection.
func prepareSchema(cp configProvider, dbs *common.RWDB, o fscSqlite.Config, p common.DBObject) error {
	if err := cp.SchemaManagementError(); err != nil {
		return err
	}
	if cp.ExternalSchema() {
		return nil
	}
	opts, err := cp.MigrateOptions(o.SkipCreateTable)
	if err != nil {
		return err
	}

	return migrate.CreateSchema(context.Background(), dbs.WriteDB, migrate.SQLite, o.TablePrefix, p, opts...)
}

// openDB opens the data source of o. It returns a copy of the pools that carries the queryTimeout
// of o: the pools are shared by every persistence on the data source.
func openDB(dbProvider fscSqlite.DbProvider, o fscSqlite.Config) (*common.RWDB, error) {
	dbs, err := dbProvider.Get(fscSqlite.Opts{
		DataSource:      o.DataSource,
		SkipPragmas:     o.SkipPragmas,
		MaxOpenConns:    o.MaxOpenConns,
		MaxIdleConns:    *o.MaxIdleConns,
		MaxIdleTime:     *o.MaxIdleTime,
		TablePrefix:     o.TablePrefix,
		TableNameParams: o.TableNameParams,
		Tracing:         o.Tracing,
	})
	if err != nil {
		return nil, err
	}

	return &common.RWDB{ReadDB: dbs.ReadDB, WriteDB: dbs.WriteDB, QueryTimeout: o.QueryTimeout}, nil
}

func key(k fscSqlite.Config) string {
	return "sqlite" + k.DataSource + k.TablePrefix + strings.Join(k.TableNameParams, "_")
}

// invalidSchemaManagement returns err if it reports an invalid schema management setting, else nil.
func invalidSchemaManagement(err error) error {
	if errors.Is(err, common2.ErrInvalidSchemaManagement) {
		return err
	}

	return nil
}
