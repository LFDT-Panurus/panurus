/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package bench

import (
	"path"
	"testing"

	"github.com/LFDT-Panurus/panurus/cmd/token_validation_service/internal/fscbench"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/benchmark/flags"
)

var numConn = flags.IntSlice("numConn", []int{1, 2, 4, 8}, "Number of grpc client connections - may be a comma-separated list")

// BenchmarkAPIGRPC exercises the ViewAPI via grpc client.
// The proof is pre-computed and embedded in the workload params so every
// gRPC request carries it.
func BenchmarkAPIGRPC(b *testing.B) {
	testdataPath := b.TempDir()
	nodeConfPath := path.Join(testdataPath, "fsc", "nodes", "test-node.0")
	clientConfPath := path.Join(nodeConfPath, "client-config.yaml")

	err := fscbench.GenerateConfig(testdataPath)
	require.NoError(b, err)

	n, err := SetupNodeP2P(nodeConfPath, fscbench.NamedFactory{
		Name:    "token-validation-service",
		Factory: &TokenValidationServiceViewFactory{},
	})

	require.NoError(b, err)

	defer func() { _ = n.Stop(b.Context()) }()

	paramsSlice, err := NewTokenValidationParamsSlice(*TestRoot)
	require.NoError(b, err)

	wl := fscbench.Workload{
		Name:    "token-validation-service",
		Factory: &TokenValidationServiceViewFactory{},
		Params:  paramsSlice[0],
	}

	fscbench.RunAPIGRPCBenchmark(b, wl, clientConfPath, *numConn)
}
