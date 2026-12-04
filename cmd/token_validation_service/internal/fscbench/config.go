/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package fscbench is a minimal FSC node benchmark harness: node config
// generation, a gRPC view client and the benchmark loops. It is derived from
// the FSC integration/benchmark packages.
package fscbench

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"text/template"
	"time"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	grpcPort = 8099
	p2pPort  = 8100
	nodeName = "test-node"

	// certValidity is long, so that config generated once stays usable.
	certValidity = 10 * 365 * 24 * time.Hour
)

var coreTemplate = template.Must(template.New("core").Parse(`---
logging:
  spec: error
fsc:
  id: {{.Name}}
  identity:
    cert:
      file: {{printf "%q" .Cert}}
    key:
      file: {{printf "%q" .Key}}
  view:
    remote:
      enabled: true
      backends: [grpc]
      clients:
      - {{printf "%q" .Cert}}
  tls:
    enabled: true
    cert:
      file: {{printf "%q" .Cert}}
    key:
      file: {{printf "%q" .Key}}
    clientAuthRequired: false
  grpc:
    enabled: true
    address: 0.0.0.0:{{.GRPCPort}}
    tls:
      clientAuthRequired: false
  shutdown:
    drainTimeout: 5s
    teardownTimeout: 10s
  p2p:
    type: websocket
    listenAddress: /ip4/0.0.0.0/tcp/{{.P2PPort}}
    opts: {}
  kvs:
    cache:
      size: 200
  web:
    enabled: false
  tracing:
    provider: none
  metrics:
    provider: none
`))

var clientTemplate = template.Must(template.New("client").Parse(`address: 127.0.0.1:{{.GRPCPort}}
signerconfig:
  identitypath: {{printf "%q" .Cert}}
  keypath: {{printf "%q" .Key}}
`))

// GenerateConfig writes, under testdataDir/fsc/nodes/test-node.0, the
// websocket-transport config of a single FSC node with its key material,
// and the config of a client that can call its views.
func GenerateConfig(testdataDir string) error {
	dir, err := filepath.Abs(filepath.Join(testdataDir, "fsc", "nodes", nodeName+".0"))
	if err != nil {
		return errors.Wrap(err, "failed resolving node dir")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Wrap(err, "failed creating node dir")
	}

	certPEM, keyPEM, err := newMaterial()
	if err != nil {
		return err
	}
	paths := struct {
		Name, Cert, Key   string
		GRPCPort, P2PPort int
	}{nodeName, filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"), grpcPort, p2pPort}

	for p, b := range map[string][]byte{paths.Cert: certPEM, paths.Key: keyPEM} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return errors.Wrapf(err, "failed writing [%s]", p)
		}
	}
	for name, t := range map[string]*template.Template{"core.yaml": coreTemplate, "client-config.yaml": clientTemplate} {
		if err := writeTemplate(filepath.Join(dir, name), t, paths); err != nil {
			return err
		}
	}

	return nil
}

func writeTemplate(path string, t *template.Template, data any) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Wrapf(err, "failed creating [%s]", path)
	}
	if err := t.Execute(f, data); err != nil {
		_ = f.Close()

		return errors.Wrapf(err, "failed writing [%s]", path)
	}

	return errors.Wrapf(f.Close(), "failed closing [%s]", path)
}

// newMaterial returns a self-signed certificate and its PKCS#8 key. They serve
// as node identity, TLS certificate and client identity.
func newMaterial() (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed generating node key")
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed generating serial number")
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: nodeName + ".fsc.example.com"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(certValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{nodeName, nodeName + ".fsc.example.com", "localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed creating node certificate")
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed marshalling node key")
	}

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		nil
}
