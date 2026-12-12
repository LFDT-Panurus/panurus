/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package configskis

import (
	"crypto/ecdsa"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	idemixcrypto "github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	idemixconfig "github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto/protos-go/config"
	x509crypto "github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto/x509test"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const certPath = "../../../../../token/services/identity/x509/testdata/msp/signcerts/auditor.org1.example.com-cert.pem"

// x509Raw returns a marshalled x509 config for the testdata certificate and its expected SKI.
func x509Raw(tb testing.TB) ([]byte, string) {
	tb.Helper()
	pemBytes, err := os.ReadFile(filepath.Clean(certPath))
	require.NoError(tb, err)
	block, _ := pem.Decode(pemBytes)
	require.NotNil(tb, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(tb, err)
	ecdhKey, err := cert.PublicKey.(*ecdsa.PublicKey).ECDH()
	require.NoError(tb, err)
	h := sha256.Sum256(ecdhKey.Bytes())

	raw, err := x509crypto.MarshalConfig(&x509crypto.Config{
		Version:         1,
		SigningIdentity: &x509crypto.SigningIdentityInfo{PublicSigner: pemBytes},
	})
	require.NoError(tb, err)

	return raw, hex.EncodeToString(h[:])
}

func idemixRaw(tb testing.TB, conf *idemixconfig.IdemixConfig) []byte {
	tb.Helper()
	raw, err := proto.Marshal(conf)
	require.NoError(tb, err)

	return raw
}

func TestSKIsFromConfigurationMLDSA(t *testing.T) {
	for name, params := range map[string]mldsa.Parameters{"44": mldsa.MLDSA44(), "65": mldsa.MLDSA65(), "87": mldsa.MLDSA87()} {
		t.Run(name, func(t *testing.T) {
			c := x509test.NewTestMLDSACertificate(t, params, x509test.NewTestLeafTemplate("pq"), nil)
			raw, err := x509crypto.MarshalConfig(&x509crypto.Config{
				Version:         1,
				SigningIdentity: &x509crypto.SigningIdentityInfo{PublicSigner: c.PEM},
			})
			require.NoError(t, err)
			h := sha256.Sum256(c.Signer.Public().(*mldsa.PublicKey).Bytes())

			got, err := SKIsFromConfiguration(raw)
			require.NoError(t, err)
			require.Equal(t, []string{hex.EncodeToString(h[:])}, got)
		})
	}
}

func TestSKIsFromConfiguration(t *testing.T) {
	x509raw, x509ski := x509Raw(t)
	badPEM, err := x509crypto.MarshalConfig(&x509crypto.Config{
		SigningIdentity: &x509crypto.SigningIdentityInfo{PublicSigner: []byte("not a pem")},
	})
	require.NoError(t, err)
	nonECDSA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("garbage")})
	badCert, err := x509crypto.MarshalConfig(&x509crypto.Config{
		SigningIdentity: &x509crypto.SigningIdentityInfo{PublicSigner: nonECDSA},
	})
	require.NoError(t, err)

	v1 := idemixcrypto.ProtobufProtocolVersionV1
	ski := []byte{0xde, 0xad, 0xbe, 0xef}

	tests := []struct {
		name    string
		raw     []byte
		want    []string
		wantErr string
	}{
		{name: "nil raw", raw: nil},
		{name: "empty raw", raw: []byte{}},
		{name: "x509", raw: x509raw, want: []string{x509ski}},
		{name: "x509 bad pem", raw: badPEM, wantErr: "unrecognised configuration"},
		{name: "x509 bad cert", raw: badCert, wantErr: "unrecognised configuration"},
		{
			name: "idemix with ski",
			raw:  idemixRaw(t, &idemixconfig.IdemixConfig{Version: v1, Ipk: []byte("ipk"), Signer: &idemixconfig.IdemixSignerConfig{Ski: ski}}),
			want: []string{"deadbeef"},
		},
		{
			name:    "idemix with sk and no ski",
			raw:     idemixRaw(t, &idemixconfig.IdemixConfig{Version: v1, Ipk: []byte("ipk"), Signer: &idemixconfig.IdemixSignerConfig{Sk: []byte("sk")}}),
			wantErr: "no SKI",
		},
		{
			name:    "idemix without signer",
			raw:     idemixRaw(t, &idemixconfig.IdemixConfig{Version: v1, Ipk: []byte("ipk")}),
			wantErr: "no SKI",
		},
		{
			name:    "idemix without ipk",
			raw:     idemixRaw(t, &idemixconfig.IdemixConfig{Version: v1, Signer: &idemixconfig.IdemixSignerConfig{Ski: ski}}),
			wantErr: "unrecognised configuration",
		},
		{
			name:    "idemix wrong version",
			raw:     idemixRaw(t, &idemixconfig.IdemixConfig{Version: 99, Ipk: []byte("ipk"), Signer: &idemixconfig.IdemixSignerConfig{Ski: ski}}),
			wantErr: "unrecognised configuration",
		},
		{name: "random bytes", raw: []byte{0xff, 0x01, 0x02, 0x03}, wantErr: "unrecognised configuration"},
		{name: "truncated x509", raw: x509raw[:len(x509raw)/2], wantErr: "unrecognised configuration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SKIsFromConfiguration(tt.raw)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, got)

				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// FuzzSKIsFromConfiguration checks that no input makes the parser panic.
func FuzzSKIsFromConfiguration(f *testing.F) {
	x509raw, _ := x509Raw(f)
	f.Add(x509raw)
	f.Add(x509raw[:len(x509raw)/2])
	f.Add(idemixRaw(f, &idemixconfig.IdemixConfig{
		Version: idemixcrypto.ProtobufProtocolVersionV1, Ipk: []byte("ipk"),
		Signer: &idemixconfig.IdemixSignerConfig{Ski: []byte{1, 2, 3}},
	}))
	f.Add([]byte{})
	f.Add([]byte{0xff, 0x00, 0x7f})
	f.Fuzz(func(_ *testing.T, raw []byte) {
		_, _ = SKIsFromConfiguration(raw)
	})
}
