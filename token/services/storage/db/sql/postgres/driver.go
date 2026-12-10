/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"

	driver3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/dbpool"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/lazy"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
	fscPostgres "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/postgres"
)

// configProvider defines the interface for retrieving database configuration.
type configProvider interface {
	// GetOpts returns the Postgres configuration for the given persistence name and parameters.
	GetOpts(name driver2.PersistenceName, params ...string) (*fscPostgres.Config, error)
	// MigrateOptions returns the options of the schema migration of a persistence: the node id,
	// the lock timeout and, with skipCreateTable, WithCheckOnly.
	MigrateOptions(skipCreateTable bool) ([]migrate.Option, error)
	// SchemaManagementError is the error of an invalid schema management setting, or nil. The stores
	// fail to open while it is set.
	SchemaManagementError() error
	// ExternalSchema reports whether the DDL is managed outside Panurus: the stores then run no
	// DDL and check no version. See common3.ConfigKeySchemaManagement.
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
	GetOpts(name driver2.PersistenceName, params ...string) (*fscPostgres.Config, error)
	MigrateOptions(skipCreateTable bool) ([]migrate.Option, error)
}

// Driver implements the token storage driver for Postgres.
type Driver struct {
	cp               configProvider
	tableNamesConfig common3.TableNamesConfig

	// Lazy providers for various store types to ensure they are initialized only when needed.
	tokenLocks lazy.Provider[fscPostgres.Config, *tokenLockStore]
	wallets    lazy.Provider[fscPostgres.Config, *walletStore]
	identities lazy.Provider[fscPostgres.Config, *identityStore]
	tokens     lazy.Provider[fscPostgres.Config, *tokenStore]
	auditTxs   lazy.Provider[fscPostgres.Config, *auditTransactionStore]
	ownerTxs   lazy.Provider[fscPostgres.Config, *transactionStore]
	endorsers  lazy.Provider[fscPostgres.Config, *endorserStore]
	keyStores  lazy.Provider[fscPostgres.Config, *keystoreStore]
}

// NewNamedDriver returns a NamedDriver for Postgres. sampler, when non-nil, is
// registered with the *sql.DB behind every data source this driver's stores
// open, so a connection pool shared by several stores is still reported as
// one series - see dbpool.Sampler.Register and observedDbProvider below.
func NewNamedDriver(config driver3.Config, dbProvider fscPostgres.DbProvider, sampler *dbpool.Sampler) driver3.NamedDriver {
	return driver3.NamedDriver{
		Name:   fscPostgres.Persistence,
		Driver: newDriver(config, dbProvider, sampler),
	}
}

// NewDriver returns a new Driver for Postgres using the default database provider.
func NewDriver(config driver3.Config) *Driver {
	return NewDriverWithDbProvider(config, fscPostgres.NewDbProvider())
}

// NewDriverWithDbProvider returns a new Driver for Postgres using the given database provider.
// It never reports connection-pool metrics; use NewNamedDriver for that.
func NewDriverWithDbProvider(config driver3.Config, dbProvider fscPostgres.DbProvider) *Driver {
	return newDriver(config, dbProvider, nil)
}

// newDriver is the shared constructor behind NewDriverWithDbProvider (no pool
// metrics) and NewNamedDriver (pool metrics via sampler, when non-nil).
func newDriver(config driver3.Config, dbProvider fscPostgres.DbProvider, sampler *dbpool.Sampler) *Driver {
	storageConfig, err := common3.LoadStorageConfig(config)
	if err != nil {
		logger.Warnf("failed to load storage config: %v — using defaults", err)
	}
	tableNamesConfig := storageConfig.TableNames
	limits := storageConfig.Limits

	if sampler != nil {
		dbProvider = &observedDbProvider{inner: dbProvider, sampler: sampler}
	}

	d := &Driver{
		cp:               schemaManagement{fscPostgres.NewConfigProvider(common.NewConfig(config)), storageConfig.ExternalSchema(), invalidSchemaManagement(err)},
		tableNamesConfig: tableNamesConfig,
	}

	d.tokenLocks = newProviderWithKeyMapper(d.cp, dbProvider, func(dbs *common.RWDB, tableNames common3.TableNames) (*tokenLockStore, error) {
		return newTokenLockStoreWithStrategy(dbs, tableNames, storageConfig.LockStrategy)
	}, "tokenlock", tableNamesConfig, limits)
	d.identities = newIdentityStoreProvider(d.cp, dbProvider, tableNamesConfig, limits)
	d.wallets = newWalletStoreProvider(d, dbProvider, tableNamesConfig, limits)
	d.tokens = newTokenStoreProvider(d.cp, dbProvider, tableNamesConfig, limits)
	d.auditTxs = newAuditTransactionStoreProvider(d.cp, dbProvider, tableNamesConfig, limits)
	d.ownerTxs = newTransactionStoreProvider(d.cp, dbProvider, tableNamesConfig, limits)
	d.endorsers = newEndorserStoreProvider(d.cp, dbProvider, tableNamesConfig, limits)
	d.keyStores = newProviderWithKeyMapper(d.cp, dbProvider, newKeystoreStore, "keystore", tableNamesConfig, limits)

	return d
}

