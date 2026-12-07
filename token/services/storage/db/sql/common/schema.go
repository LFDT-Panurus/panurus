/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
)

// Every store versions its schema with the same three steps, in this order:
//
//  1. create the tables that do not exist, with the columns of today's schema;
//  2. add the columns that databases of older releases lack, when the store has any;
//  3. create the indexes that do not exist.
//
// The columns come before the indexes because an index may cover a column that step 2 adds.
// A store whose tables never changed has no step 2, so its indexes are step 2.
//
// All steps are expand-only: they create, or add what a replica of the previous release ignores.
// Each step is idempotent, so it accepts a database that an earlier release created without
// versioning.
const (
	stepNameCreateTables  = "create tables"
	stepNameAddColumns    = "add the columns that older schemas lack"
	stepNameCreateIndexes = "create indexes"
)

// schema is the DDL of one store.
type schema struct {
	// tables are CREATE TABLE IF NOT EXISTS statements, in dependency order.
	tables []string
	// addColumns adds the columns that databases of older releases lack. It may be nil.
	addColumns func(ctx context.Context, q migrate.Execer) error
	// indexes are CREATE INDEX IF NOT EXISTS statements.
	indexes []string
}

// steps returns the migration steps of the schema.
func (s schema) steps() []migrate.Step {
	steps := []migrate.Step{{Version: 1, Name: stepNameCreateTables, SQL: s.tables}}
	if s.addColumns != nil {
		steps = append(steps, migrate.Step{Version: len(steps) + 1, Name: stepNameAddColumns, Go: s.addColumns})
	}
	if len(s.indexes) > 0 {
		steps = append(steps, migrate.Step{Version: len(steps) + 1, Name: stepNameCreateIndexes, SQL: s.indexes})
	}

	return steps
}

// script returns the statements of the schema as one script: the tables, then the indexes.
// It does not add the columns of older schemas; use the steps for a database that may have them.
func (s schema) script() string {
	return strings.Join(append(append([]string{}, s.tables...), s.indexes...), ";\n") + ";\n"
}

