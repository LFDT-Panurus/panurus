/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"os"
	"path/filepath"

	"github.com/LFDT-Panurus/panurus/integration/token/common/sdk/chaguardlog"
	"github.com/LFDT-Panurus/panurus/integration/token/fungible/sdk/party"
	fscnode "github.com/hyperledger-labs/fabric-smart-client/node"
	"github.com/hyperledger-labs/fabric-smart-client/node/cli"
	"github.com/spf13/cobra"
)

func main() {
	n, err := fscnode.New("")
	if err != nil {
		panic(err)
	}
	if err := n.InstallSDK(party.NewFrom(chaguardlog.NewSDK(n))); err != nil {
		panic(err)
	}
	// This is cli.Execute with the Panurus build info added to `version`.
	cmds := cli.Commands(n, func() error {
		return nil
	})
	if err := withPanurusVersion(cmds); err != nil {
		panic(err)
	}
	root := &cobra.Command{Use: filepath.Base(os.Args[0])}
	root.AddCommand(cmds...)
	if err := root.Execute(); err != nil {
		os.Exit(cli.ExitCode(err))
	}
}
