/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"
	q "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query"
	common3 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/cond"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/utils/collections/iterators"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
)

type walletTables struct {
	Wallets                string
	IdentityConfigurations string
}

type WalletStore struct {
	readDB  *sql.DB
	writeDB WriteDB
	table   walletTables
	ci      common3.CondInterpreter
	// limits bounds GetWalletIDs; see limits.go.
	limits Limits
	// timeout bounds each statement of the store; zero adds no deadline.
	timeout QueryTimeout
}

func newWalletStore(readDB *sql.DB, writeDB WriteDB, tables walletTables, ci common3.CondInterpreter, timeout QueryTimeout) *WalletStore {
	return &WalletStore{
		readDB:  readDB,
		writeDB: writeDB,
		table:   tables,
		ci:      ci,
		timeout: timeout,
		limits:  DefaultLimits(),
	}
}

// ApplyLimits implements LimitsConfigurable; see limits.go.
func (db *WalletStore) ApplyLimits(l Limits) { db.limits = l }

// NewWalletStore returns a WalletStore. timeout bounds each statement; zero adds no deadline.
func NewWalletStore(readDB *sql.DB, writeDB WriteDB, tables TableNames, ci common3.CondInterpreter, timeout QueryTimeout) (*WalletStore, error) {
	return newWalletStore(readDB, writeDB, walletTables{
		Wallets:                tables.Wallets,
		IdentityConfigurations: tables.IdentityConfigurations,
	}, ci, timeout), nil
}

func (db *WalletStore) CreateSchema() error {
	return common.InitSchema(db.writeDB, []string{db.GetSchema()}...)
}

func (db *WalletStore) GetWalletID(ctx context.Context, identity token.Identity, roleID int) (driver.WalletID, error) {
	idHash := identity.UniqueID()
	query, args := q.Select().
		FieldsByName("wallet_id").
		From(q.Table(db.table.Wallets)).
		Where(cond.And(cond.Eq("identity_hash", idHash), cond.Eq("role_id", roleID))).
		Format(db.ci)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	result, err := common.QueryUniqueContext[driver.WalletID](ctx, db.readDB, query, args...)
	if err != nil {
		return "", errors.Wrapf(err, "failed getting wallet id for identity [%v]", idHash)
	}
	logger.DebugfContext(ctx, "found wallet id for identity [%v]: %v", idHash, result)

	return result, nil
}

// GetWalletIDs returns the distinct wallet ids registered for the given role.
// It materialises the full result, so it is fail-closed at MaxResultRows (see limits.go).
func (db *WalletStore) GetWalletIDs(ctx context.Context, roleID int) ([]driver.WalletID, error) {
	sel := q.SelectDistinct().
		FieldsByName("wallet_id").
		From(q.Table(db.table.Wallets)).
		Where(cond.Eq("role_id", roleID))
	var query string
	var args []any
	if rowCap := db.limits.resultRowCap(); rowCap > 0 {
		query, args = sel.Limit(rowCap).Format(db.ci)
	} else {
		query, args = sel.Format(db.ci)
	}
	logging.Debug(logger, query)
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	rows, err := db.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer Close(rows)

	it := common.NewIterator(rows, func(walletID *driver.WalletID) error { return rows.Scan(walletID) })
	ids, err := iterators.ReadAllValues(it)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := db.limits.checkResultRows("GetWalletIDs", len(ids)); err != nil {
		return nil, err
	}

	return ids, nil
}

func (db *WalletStore) StoreIdentity(ctx context.Context, identity token.Identity, eID string, wID driver.WalletID, roleID int, meta []byte, confID string) error {
	query, args := q.InsertInto(db.table.Wallets).
		Fields("identity_hash", "meta", "wallet_id", "role_id", "created_at", "enrollment_id", "conf_id").
		Row(identity.UniqueID(), meta, wID, roleID, time.Now().UTC(), eID, confID).
		OnConflictDoNothing().
		Format()
	logging.Debug(logger, query)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	_, err := db.writeDB.ExecContext(ctx, query, args...)
	if err != nil {
		return errors.Wrapf(err, "failed storing wallet [%v] for identity [%s]", wID, identity)
	}
	logger.DebugfContext(ctx, "stored wallet [%v] for identity [%s]", wID, identity)

	return nil
}

