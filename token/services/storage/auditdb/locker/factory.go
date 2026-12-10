/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package locker

import (
	"database/sql"
	"time"

	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/id"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/memory"
	lockerpostgres "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/postgres"
	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
)

// WriteDBProvider is an optional interface that SQL-backed AuditTransactionStore
// implementations may satisfy to expose their underlying *sql.DB.
type WriteDBProvider interface {
	WriteDB() *sql.DB
}

// SkipCreateTableProvider is an optional interface that SQL-backed
// AuditTransactionStore implementations may satisfy to report whether their
// persistence config disables schema creation.
type SkipCreateTableProvider interface {
	SkipCreateTable() bool
}

// QueryTimeoutProvider is an optional interface that SQL-backed
// AuditTransactionStore implementations may satisfy to report the persistence
// queryTimeout, which also bounds the statements of the locker.
type QueryTimeoutProvider interface {
	QueryTimeout() time.Duration
}

// ExternalSchemaProvider is an optional interface that SQL-backed AuditTransactionStore
// implementations may satisfy to report that the DDL is managed outside Panurus
// (token.storage.schemaManagement: external). The locker then runs no DDL and checks no version
// for its lease table.
type ExternalSchemaProvider interface {
	ExternalSchema() bool
}

// MigrationProvider is an optional interface that SQL-backed AuditTransactionStore
// implementations may satisfy to report how the schema of their persistence is migrated: the
// table prefix that names the versions table, and the options of the migration. The locker
// versions its lease table with them, so node migrate and the persistence agree on it.
type MigrationProvider interface {
	TablePrefix() string
	MigrateOptions() []migrate.Option
}

// The postgres audit store satisfies WriteDBProvider, SkipCreateTableProvider,
// QueryTimeoutProvider, MigrationProvider and ExternalSchemaProvider; the postgres package pins
// that at compile time, since it does not export the store's type.

// NewFromConfig builds the appropriate Locker based on cfg.
func NewFromConfig(cfg Config, store any, replicaID id.ReplicaIDProvider) (Locker, error) {
	switch cfg.Backend {
	case BackendPostgres:
		dbp, ok := store.(WriteDBProvider)
		if !ok {
			return nil, errors.New("postgres locker backend requires a SQL-backed audit store (WriteDBProvider)")
		}
		ats, ok := store.(dbdriver.AuditTransactionStore)
		if !ok {
			return nil, errors.New("postgres locker backend requires an AuditTransactionStore")
		}

		pgCfg := cfg.Postgres
		if scp, ok := store.(SkipCreateTableProvider); ok {
			pgCfg.SkipCreateTable = scp.SkipCreateTable()
		}
		if esp, ok := store.(ExternalSchemaProvider); ok {
			pgCfg.ExternalSchema = esp.ExternalSchema()
		}
		if qtp, ok := store.(QueryTimeoutProvider); ok {
			pgCfg.QueryTimeout = qtp.QueryTimeout()
		}
		if mp, ok := store.(MigrationProvider); ok {
			pgCfg.TablePrefix = mp.TablePrefix()
			pgCfg.MigrateOptions = mp.MigrateOptions()
		}

		return lockerpostgres.New(
			dbp.WriteDB(),
			ats.PrefixedTableName("eid_leases"),
			pgCfg,
			replicaID,
		)
	case BackendMemory, "":
		return memory.NewWithConfig(cfg.Memory), nil
	default:
		return nil, errors.Errorf("unknown locker backend: %s", cfg.Backend)
	}
}
