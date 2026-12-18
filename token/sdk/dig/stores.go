/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/sdk/identity"
	ftsconfig "github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	lockerpostgres "github.com/LFDT-Panurus/panurus/token/services/storage/auditdb/locker/postgres"
	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/postgres"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/sqlite"
	"github.com/LFDT-Panurus/panurus/token/services/storage/endorserdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokenlockdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	driver2 "github.com/hyperledger-labs/fabric-smart-client/platform/view/driver"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/migrate"
	"go.uber.org/dig"
)

func init() { registerSchemas() }

// registerSchemas makes `node version --json` report the schema steps of the Panurus SQL stores.
// The package calls it from init, as FSC's SDK packages do, so a binary reports the stores of the
// SDKs it links even before any SDK installs.
func registerSchemas() {
	migrate.RegisterSchemas("panurus", func() []migrate.Schema {
		schemas := append(sqlite.Schemas(), postgres.Schemas()...)

		return append(schemas, lockerpostgres.Schemas()...)
	})
}

// newStoreOpenerEntry returns the entry that lets `node migrate` reach the SQL stores of
// the token platform. Opening the stores of a TMS prepares their schema: the migration runs the
// pending steps, and with skipCreateTable it only checks that none is pending.
func newStoreOpenerEntry(c *dig.Container) viewsdk.StoreOpenerEntry {
	return viewsdk.StoreOpenerEntry{Opener: viewsdk.StoreOpenerFunc(func(context.Context) error {
		return c.Invoke(openStores)
	})}
}

// storeManagers are the dependencies of the store opener, as the container provides them.
type storeManagers struct {
	dig.In

	Config    *ftsconfig.Service
	NodeCfg   driver2.ConfigService
	Token     tokendb.StoreServiceManager
	TTX       ttxdb.StoreServiceManager
	Audit     auditdb.StoreServiceManager
	Identity  identity.IdentityStoreServiceManager
	Wallet    identity.WalletStoreServiceManager
	KeyStore  identity.KeystoreStoreServiceManager
	TokenLock tokenlockdb.StoreServiceManager
	Endorser  endorserdb.StoreServiceManager
}

func openStores(m storeManagers) error {
	// An unreadable storage configuration falls back to the defaults, as the drivers do.
	storage, err := sqlcommon.LoadStorageConfig(m.NodeCfg)
	if err != nil {
		logger.Warnf("failed to load the storage config: %v - using defaults", err)
	}

	return openAllStores(m.Config, storage.ExternalSchema(), storeSet{
		Token:     m.Token,
		TTX:       m.TTX,
		Audit:     m.Audit,
		Identity:  m.Identity,
		Wallet:    m.Wallet,
		KeyStore:  m.KeyStore,
		TokenLock: m.TokenLock,
		Endorser:  m.Endorser,
	})
}

// tmsLister lists the configured TMSs.
type tmsLister interface {
	Configurations() ([]*ftsconfig.Configuration, error)
}

// storeSet holds the managers of the stores that a TMS opens.
type storeSet struct {
	Token     tokendb.StoreServiceManager
	TTX       ttxdb.StoreServiceManager
	Audit     auditdb.StoreServiceManager
	Identity  identity.IdentityStoreServiceManager
	Wallet    identity.WalletStoreServiceManager
	KeyStore  identity.KeystoreStoreServiceManager
	TokenLock tokenlockdb.StoreServiceManager
	Endorser  endorserdb.StoreServiceManager
}

// openStore opens the store of the TMS id through its manager.
func openStore[S any](m interface {
	StoreServiceByTMSId(token.TMSID) (S, error)
}, id token.TMSID,
) error {
	_, err := m.StoreServiceByTMSId(id)

	return err
}

// openAllStores opens every SQL store of every configured TMS. It opens the stores of a TMS in
// dependency order, since a schema references the tables of another store: the token locks the
// tokens, and the wallets the identity configurations. It tries every store, and joins the errors,
// so that a node reports everything that is missing in one run.
//
// It opens the endorser store of every TMS, also on a node that is not an endorser: the store
// exists only if its schema does, and an endorser node that skipCreateTable stops from creating it
// would otherwise fail at its first request.
//
// With an external schema (token.storage.schemaManagement: external) it opens nothing and logs it:
// the DDL is managed outside Panurus, so there is nothing to migrate or to check.
func openAllStores(configs tmsLister, external bool, m storeSet) error {
	if external {
		logger.Infof("the schema of the SQL stores is managed externally (%s: %s): node migrate skips them",
			sqlcommon.ConfigKeySchemaManagement, sqlcommon.SchemaManagementExternal)

		return nil
	}
	all, err := configs.Configurations()
	if err != nil {
		return errors.WithMessage(err, "failed to list the TMS configurations")
	}

	var errs []error
	for _, cfg := range all {
		tmsID := cfg.ID()
		for _, open := range []struct {
			name string
			fn   func(token.TMSID) error
		}{
			{"token", func(id token.TMSID) error { return openStore(m.Token, id) }},
			{"token lock", func(id token.TMSID) error { return openStore(m.TokenLock, id) }},
			{"owner transaction", func(id token.TMSID) error { return openStore(m.TTX, id) }},
			{"audit transaction", func(id token.TMSID) error { return openStore(m.Audit, id) }},
			{"identity", func(id token.TMSID) error { return openStore(m.Identity, id) }},
			{"wallet", func(id token.TMSID) error { return openStore(m.Wallet, id) }},
			{"key", func(id token.TMSID) error { return openStore(m.KeyStore, id) }},
			{"endorser", func(id token.TMSID) error { return openStore(m.Endorser, id) }},
		} {
			if err := open.fn(tmsID); err != nil {
				errs = append(errs, errors.WithMessagef(err, "failed to open the %s store of [%s]", open.name, tmsID))
			}
		}
	}

	return errors.Join(errs...)
}
