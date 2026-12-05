/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDriver_AuditTransactionStoreRecordsPersistenceConfig checks that the audit store reports the
// SkipCreateTable flag, the table prefix and the migration options of the persistence config it
// was built from: the auditor locker reads them, so that its lease table follows the same rules.
func TestDriver_AuditTransactionStoreRecordsPersistenceConfig(t *testing.T) {
	terminate, pgConnStr := startContainer(t)
	defer terminate()

	// The store migrates its schema when it is built; with skipCreateTable it needs the schema.
	_, err := NewDriver(versionedCfg(pgConnStr, "auditskip", false)).NewAuditTransaction("")
	require.NoError(t, err)

	for _, skip := range []bool{true, false} {
		s, err := NewDriver(versionedCfg(pgConnStr, "auditskip", skip)).NewAuditTransaction("")
		require.NoError(t, err)
		ats, ok := s.(*AuditTransactionStore)
		require.True(t, ok)
		assert.Equal(t, skip, ats.SkipCreateTable())
		assert.Equal(t, "auditskip", ats.TablePrefix())
		// The options do not carry the check-only option that skipCreateTable adds: the locker adds
		// it from SkipCreateTable.
		opts := ats.MigrateOptions()
		assert.Len(t, opts, 2, "the node and the lock timeout")
	}
}
