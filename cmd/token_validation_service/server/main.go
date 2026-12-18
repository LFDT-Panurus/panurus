/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path"

	bench "github.com/LFDT-Panurus/panurus/cmd/token_validation_service"

	"github.com/LFDT-Panurus/panurus/cmd/token_validation_service/internal/fscbench"
)

func main() {
	testdataPath := "./out/testdata" // for local debugging you can set testdataPath := "out/testdata"
	nodeConfPath := path.Join(testdataPath, "fsc", "nodes", "test-node.0")

	// we generate our testdata
	err := fscbench.GenerateConfig(testdataPath)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Failed to generate config: %v\n", err)
		os.Exit(1)
	}

	// create server
	n, err := bench.SetupNodeP2P(nodeConfPath, bench.NamedFactory{
		Name:    "token-validation-service",
		Factory: &bench.TokenValidationServiceViewFactory{},
	})
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Failed to setup node: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Running fscnode %v\n", n.ID())

	// Wait on OS terminate signal.
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	<-ch

	if err := n.Stop(context.Background()); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Failed to stop node: %v\n", err)
	}

	// cleanup generated data
	if err := os.RemoveAll(testdataPath); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Failed to remove [%s]: %v\n", testdataPath, err)
	}
}
