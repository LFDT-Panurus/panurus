//go:build ignore

/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// generate builds db.sqlite of each release directory from its schema.sql and data.sql:
//
//	go run generate.go v0.21.0 v0.29.0
//
// schema.sql is what the release's stores ran to create their tables, see generate.sh.
package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	_ "modernc.org/sqlite"
)

func main() {
	for _, release := range os.Args[1:] {
		if err := generate(release); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", release, err)
			os.Exit(1)
		}
	}
}

func generate(release string) error {
	path := filepath.Join(release, "db.sqlite")
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	for _, script := range []string{"schema.sql", "data.sql"} {
		raw, err := os.ReadFile(filepath.Join(release, script))
		if err != nil {
			return err
		}
		if _, err := db.Exec(string(raw)); err != nil {
			return errors.Wrap(err, script)
		}
	}
	// Leave a single file: no write-ahead log is needed to read it.
	_, err = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")

	return err
}
