/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	q "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query"
	qcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/cond"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/migrate"
)

type keystoreTables struct {
	KeyStore string
}

type KeystoreStore struct {
	readDB       *sql.DB
	writeDB      WriteDB
	errorWrapper driver.SQLErrorWrapper
	table        keystoreTables
	ci           qcommon.CondInterpreter
	// limits bounds the opaque value written by Put, after marshaling; see limits.go.
	limits Limits
	// timeout bounds each statement of the store; zero adds no deadline.
	timeout QueryTimeout
}

func newKeystoreStore(readDB *sql.DB, writeDB WriteDB, tables keystoreTables, ci qcommon.CondInterpreter, errorWrapper driver.SQLErrorWrapper, timeout QueryTimeout) *KeystoreStore {
	return &KeystoreStore{
		readDB:       readDB,
		writeDB:      writeDB,
		table:        tables,
		ci:           ci,
		errorWrapper: errorWrapper,
		timeout:      timeout,
		limits:       DefaultLimits(),
	}
}

// ApplyLimits implements LimitsConfigurable; see limits.go.
func (db *KeystoreStore) ApplyLimits(l Limits) { db.limits = l }

// NewKeystoreStore returns a KeystoreStore. timeout bounds each statement; zero adds no deadline.
func NewKeystoreStore(readDB *sql.DB, writeDB WriteDB, tables TableNames, ci qcommon.CondInterpreter, errorWrapper driver.SQLErrorWrapper, timeout QueryTimeout) (*KeystoreStore, error) {
	return newKeystoreStore(
		readDB,
		writeDB,
		keystoreTables{
			KeyStore: tables.KeyStore,
		},
		ci,
		errorWrapper,
		timeout,
	), nil
}

func (db *KeystoreStore) CreateSchema(ctx context.Context) error {
	return sqlstore.InitSchema(ctx, db.writeDB, db.GetSchema())
}

func (db *KeystoreStore) Close() error {
	return CloseRWDB(db.readDB, db.writeDB)
}

func (db *KeystoreStore) Put(key string, state any) error {
	if state == nil {
		return errors.New("cannot store nil state")
	}
	if len(key) == 0 {
		return errors.New("cannot store empty key")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return errors.Wrapf(err, "cannot marshal state with key [%s]", key)
	}
	defer clear(raw)
	// Bound the marshaled size (opaque until now, and outside the guard decorator).
	if err := db.limits.checkPayloadSize("Keystore.Put", len(raw)); err != nil {
		return err
	}
	query, args := q.InsertInto(db.table.KeyStore).
		Fields("key", "val").
		Row(key, raw).
		Format()
	// Never log args here: args[1] is the marshaled secret key material.
	logger.Debugf("%s [key=%s, len=%d]", query, key, len(raw))

	ctx, cancel := db.timeout.Context(context.Background())
	defer cancel()
	_, err = db.writeDB.ExecContext(ctx, query, args...)
	if err != nil && errors.Is(db.errorWrapper.WrapError(err), driver.ErrUniqueKeyViolation) {
		// then check that raw is equal to what is stored
		rawFromDB, getErr := db.GetRaw(key)
		if getErr != nil {
			return errors.Wrapf(getErr, "key [%s] exists already but its stored value could not be read back", key)
		}
		defer clear(rawFromDB)
		if rawFromDB == nil {
			// The insert hit the unique constraint, so the row exists on the
			// write side, yet the read-back found nothing. GetRaw maps a missing
			// row to (nil, nil) - the zero value, never scanned - and it reads
			// from the read DB, which for Postgres may be a replica that has not
			// caught up yet. That is "could not read it back", not "the value
			// differs": reporting a mismatch here would fail an idempotent
			// replay (a restart re-Putting the identical value) with a bogus
			// integrity error.
			//
			// The test is against nil rather than len() == 0 on purpose. A row
			// that is present but holds an empty value scans into a non-nil
			// empty slice, and that is a genuine mismatch against any marshalled
			// state (json.Marshal never yields empty), so it must fall through
			// to the comparison below instead of being reported as unreadable.
			return errors.Errorf("key [%s] exists already but its stored value is not visible on the read connection", key)
		}
		if bytes.Equal(rawFromDB, raw) {
			// It might be that this key was already inserted before. The node is restarting, for example.

			return nil
		}

		// A genuine conflict: the key holds a different value. This must be a
		// fresh error - wrapping the (now nil) read-back error would yield nil
		// and report success.
		return errors.Errorf("key [%s] exists already and the value does not match", key)
	}

	return err
}

func (db *KeystoreStore) Get(key string, state any) error {
	raw, err := db.GetRaw(key)
	if err != nil {
		return err
	}
	defer clear(raw)
	if len(raw) == 0 {
		return errors.Errorf("key [%s] does not exist", key)
	}
	if err := json.Unmarshal(raw, state); err != nil {
		return errors.Wrapf(err, "failed retrieving key [%s], cannot unmarshal state", key)
	}

	logger.Debugf("got key [%s] successfully", key)

	return nil
}

func (db *KeystoreStore) GetRaw(key string) ([]byte, error) {
	query, args := q.Select().
		FieldsByName("val").
		From(q.Table(db.table.KeyStore)).
		Where(cond.Eq("key", key)).
		Format(db.ci)
	ctx, cancel := db.timeout.Context(context.Background())
	defer cancel()
	raw, err := sqlstore.QueryUniqueContext[[]byte](ctx, db.readDB, query, args...)
	if err != nil {
		return nil, errors.Wrapf(err, "failed retrieving key [%s]", key)
	}

	return raw, nil
}

func (db *KeystoreStore) Delete(key string) error {
	if len(key) == 0 {
		return errors.New("cannot delete empty key")
	}

	query, args := q.DeleteFrom(db.table.KeyStore).
		Where(cond.Eq("key", key)).
		Format(db.ci)
	logging.Debug(logger, query, args)

	ctx, cancel := db.timeout.Context(context.Background())
	defer cancel()
	_, err := db.writeDB.ExecContext(ctx, query, args...)
	if err != nil {
		return errors.Wrapf(err, "failed deleting key [%s]", key)
	}

	logger.Debugf("deleted key [%s] successfully", key)

	return nil
}

// Count returns the number of keys in the key store.
func (db *KeystoreStore) Count(ctx context.Context) (int, error) {
	query, args := q.Select().
		FieldsByName("COUNT(*)").
		From(q.Table(db.table.KeyStore)).
		Format(db.ci)
	logging.Debug(logger, query, args)

	ctx, cancel := db.timeout.Context(ctx)
	defer cancel()
	count, err := sqlstore.QueryUniqueContext[int](ctx, db.readDB, query, args...)
	if err != nil {
		return 0, errors.Wrap(err, "failed counting keys")
	}

	return count, nil
}

// keystoreSchema returns the DDL of the key store: the KeyStore table.
func (db *KeystoreStore) keystoreSchema() schema {
	return schema{tables: []string{fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			key TEXT NOT NULL,
			val BYTEA NOT NULL,
			PRIMARY KEY (key)
		)`, db.table.KeyStore)}}
}

// GetSchema returns the SQL script that creates the table of the store.
func (db *KeystoreStore) GetSchema() string { return db.keystoreSchema().script() }

// StoreName returns the name of the KeyStore table. It identifies the store in the versions table.
func (db *KeystoreStore) StoreName() string { return db.table.KeyStore }

// Steps returns the schema steps of the store, see schema.steps.
func (db *KeystoreStore) Steps() []migrate.Step { return db.keystoreSchema().steps() }