func (db *WalletStore) GetConfID(ctx context.Context, identity token.Identity) (string, error) {
	idHash := identity.UniqueID()
	query, args := q.Select().
		FieldsByName("conf_id").
		From(q.Table(db.table.Wallets)).
		Where(cond.Eq("identity_hash", idHash)).
		Format(db.ci)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	result, err := common.QueryUniqueContext[string](ctx, db.readDB, query, args...)
	if err != nil {
		return "", errors.Wrapf(err, "failed getting conf id for identity [%v]", idHash)
	}
	logger.DebugfContext(ctx, "found conf id for identity [%v]: %v", idHash, result)

	return result, nil
}

func (db *WalletStore) LoadMeta(ctx context.Context, identity token.Identity, wID driver.WalletID, roleID int) ([]byte, error) {
	idHash := identity.UniqueID()
	query, args := q.Select().
		FieldsByName("meta").
		From(q.Table(db.table.Wallets)).
		Where(cond.And(cond.Eq("identity_hash", idHash), cond.Eq("wallet_id", wID), cond.Eq("role_id", roleID))).
		Format(db.ci)
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	result, err := common.QueryUniqueContext[[]byte](ctx, db.readDB, query, args...)
	if err != nil {
		return nil, errors.Wrapf(err, "failed loading meta for id [%v]", idHash)
	}
	logger.DebugfContext(ctx, "loaded meta for id [%v, %v]: %v", identity, idHash, result)

	return result, nil
}

// IdentityExists reports whether the identity-wallet-role binding has been
// stored. A lookup failure is returned as an error rather than as "not found":
// the two are not interchangeable, and collapsing them lets a transient
// connectivity problem read as a definitive negative.
func (db *WalletStore) IdentityExists(ctx context.Context, identity token.Identity, wID driver.WalletID, roleID int) (bool, error) {
	idHash := identity.UniqueID()
	query, args := q.Select().
		FieldsByName("wallet_id").
		From(q.Table(db.table.Wallets)).
		Where(cond.And(cond.Eq("identity_hash", idHash), cond.Eq("wallet_id", wID), cond.Eq("role_id", roleID))).
		Format(db.ci)
	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	result, err := common.QueryUniqueContext[driver.WalletID](ctx, db.readDB, query, args...)
	if err != nil {
		return false, errors.Wrapf(err, "failed looking up wallet-identity [%s-%s]", wID, idHash)
	}
	logger.DebugfContext(ctx, "found identity for wallet-identity [%v-%v]: %v", wID, idHash, result)

	return result != "", nil
}

// walletSchema returns the DDL of the wallet store: the Wallets table. It references the
// IdentityConfigurations table, so the identity store must have been opened first.
func (db *WalletStore) walletSchema() schema {
	t := db.table

	return schema{
		tables: []string{fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			identity_hash TEXT NOT NULL,
			wallet_id TEXT NOT NULL,
			meta BYTEA,
			role_id INT NOT NULL,
			enrollment_id TEXT NOT NULL,
			created_at TIMESTAMP,
			conf_id TEXT NOT NULL,
			PRIMARY KEY(identity_hash, wallet_id, role_id),
			FOREIGN KEY(conf_id) REFERENCES %s(conf_id)
		)`, t.Wallets, t.IdentityConfigurations)},
		columns: []columnChange{requireColumnChange(t.Wallets, "conf_id")},
		indexes: []string{
			fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_identity_hash_and_role%s ON %s ( identity_hash, role_id )", t.Wallets, t.Wallets),
			fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_role_id_%s ON %s ( role_id )", t.Wallets, t.Wallets),
			fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_conf_id_%s ON %s ( conf_id )", t.Wallets, t.Wallets),
		},
	}
}

// GetSchema returns the SQL script that creates the tables and the indexes of the store. It does
// not check the columns that databases of older releases lack: Steps does.
func (db *WalletStore) GetSchema() string { return db.walletSchema().script() }

// StoreName returns the name of the Wallets table. It identifies the store in the versions table.
func (db *WalletStore) StoreName() string { return db.table.Wallets }

// Steps returns the schema steps of the store, see schema.steps.
func (db *WalletStore) Steps() []migrate.Step { return db.walletSchema().steps() }

func (db *WalletStore) Close() error {
	return CloseRWDB(db.readDB, db.writeDB)
}
