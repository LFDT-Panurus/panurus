/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/
package bench

import (
	"path"
	"testing"

	"github.com/LFDT-Panurus/panurus/cmd/token_validation_service/internal/fscbench"
	viewregistry "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/viewservice"
	"github.com/stretchr/testify/require"
)

func BenchmarkAPI(b *testing.B) {
	testdataPath := b.TempDir()
	nodeConfPath := path.Join(testdataPath, "fsc", "nodes", "test-node.0")

	err := fscbench.GenerateConfig(testdataPath)
	require.NoError(b, err)

	n, err := SetupNodeP2P(nodeConfPath, fscbench.NamedFactory{
		Name:    "token-validation-service",
		Factory: &TokenValidationServiceViewFactory{},
	})

	require.NoError(b, err)

	defer func() { _ = n.Stop(b.Context()) }()

	vm, err := viewregistry.GetManager(n)
	require.NoError(b, err)

	paramsSlice, err := NewTokenValidationParamsSlice(*TestRoot)
	require.NoError(b, err)

	wl := fscbench.Workload{
		Name:    "token-validation-service",
		Factory: &TokenValidationServiceViewFactory{},
		Params:  paramsSlice[0],
	}

	b.ResetTimer()
	fscbench.RunAPIBenchmark(b, vm, wl)
}