// newTokenStoreProvider returns a lazy provider for TokenStore.
func newTokenStoreProvider(cp configProvider, dbProvider fscPostgres.DbProvider, tableNamesConfig common3.TableNamesConfig, limits common3.Limits) lazy.Provider[fscPostgres.Config, *tokenStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscPostgres.Config) (*tokenStore, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common3.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return nil, err
		}

		// notifier
		notifier, err := NewTokenNotifier(dbs, tableNames, o.DataSource)
		if err != nil {
			return nil, err
		}
		// The steps of the store install the trigger.
		notifier.skipSchemaManagement()

		// db
		p, err := newTokenStoreWithNotifier(dbs, tableNames, notifier)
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

// newAuditTransactionStoreProvider returns a lazy provider for AuditTransactionStore.
// The store records o.SkipCreateTable so the auditor locker can honour it too.
func newAuditTransactionStoreProvider(cp configProvider, dbProvider fscPostgres.DbProvider, tableNamesConfig common3.TableNamesConfig, limits common3.Limits) lazy.Provider[fscPostgres.Config, *auditTransactionStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscPostgres.Config) (*auditTransactionStore, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common3.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return nil, err
		}
		p, err := newAuditTransactionStore(dbs, tableNames)
		if err != nil {
			return nil, err
		}
		p.skipCreateTable = o.SkipCreateTable
		p.externalSchema = cp.ExternalSchema()
		p.tablePrefix = o.TablePrefix
		if p.migrateOptions, err = cp.MigrateOptions(false); err != nil {
			return nil, err
		}
		common3.ApplyLimits(p, limits)
		if err := prepareSchema(cp, dbs, o, p); err != nil {
			return nil, err
		}

		return p, nil
	})
}

// newIdentityStoreProvider returns a lazy provider for IdentityStore.
func newIdentityStoreProvider(cp configProvider, dbProvider fscPostgres.DbProvider, tableNamesConfig common3.TableNamesConfig, limits common3.Limits) lazy.Provider[fscPostgres.Config, *identityStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscPostgres.Config) (*identityStore, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common3.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return nil, err
		}

		// Create identity store with notifier (includes advisory lock)
		p, err := newIdentityStore(dbs, tableNames, o.DataSource)
		if err != nil {
			return nil, err
		}
		p.ApplyLimits(limits)
		// The steps of the store install the trigger.
		p.notifier.skipSchemaManagement()
		if err := prepareSchema(cp, dbs, o, p); err != nil {
			return nil, err
		}

		return p, nil
	})
}