// requestsSchema is the DDL of a Requests table. Both the token store and the transaction store
// create it, so they share this definition: whichever store is opened first creates the table
// and the other one finds it.
func requestsSchema(requests string) (tables, indexes []string, columns []columnDef) {
	tables = []string{fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			tx_id TEXT NOT NULL PRIMARY KEY,
			request BYTEA NOT NULL,
			status INT NOT NULL,
			status_message TEXT NOT NULL,
			application_metadata JSONB NOT NULL,
			public_metadata JSONB NOT NULL,
			pp_hash BYTEA NOT NULL,
			recovery_claimed_by TEXT,
			recovery_claim_expires_at TIMESTAMP,
			stored_at TIMESTAMP NOT NULL
		)`, requests)}
	indexes = []string{
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_status_%s ON %s ( status )", requests, requests),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_recovery_claim_%s ON %s ( status, recovery_claim_expires_at, stored_at ) WHERE status = 1", requests, requests),
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS idx_recovery_expiry_%s ON %s ( recovery_claim_expires_at ) WHERE recovery_claim_expires_at IS NOT NULL", requests, requests),
	}
	columns = []columnDef{
		{table: requests, name: "recovery_claimed_by", definition: "TEXT"},
		{table: requests, name: "recovery_claim_expires_at", definition: "TIMESTAMP"},
	}

	return tables, indexes, columns
}

// columnDef is a column that databases of older releases may lack.
type columnDef struct {
	table      string
	name       string
	definition string
}

// addMissingColumns adds each column of columns that its table lacks. It runs in the step's
// transaction, so a failure leaves the table as it was.
func addMissingColumns(ctx context.Context, q migrate.Execer, columns []columnDef) error {
	for _, c := range columns {
		exists, err := columnExists(ctx, q, c.table, c.name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		logger.Infof("adding the column [%s] to the table [%s]", c.name, c.table)
		// #nosec G201 -- table and column names are constants of this package and trusted table names.
		if _, err := q.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", c.table, c.name, c.definition)); err != nil {
			return errors.Wrapf(err, "failed to add the column [%s] to the table [%s]", c.name, c.table)
		}
	}

	return nil
}

// probeSavepoint names the savepoint that isolates a probe.
const probeSavepoint = "panurus_probe"

// columnExists reports whether table has the column. It selects the column, which works on both
// SQLite and PostgreSQL, under a savepoint: a failed statement aborts a PostgreSQL transaction,
// and the step that calls it runs in one.
func columnExists(ctx context.Context, q migrate.Execer, table, column string) (bool, error) {
	if _, err := q.ExecContext(ctx, "SAVEPOINT "+probeSavepoint); err != nil {
		return false, errors.Wrapf(err, "failed to probe the column [%s] of the table [%s]", column, table)
	}
	// #nosec G201 -- table and column names are constants of this package and trusted table names.
	_, probeErr := q.ExecContext(ctx, fmt.Sprintf("SELECT %s FROM %s LIMIT 0", column, table))
	if probeErr != nil {
		if _, err := q.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+probeSavepoint); err != nil {
			return false, errors.Wrapf(err, "failed to probe the column [%s] of the table [%s]", column, table)
		}
	}
	if _, err := q.ExecContext(ctx, "RELEASE SAVEPOINT "+probeSavepoint); err != nil {
		return false, errors.Wrapf(err, "failed to probe the column [%s] of the table [%s]", column, table)
	}
	if probeErr == nil {
		return true, nil
	}
	if isMissingColumn(probeErr) {
		return false, nil
	}

	return false, errors.Wrapf(probeErr, "failed to probe the column [%s] of the table [%s]", column, table)
}

// isMissingColumn reports whether err says that a column does not exist: "no such column" on
// SQLite, SQLSTATE 42703 (undefined_column) on PostgreSQL.
func isMissingColumn(err error) bool {
	msg := err.Error()

	return strings.Contains(msg, "no such column") || strings.Contains(msg, "SQLSTATE 42703")
}

// alterLockTimeout is how long the conversion of a column type waits for its lock on the table.
const alterLockTimeout = "5s"

// convertTimestampToTimestamptz converts the column of table from TIMESTAMP to TIMESTAMPTZ, on
// PostgreSQL only. Earlier releases created token_locks.created_at as TIMESTAMP, which drops the
// time zone: the lease-expiry comparisons need TIMESTAMPTZ. The existing values are read as UTC,
// which is what the stores wrote. SQLite stores datetimes as text, so it has nothing to convert.
func convertTimestampToTimestamptz(ctx context.Context, q migrate.Execer, table, column string) error {
	if _, err := q.ExecContext(ctx, "SAVEPOINT "+probeSavepoint); err != nil {
		return errors.Wrapf(err, "failed to probe the type of the column [%s] of the table [%s]", column, table)
	}
	var dataType string
	// The table name is lowercased: PostgreSQL folds the unquoted identifiers of the stores.
	probeErr := q.QueryRowContext(ctx,
		"SELECT data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = lower($1) AND column_name = $2",
		table, column,
	).Scan(&dataType)
	if probeErr != nil {
		if _, err := q.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+probeSavepoint); err != nil {
			return errors.Wrapf(err, "failed to probe the type of the column [%s] of the table [%s]", column, table)
		}
	}
	if _, err := q.ExecContext(ctx, "RELEASE SAVEPOINT "+probeSavepoint); err != nil {
		return errors.Wrapf(err, "failed to probe the type of the column [%s] of the table [%s]", column, table)
	}
	if probeErr != nil {
		// SQLite has no information_schema, and a database without the column has nothing to convert.
		if strings.Contains(probeErr.Error(), "no such table") || errors.Is(probeErr, sql.ErrNoRows) {
			return nil
		}

		return errors.Wrapf(probeErr, "failed to probe the type of the column [%s] of the table [%s]", column, table)
	}
	if dataType != "timestamp without time zone" {
		return nil
	}
	logger.Infof("converting the column [%s] of the table [%s] to TIMESTAMPTZ", column, table)
	// The ALTER takes an ACCESS EXCLUSIVE lock, and every statement on the table queues behind it
	// while it waits for the transactions that hold the table. Give up instead: the step rolls
	// back, and the next open retries it.
	if _, err := q.ExecContext(ctx, "SET LOCAL lock_timeout = '"+alterLockTimeout+"'"); err != nil {
		return errors.Wrapf(err, "failed to set the lock timeout of the conversion of the column [%s] of the table [%s]", column, table)
	}
	// #nosec G201 -- table and column names are constants of this package and trusted table names.
	if _, err := q.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE TIMESTAMPTZ USING %s AT TIME ZONE 'UTC'", table, column, column)); err != nil {
		return errors.Wrapf(err, "failed to convert the column [%s] of the table [%s] to TIMESTAMPTZ", column, table)
	}

	return nil
}

// requireColumn fails with a message that names the manual migration when table lacks column.
// It is for the columns whose values cannot be derived from the old schema, so that no step can
// add them.
func requireColumn(ctx context.Context, q migrate.Execer, table, column, hint string) error {
	exists, err := columnExists(ctx, q, table, column)
	if err != nil {
		return err
	}
	if !exists {
		return errors.Errorf("the table [%s] lacks the column [%s], which no step can add: %s", table, column, hint)
	}

	return nil
}
