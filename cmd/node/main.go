/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"github.com/LFDT-Panurus/panurus/integration/token/common/sdk/chaguardlog"
	"github.com/LFDT-Panurus/panurus/integration/token/fungible/sdk/party"
	fscnode "github.com/hyperledger-labs/fabric-smart-client/node"
	"github.com/hyperledger-labs/fabric-smart-client/node/cli"
)

func main() {
	n := fscnode.NewFromConfPath("")
	if err := n.InstallSDK(party.NewFrom(chaguardlog.NewSDK(n))); err != nil {
		panic(err)
	}
	cli.Execute(n, func() error {
		return nil
	})
}
