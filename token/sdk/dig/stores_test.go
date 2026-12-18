/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/sdk/identity"
	ftsconfig "github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/LFDT-Panurus/panurus/token/services/storage/auditdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/endorserdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/identitydb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/keystoredb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokendb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/tokenlockdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/ttxdb"
	"github.com/LFDT-Panurus/panurus/token/services/storage/walletdb"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	viewsdk "github.com/hyperledger-labs/fabric-smart-client/platform/view/sdk"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/sqlstore/migrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/dig"
)

// TestNewFromRegistersSchemas checks that building the SDK, without installing it, registers the
// Panurus schemas: `node version --json` builds the SDK but never runs Install.
func TestNewFromRegistersSchemas(t *testing.T) {
	migrate.RegisterSchemas("panurus", func() []migrate.Schema { return nil })
	t.Cleanup(registerSchemas)

	registry := viewsdk.NewServiceRegistry()
	require.NoError(t, registry.RegisterService(&staticConfig{}))
	NewFrom(viewsdk.NewBase(dig.New(), registry))

	found := false
	for _, s := range migrate.Schemas() {
		found = found || s.Store == "panurus-tokens"
	}
	assert.True(t, found, "NewFrom did not register the panurus-tokens schema")
}

// TestRegisterSchemas checks that building the SDK registers the schema steps of the Panurus SQL
// stores, so that `node version --json` reports them without any configuration.
func TestRegisterSchemas(t *testing.T) {
	registerSchemas()

	byDialect := map[migrate.Dialect]map[string]int{migrate.SQLite: {}, migrate.Postgres: {}}
	for _, s := range migrate.Schemas() {
		if len(s.Store) > len("panurus-") && s.Store[:len("panurus-")] == "panurus-" {
			byDialect[s.Dialect][s.Store] = len(s.Steps)
		}
	}
	assert.Positive(t, byDialect[migrate.Postgres]["panurus-auditor-eid-leases"], "no steps of the lease table")
	stores := []string{
		"panurus-tokens", "panurus-owner-transactions", "panurus-audit-transactions", "panurus-identity",
		"panurus-wallet", "panurus-keystore", "panurus-token-lock", "panurus-endorser",
	}
	for dialect, found := range byDialect {
		for _, store := range stores {
			assert.Positive(t, found[store], "no steps of %s for %s", store, dialect)
		}
	}

	// Registering again replaces the list instead of duplicating it.
	registerSchemas()
	count := 0
	for _, s := range migrate.Schemas() {
		if s.Store == "panurus-tokens" && s.Dialect == migrate.SQLite {
			count++
		}
	}
	assert.Equal(t, 1, count)
}

// fakeManager is a store service manager that records the TMSs it opens and the order across managers.
type fakeManager[S any] struct {
	name   string
	opened *[]string
	err    error
}

func (f fakeManager[S]) StoreServiceByTMSId(id token.TMSID) (S, error) {
	*f.opened = append(*f.opened, f.name+" "+id.Namespace)

	var zero S

	return zero, f.err
}

type fakeLister struct {
	configs []*ftsconfig.Configuration
	err     error
}

func (f fakeLister) Configurations() ([]*ftsconfig.Configuration, error) { return f.configs, f.err }

func newFakeStores(opened *[]string, failing string) storeSet {
	err := func(name string) error {
		if name == failing {
			return errors.Errorf("%s store is not migrated", name)
		}

		return nil
	}

	return storeSet{
		Token:     fakeManager[*tokendb.StoreService]{"token", opened, err("token")},
		TokenLock: fakeManager[*tokenlockdb.StoreService]{"token lock", opened, err("token lock")},
		TTX:       fakeManager[*ttxdb.StoreService]{"owner transaction", opened, err("owner transaction")},
		Audit:     fakeManager[*auditdb.StoreService]{"audit transaction", opened, err("audit transaction")},
		Identity:  fakeManager[*identitydb.StoreService]{"identity", opened, err("identity")},
		Wallet:    fakeManager[*walletdb.StoreService]{"wallet", opened, err("wallet")},
		KeyStore:  fakeManager[*keystoredb.StoreService]{"key", opened, err("key")},
		Endorser:  fakeManager[*endorserdb.StoreService]{"endorser", opened, err("endorser")},
	}
}

var _ identity.IdentityStoreServiceManager = fakeManager[*identitydb.StoreService]{}

// TestOpenAllStores checks that the opener opens every store of every TMS, in dependency order,
// and reports every store that fails instead of stopping at the first.
func TestOpenAllStores(t *testing.T) {
	configs := fakeLister{configs: []*ftsconfig.Configuration{
		ftsconfig.NewConfiguration(nil, "", token.TMSID{Network: "n", Channel: "c", Namespace: "ns1"}),
		ftsconfig.NewConfiguration(nil, "", token.TMSID{Network: "n", Channel: "c", Namespace: "ns2"}),
	}}

	t.Run("opens every store of every TMS", func(t *testing.T) {
		var opened []string
		require.NoError(t, openAllStores(configs, false, newFakeStores(&opened, "")))
		assert.Equal(t, []string{
			"token ns1", "token lock ns1", "owner transaction ns1", "audit transaction ns1", "identity ns1", "wallet ns1", "key ns1", "endorser ns1",
			"token ns2", "token lock ns2", "owner transaction ns2", "audit transaction ns2", "identity ns2", "wallet ns2", "key ns2", "endorser ns2",
		}, opened)
	})

	t.Run("reports every failing store", func(t *testing.T) {
		var opened []string
		err := openAllStores(configs, false, newFakeStores(&opened, "wallet"))
		require.Error(t, err)
		assert.Len(t, opened, 16, "a failing store must not stop the others")
		assert.Contains(t, err.Error(), "failed to open the wallet store of")
		assert.Contains(t, err.Error(), "ns1")
		assert.Contains(t, err.Error(), "ns2")
	})

	t.Run("skips an external schema", func(t *testing.T) {
		var opened []string
		require.NoError(t, openAllStores(configs, true, newFakeStores(&opened, "token")))
		assert.Empty(t, opened)
	})

	t.Run("reports a failure to list the TMSs", func(t *testing.T) {
		var opened []string
		err := openAllStores(fakeLister{err: errors.New("bad config")}, false, newFakeStores(&opened, ""))
		require.ErrorContains(t, err, "bad config")
		assert.Empty(t, opened)
	})
}
