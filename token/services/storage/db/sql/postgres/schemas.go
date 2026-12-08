/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package postgres

import (
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	drivercommon "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/common"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/common/migrate"
)

// Schemas returns the schema steps of every store of the Postgres driver, for the default table
// names and the table-name parameter of the audit stores. It builds the stores without a database,
// so `node version --json` can report them, and the tests check their steps against golden files.
func Schemas() []migrate.Schema {
	tables := func(params ...string) common.TableNames {
		t, err := common.GetTableNames("", params...)
		if err != nil {
			panic(err)
		}

		return t
	}
	dbs := &drivercommon.RWDB{}

	return []migrate.Schema{
		migrate.NewSchema("panurus-tokens", migrate.Postgres, func() (migrate.Versioned, error) {
			t := tables()
			notifier, err := NewTokenNotifier(dbs, t, "")
			if err != nil {
				return nil, err
			}

			return NewTokenStoreWithNotifier(dbs, t, notifier)
		}),
		migrate.NewSchema("panurus-owner-transactions", migrate.Postgres, func() (migrate.Versioned, error) {
			t := tables()
			notifier, err := NewTransactionNotifier(dbs, t, "")
			if err != nil {
				return nil, err
			}

			return NewTransactionStoreWithNotifier(dbs, t, notifier)
		}),
		migrate.NewSchema("panurus-audit-transactions", migrate.Postgres, func() (migrate.Versioned, error) {
			return NewAuditTransactionStore(dbs, tables("aud"))
		}),
		migrate.NewSchema("panurus-identity", migrate.Postgres, func() (migrate.Versioned, error) {
			return NewIdentityStore(dbs, tables(), "")
		}),
		migrate.NewSchema("panurus-wallet", migrate.Postgres, func() (migrate.Versioned, error) { return NewWalletStore(dbs, tables()) }),
		migrate.NewSchema("panurus-keystore", migrate.Postgres, func() (migrate.Versioned, error) { return NewKeystoreStore(dbs, tables()) }),
		migrate.NewSchema("panurus-token-lock", migrate.Postgres, func() (migrate.Versioned, error) { return NewTokenLockStore(dbs, tables()) }),
		migrate.NewSchema("panurus-endorser", migrate.Postgres, func() (migrate.Versioned, error) { return NewEndorserStore(dbs, tables()) }),
	}
}