// newTransactionStoreProvider returns a lazy provider for TransactionStore with notifier support.
func newTransactionStoreProvider(cp configProvider, dbProvider fscPostgres.DbProvider, tableNamesConfig common3.TableNamesConfig, limits common3.Limits) lazy.Provider[fscPostgres.Config, *transactionStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscPostgres.Config) (*transactionStore, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common3.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return nil, err
		}

		// notifier
		notifier, err := NewTransactionNotifier(dbs, tableNames, o.DataSource)
		if err != nil {
			return nil, err
		}
		// The steps of the store install the trigger.
		notifier.skipSchemaManagement()

		// db
		p, err := newTransactionStoreWithNotifier(dbs, tableNames, notifier)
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
func newWalletStoreProvider(d *Driver, dbProvider fscPostgres.DbProvider, tableNamesConfig common3.TableNamesConfig, limits common3.Limits) lazy.Provider[fscPostgres.Config, *walletStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscPostgres.Config) (*walletStore, error) {
		// Ensure IdentityConfigurations exists before creating Wallets' schema.
		if _, err := d.identities.Get(o); err != nil {
			return nil, err
		}

		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common3.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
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

// NewTokenLock returns a new TokenLockStore.
func (d *Driver) NewTokenLock(name driver2.PersistenceName, params ...string) (driver3.TokenLockStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.tokenLocks.Get(*opts)
}

// NewWallet returns a new WalletStore.
func (d *Driver) NewWallet(name driver2.PersistenceName, params ...string) (driver3.WalletStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.wallets.Get(*opts)
}

// NewIdentity returns a new IdentityStore.
func (d *Driver) NewIdentity(name driver2.PersistenceName, params ...string) (driver3.IdentityStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.identities.Get(*opts)
}

// NewKeyStore returns a new KeyStoreStore.
func (d *Driver) NewKeyStore(name driver2.PersistenceName, params ...string) (driver3.KeyStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.keyStores.Get(*opts)
}

// NewToken returns a new TokenStore.
func (d *Driver) NewToken(name driver2.PersistenceName, params ...string) (driver3.TokenStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.tokens.Get(*opts)
}

// NewAuditTransaction returns a new AuditTransactionStore.
func (d *Driver) NewAuditTransaction(name driver2.PersistenceName, params ...string) (driver3.AuditTransactionStore, error) {
	opts, err := d.cp.GetOpts(name, append(params, "aud")...)
	if err != nil {
		return nil, err
	}

	return d.auditTxs.Get(*opts)
}

// NewOwnerTransaction returns a new TokenTransactionStore.
func (d *Driver) NewOwnerTransaction(name driver2.PersistenceName, params ...string) (driver3.TokenTransactionStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.ownerTxs.Get(*opts)
}

// NewEndorser returns a new EndorserStore.
func (d *Driver) NewEndorser(name driver2.PersistenceName, params ...string) (driver3.EndorserStore, error) {
	opts, err := d.cp.GetOpts(name, params...)
	if err != nil {
		return nil, err
	}

	return d.endorsers.Get(*opts)
}

// newEndorserStoreProvider returns a lazy provider for EndorserStore.
func newEndorserStoreProvider(cp configProvider, dbProvider fscPostgres.DbProvider, tableNamesConfig common3.TableNamesConfig, limits common3.Limits) lazy.Provider[fscPostgres.Config, *endorserStore] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscPostgres.Config) (*endorserStore, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return nil, err
		}
		tableNames, err := common3.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return nil, err
		}

		// Create endorser store (reuses validation table from transaction store)
		p, err := newEndorserStore(dbs, tableNames)
		if err != nil {
			return nil, err
		}
		// Endorser store has nothing bounded today; applied uniformly anyway.
		common3.ApplyLimits(p, limits)

		if err := prepareSchema(cp, dbs, o, p); err != nil {
			return nil, err
		}

		return p, nil
	})
}

// observedDbProvider decorates a fscPostgres.DbProvider so every pool it
// hands out is registered with a dbpool.Sampler. It wraps the interface
// rather than the lazy.Provider underneath fscPostgres.NewDbProvider(), so it
// runs on every Get() call including a cache hit - Register itself dedupes on
// the data source, so a repeat registration is free.
//
// Only ReadDB is registered: postgres.Open (fabric-smart-client) returns the
// same *sql.DB for both ReadDB and WriteDB, so registering both would double
// count one pool as two.
type observedDbProvider struct {
	inner   fscPostgres.DbProvider
	sampler *dbpool.Sampler
}

func (p *observedDbProvider) Get(opts fscPostgres.Opts) (*common.RWDB, error) {
	dbs, err := p.inner.Get(opts)
	if err != nil {
		return nil, err
	}
	p.sampler.Register(opts.DataSource, dbpool.PoolLabel(opts.DataSource), dbs.ReadDB)

	return dbs, nil
}

