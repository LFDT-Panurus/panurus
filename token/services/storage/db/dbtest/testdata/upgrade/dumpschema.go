//go:build ignore

/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// dumpschema writes the schema scripts that the SQL stores of a release run to create their tables,
// one file per store, for the table prefix "legacy" and the TMS [n, c, ns]:
//
//	go run ./zz_gen <output directory>
//
// generate.sh copies it into a checkout of the release, since it uses the API of that release.
// It does not compile against the current tree.
package main

import (
	"fmt"
	"os"

	common "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/sqlite"
	cache2 "github.com/LFDT-Panurus/panurus/token/services/utils/cache"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"
)

func main() {
	tables, err := common.GetTableNames("legacy", "n", "c", "ns")
	check(err)
	audit, err := common.GetTableNames("legacy", "n", "c", "ns", "aud")
	check(err)
	ci := sqlite.NewConditionInterpreter()
	pi := sqlite.NewPaginationInterpreter()

	tok, err := common.NewTokenStoreWithNotifier(nil, nil, tables, ci, nil)
	check(err)
	lock, err := common.NewTokenLockStore(nil, nil, tables, ci, &fscSqlite.ErrorMapper{})
	check(err)
	own, err := common.NewOwnerTransactionStore(nil, nil, tables, ci, pi)
	check(err)
	aud, err := common.NewAuditTransactionStore(nil, nil, audit, ci, pi)
	check(err)
	id, err := common.NewIdentityStore(nil, nil, tables, cache2.NewNoCache[bool](), cache2.NewNoCache[[]byte](), ci, &fscSqlite.ErrorMapper{})
	check(err)
	wal, err := common.NewWalletStore(nil, nil, tables, ci)
	check(err)
	ks, err := common.NewKeystoreStore(nil, nil, tables, ci, &fscSqlite.ErrorMapper{})
	check(err)
	end, err := common.NewEndorserStore(nil, nil, tables, ci, pi)
	check(err)

	// A table comes after the tables it references.
	for _, s := range []struct{ name, sql string }{
		{"01-tokens", tok.GetSchema()},
		{"02-token-locks", lock.GetSchema()},
		{"03-owner-transactions", own.GetSchema()},
		{"04-audit-transactions", aud.GetSchema()},
		{"05-identity", id.GetSchema()},
		{"06-wallet", wal.GetSchema()},
		{"07-keystore", ks.GetSchema()},
		{"08-endorser", end.GetSchema()},
	} {
		check(os.WriteFile(os.Args[1]+"/"+s.name+".sql", []byte(s.sql), 0o644))
	}
	fmt.Println("done")
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
