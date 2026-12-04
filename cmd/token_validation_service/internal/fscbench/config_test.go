/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fscbench

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func TestGenerateConfig(t *testing.T) {
	t.Parallel()

	// A path with a space checks that the templates quote paths.
	root := filepath.Join(t.TempDir(), "with space")
	require.NoError(t, GenerateConfig(root))

	dir := filepath.Join(root, "fsc", "nodes", nodeName+".0")
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")

	_, err := tls.LoadX509KeyPair(cert, key)
	require.NoError(t, err)

	cc, err := readClientConfig(filepath.Join(dir, "client-config.yaml"))
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:8099", cc.Address)
	require.Equal(t, cert, cc.SignerConfig.IdentityPath)
	require.Equal(t, key, cc.SignerConfig.KeyPath)

	raw, err := os.ReadFile(filepath.Join(dir, "core.yaml"))
	require.NoError(t, err)
	var core struct {
		FSC struct {
			ID       string
			Identity struct{ Cert, Key struct{ File string } }
			View     struct{ Remote struct{ Clients []string } }
			GRPC     struct{ Address string }
			P2P      struct{ Type string }
		}
	}
	require.NoError(t, yaml.Unmarshal(raw, &core))
	require.Equal(t, nodeName, core.FSC.ID)
	require.Equal(t, cert, core.FSC.Identity.Cert.File)
	require.Equal(t, key, core.FSC.Identity.Key.File)
	require.Equal(t, []string{cert}, core.FSC.View.Remote.Clients)
	require.Equal(t, "0.0.0.0:8099", core.FSC.GRPC.Address)
	require.Equal(t, "websocket", core.FSC.P2P.Type)
}

func TestReadClientConfigInvalid(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, err := readClientConfig(filepath.Join(dir, "missing.yaml"))
	require.Error(t, err)

	for name, content := range map[string]string{
		"empty":      "",
		"incomplete": "address: 127.0.0.1:1\n",
		"garbage":    "{{{",
	} {
		p := filepath.Join(dir, name+".yaml")
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		_, err := readClientConfig(p)
		require.Error(t, err, name)
	}
}

func TestGenerateConfigCertValidity(t *testing.T) {
	t.Parallel()

	certPEM, _, err := newMaterial()
	require.NoError(t, err)
	cert, err := parseCert(certPEM)
	require.NoError(t, err)
	require.Greater(t, cert.NotAfter.Sub(cert.NotBefore).Hours(), float64(365*24))
}

func parseCert(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, errors.New("no PEM block")
	}

	return x509.ParseCertificate(block.Bytes)
}