// newProviderWithKeyMapper returns a lazy provider for a DB object using a common constructor.
func newProviderWithKeyMapper[V common.DBObject](
	cp configProvider,
	dbProvider fscPostgres.DbProvider,
	constructor common3.PersistenceConstructor[V],
	storeType string,
	tableNamesConfig common3.TableNamesConfig,
	limits common3.Limits,
) lazy.Provider[fscPostgres.Config, V] {
	return lazy.NewProviderWithKeyMapper(key, func(o fscPostgres.Config) (V, error) {
		dbs, err := openDB(dbProvider, o)
		if err != nil {
			return utils.Zero[V](), err
		}
		tableNames, err := common3.GetTableNamesWithOverrides(o.TablePrefix, tableNamesConfig, o.TableNameParams...)
		if err != nil {
			return utils.Zero[V](), err
		}
		p, err := constructor(dbs, tableNames)
		if err != nil {
			return utils.Zero[V](), err
		}
		// KeyStore (bounded Put) implements LimitsConfigurable; TokenLock does
		// not and this is a no-op for it.
		common3.ApplyLimits(p, limits)
		if err := prepareSchema(cp, dbs, o, p); err != nil {
			return utils.Zero[V](), err
		}

		return p, nil
	})
}

// prepareSchema brings the schema of p up to date, see migrate.CreateSchema. With
// o.SkipCreateTable it runs no DDL: it fails with migrate.ErrPending if p has steps pending, which
// includes a store whose tables do not exist. With an external schema it does nothing: the DDL is
// managed outside Panurus, which neither checks nor records a version. An invalid schema management
// setting fails it.
func prepareSchema(cp configProvider, dbs *common.RWDB, o fscPostgres.Config, p common.DBObject) error {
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

	return migrate.CreateSchema(context.Background(), dbs.WriteDB, migrate.Postgres, o.TablePrefix, p, opts...)
}

// openDB opens the data source of o. It returns a copy of the pools that carries the queryTimeout
// of o: Config.Opts does not copy it, and the pools are shared by every persistence on the data
// source.
func openDB(dbProvider fscPostgres.DbProvider, o fscPostgres.Config) (*common.RWDB, error) {
	dbs, err := dbProvider.Get(o.Opts())
	if err != nil {
		return nil, err
	}

	return &common.RWDB{ReadDB: dbs.ReadDB, WriteDB: dbs.WriteDB, QueryTimeout: o.QueryTimeout}, nil
}

// key returns a unique key for the given Postgres configuration.
func key(k fscPostgres.Config) string {
	return "postgres" + k.DataSource + k.TablePrefix + strings.Join(k.TableNameParams, "_")
}

// createTableLockID generates a deterministic lock ID for a store type.
// Uses SHA256 hash of the store type name, converted to int64.
// This ensures the same store type always gets the same lock ID across replicas.
func createTableLockID(storeType string) int64 {
	h := sha256.Sum256([]byte(storeType))

	return int64(binary.BigEndian.Uint64(h[:])) //nolint:gosec
}

// prefixSchemaWithLock prefixes SQL schema with a PostgreSQL advisory lock statement.
// The lock is transaction-scoped (pg_advisory_xact_lock) and automatically released on commit/rollback.
// This prevents conflicts when multiple replicas attempt to create the same tables simultaneously.
func prefixSchemaWithLock(schema string, lockID int64) string {
	return prefixSchemaWithLocks(schema, lockID)
}

// prefixSchemaWithLocks prefixes schema with one transaction-scoped advisory lock per id.
//
// A store whose schema emits DDL for a table another store also creates must hold that table's
// lock as well, not just its own: CREATE TABLE/INDEX IF NOT EXISTS is not race-safe in
// PostgreSQL, so two stores creating the same table under non-overlapping locks still collide
// (a duplicate pg_type or relation error) and fail schema initialization at startup. Taking
// both locks is what actually makes "whichever store runs first wins and the other is a no-op"
// true. See the token store, which emits the TokenLocks DDL its anti-join depends on.
//
// The ids are acquired in ascending order, and duplicates collapse, so two stores that share a
// subset of locks always acquire the shared ones in the same sequence and cannot deadlock.
func prefixSchemaWithLocks(schema string, lockIDs ...int64) string {
	ids := slices.Clone(lockIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)

	var sb strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&sb, "SELECT pg_advisory_xact_lock(%d);\n", id)
	}
	sb.WriteString(schema)

	return sb.String()
}

// invalidSchemaManagement returns err if it reports an invalid schema management setting, else nil.
func invalidSchemaManagement(err error) error {
	if errors.Is(err, common3.ErrInvalidSchemaManagement) {
		return err
	}

	return nil
}
