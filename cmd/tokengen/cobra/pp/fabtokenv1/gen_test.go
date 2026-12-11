/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabtokenv1

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	setupv1 "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto/x509test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCmd tests the Cmd function.
func TestCmd(t *testing.T) {
	cmd := Cmd()
	assert.NotNil(t, cmd)

	t.Run("x509_owner_flags", func(t *testing.T) {
		for _, name := range []string{"x509-owner-roots", "x509-owner-intermediates", "x509-owner-crls"} {
			f := cmd.Flags().Lookup(name)
			require.NotNil(t, f, name)
			assert.Empty(t, f.Shorthand, name)
			assert.Equal(t, "stringArray", f.Value.Type(), name)
		}
	})

	t.Run("x509_owner_flags_keep_commas", func(t *testing.T) {
		defer func() { X509OwnerRoots, X509OwnerIntermediates, x509OwnerCRLs = nil, nil, nil }()
		require.NoError(t, cmd.ParseFlags([]string{
			"--x509-owner-roots", "/certs/org1,prod/ca.pem", "--x509-owner-roots", "/certs/org2",
			"--x509-owner-intermediates", "/certs/a,b",
			"--x509-owner-crls", "/crls/a,b.pem",
		}))
		assert.Equal(t, []string{"/certs/org1,prod/ca.pem", "/certs/org2"}, X509OwnerRoots)
		assert.Equal(t, []string{"/certs/a,b"}, X509OwnerIntermediates)
		assert.Equal(t, []string{"/crls/a,b.pem"}, x509OwnerCRLs)
	})

	t.Run("trailing_args", func(t *testing.T) {
		cmd.SetArgs([]string{"extra"})
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "trailing args detected")
	})
}

// TestGen tests the Gen function.
func TestGen(t *testing.T) {
	tempDir := t.TempDir()

	t.Run("success_no_issuers", func(t *testing.T) {
		args := &GeneratorArgs{
			OutputDir: tempDir,
		}
		raw, err := Gen(args)
		require.NoError(t, err)
		assert.NotNil(t, raw)
		assert.FileExists(t, filepath.Join(tempDir, "fabtoken1_pp.json"))
	})

	t.Run("success_with_version", func(t *testing.T) {
		args := &GeneratorArgs{
			OutputDir: tempDir,
			Version:   2,
		}
		raw, err := Gen(args)
		require.NoError(t, err)
		assert.NotNil(t, raw)
		assert.FileExists(t, filepath.Join(tempDir, "fabtoken2_pp.json"))
	})

	t.Run("fail_setup_issuers", func(t *testing.T) {
		args := &GeneratorArgs{
			OutputDir: tempDir,
			Issuers:   []string{"nonexistent"},
		}
		raw, err := Gen(args)
		require.Error(t, err)
		assert.Nil(t, raw)
	})

	t.Run("success_full", func(t *testing.T) {
		// Create dummy cert
		certDir := filepath.Join(tempDir, "cert")
		err := os.MkdirAll(filepath.Join(certDir, "signcerts"), 0750)
		require.NoError(t, err)
		err = os.WriteFile(filepath.Join(certDir, "signcerts", "cert.crt"), generateFabTestCertificate(t), 0644)
		require.NoError(t, err)

		extraFile := filepath.Join(tempDir, "extra.txt")
		err = os.WriteFile(extraFile, []byte("extra content"), 0644)
		require.NoError(t, err)

		args := &GeneratorArgs{
			OutputDir: tempDir,
			Issuers:   []string{certDir},
			Auditors:  []string{certDir},
			Extras:    []string{"key=" + extraFile},
		}
		raw, err := Gen(args)
		require.NoError(t, err)
		assert.NotNil(t, raw)
	})

	t.Run("success_cc", func(t *testing.T) {
		args := &GeneratorArgs{
			OutputDir:         tempDir,
			GenerateCCPackage: true,
		}
		raw, err := Gen(args)
		require.NoError(t, err)
		assert.NotNil(t, raw)
	})
}

// TestGenIgnoresGlobals tests that Gen reads Version and Extras from its arguments, not from the package globals.
func TestGenIgnoresGlobals(t *testing.T) {
	dir := t.TempDir()
	extraFile := filepath.Join(dir, "extra.txt")
	require.NoError(t, os.WriteFile(extraFile, []byte("extra content"), 0600))

	oldVersion, oldExtras := Version, Extras
	defer func() { Version, Extras = oldVersion, oldExtras }()
	Version = 7
	Extras = []string{"stale=" + filepath.Join(dir, "missing")}

	t.Run("args_values", func(t *testing.T) {
		out := t.TempDir()
		raw, err := Gen(&GeneratorArgs{
			OutputDir: out,
			Version:   2,
			Extras:    []string{"key=" + extraFile},
		})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(out, "fabtoken2_pp.json"))
		assert.NoFileExists(t, filepath.Join(out, "fabtoken7_pp.json"))
		pp, err := setupv1.NewPublicParamsFromBytes(raw, setupv1.FabTokenDriverName, 2)
		require.NoError(t, err)
		assert.Equal(t, driver.Extras{"key": []byte("extra content")}, pp.ExtraData)
	})

	t.Run("zero_args", func(t *testing.T) {
		out := t.TempDir()
		raw, err := Gen(&GeneratorArgs{OutputDir: out})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(out, "fabtoken1_pp.json"))
		pp, err := setupv1.NewPublicParamsFromBytes(raw, setupv1.FabTokenDriverName, setupv1.ProtocolV1)
		require.NoError(t, err)
		assert.Empty(t, pp.ExtraData)
	})
}

// TestGenX509OwnerCertificates tests that Gen loads, validates, and stores the x509 owner CA certificates.
func TestGenX509OwnerCertificates(t *testing.T) {
	root := x509test.NewTestCertificate(t, x509test.NewTestCATemplate("root"), nil)
	inter := x509test.NewTestCertificate(t, x509test.NewTestCATemplate("inter"), root)
	leaf := x509test.NewTestCertificate(t, x509test.NewTestLeafTemplate("leaf"), root)
	crl := x509test.NewTestCRL(t, root, 1, time.Time{}, time.Time{}, leaf.Cert)

	dir := t.TempDir()
	write := func(name string, content []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0750))
		require.NoError(t, os.WriteFile(path, content, 0600))

		return path
	}
	write(filepath.Join("msp", "cacerts", "root.pem"), root.PEM)
	write(filepath.Join("msp", "intermediatecerts", "inter.pem"), inter.PEM)
	write(filepath.Join("msp", "crls", "crl.pem"), crl)
	interFile := write("inter.pem", inter.PEM)
	crlFile := write("crl.pem", crl)
	leafFile := write("leaf.pem", leaf.PEM)

	t.Run("success_msp_dirs", func(t *testing.T) {
		out := t.TempDir()
		raw, err := Gen(&GeneratorArgs{
			OutputDir:              out,
			X509OwnerRoots:         []string{filepath.Join(dir, "msp", "cacerts")},
			X509OwnerIntermediates: []string{filepath.Join(dir, "msp", "intermediatecerts")},
			X509OwnerCRLs:          []string{filepath.Join(dir, "msp", "crls")},
		})
		require.NoError(t, err)
		pp, err := setupv1.NewPublicParamsFromBytes(raw, setupv1.FabTokenDriverName, setupv1.ProtocolV1)
		require.NoError(t, err)
		assert.Equal(t, [][]byte{root.PEM}, pp.X509OwnerRoots)
		assert.Equal(t, [][]byte{inter.PEM}, pp.X509OwnerIntermediates)
		assert.Equal(t, [][]byte{crl}, pp.X509OwnerCRLs)
		stored, err := os.ReadFile(filepath.Join(out, "fabtoken1_pp.json"))
		require.NoError(t, err)
		assert.Equal(t, raw, stored)
	})

	t.Run("success_files", func(t *testing.T) {
		raw, err := Gen(&GeneratorArgs{
			OutputDir:              t.TempDir(),
			X509OwnerRoots:         []string{filepath.Join(dir, "msp", "cacerts", "root.pem")},
			X509OwnerIntermediates: []string{interFile},
			X509OwnerCRLs:          []string{crlFile},
		})
		require.NoError(t, err)
		pp, err := setupv1.NewPublicParamsFromBytes(raw, setupv1.FabTokenDriverName, setupv1.ProtocolV1)
		require.NoError(t, err)
		assert.Equal(t, [][]byte{root.PEM}, pp.X509OwnerRoots)
		assert.Equal(t, [][]byte{inter.PEM}, pp.X509OwnerIntermediates)
		assert.Equal(t, [][]byte{crl}, pp.X509OwnerCRLs)
	})

	t.Run("fail_missing_roots", func(t *testing.T) {
		_, err := Gen(&GeneratorArgs{
			OutputDir:      t.TempDir(),
			X509OwnerRoots: []string{filepath.Join(dir, "missing")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed loading x509 owner roots")
	})

	t.Run("fail_missing_intermediates", func(t *testing.T) {
		_, err := Gen(&GeneratorArgs{
			OutputDir:              t.TempDir(),
			X509OwnerRoots:         []string{filepath.Join(dir, "msp", "cacerts")},
			X509OwnerIntermediates: []string{filepath.Join(dir, "missing")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed loading x509 owner intermediates")
	})

	t.Run("fail_validate_leaf_as_root", func(t *testing.T) {
		out := t.TempDir()
		_, err := Gen(&GeneratorArgs{
			OutputDir:      out,
			X509OwnerRoots: []string{leafFile},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to validate public parameters")
		assert.NoFileExists(t, filepath.Join(out, "fabtoken1_pp.json"))
	})

	t.Run("fail_validate_intermediates_without_roots", func(t *testing.T) {
		out := t.TempDir()
		_, err := Gen(&GeneratorArgs{
			OutputDir:              out,
			X509OwnerIntermediates: []string{interFile},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to validate public parameters")
		assert.NoFileExists(t, filepath.Join(out, "fabtoken1_pp.json"))
	})

	t.Run("fail_missing_crls", func(t *testing.T) {
		_, err := Gen(&GeneratorArgs{
			OutputDir:      t.TempDir(),
			X509OwnerRoots: []string{filepath.Join(dir, "msp", "cacerts")},
			X509OwnerCRLs:  []string{filepath.Join(dir, "missing")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed loading x509 owner CRLs")
	})

	t.Run("fail_validate_crls_without_roots", func(t *testing.T) {
		out := t.TempDir()
		_, err := Gen(&GeneratorArgs{
			OutputDir:     out,
			X509OwnerCRLs: []string{crlFile},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to validate public parameters")
		assert.NoFileExists(t, filepath.Join(out, "fabtoken1_pp.json"))
	})
}

// generateFabTestCertificate generates a test certificate for FabToken tests.
func generateFabTestCertificate(t *testing.T) []byte {
	t.Helper()
	// Simple PEM certificate for testing
	return []byte("-----BEGIN CERTIFICATE-----\n" +
		"MIICQDCCAamgAwIBAgIRAM9vjgm8Ze+1zGO/xI6uiVsFADAKBggqhkjOPQQDAzBz\n" +
		"MQswCQYDVQQGEwJVUzETMBEGA1UECBMKQ2FsaWZvcm5pYTEWMBQGA1UEBxMNU2Fu\n" +
		"IEZyYW5jaXNjbzEZMBcGA1UEChMQSHlwZXJsZWRnZXIgRmFicmljMRkwFwYDVQQD\n" +
		"ExBmYWJyaWMta2Euc2VydmVyMB4XDTI2MDIyMDA3NTY0M1oXDTI3MDIyMDA3NTY0\n" +
		"M1owBzEFMEMGA1UEAxM0Y2VydGlmaWNhdGUgd2l0aCBubyBvcmdhbml6YXRpb24g\n" +
		"dW5pdCBvciBvcmdhbml6YXRpb24wWTATBgcqhkjOPQIBBggqhkjOPQMBBwNCAARL\n" +
		"B8WndVQsKgE0JWRBwj1khvVAhXWuss1/bgYnPU66gceTzsdUp54wuXBVdSa+3TYn\n" +
		"YBw5/JZVoP2JKhAH6xXFwo06MDgwDgYDVR0PAQH/BAQDAgWgMB0GA1UdJQQWMBQG\n" +
		"CCsGAQUFBwMBBggrBgEFBQcDAjAMBgNVHRMBAf8EAjAAMAoGCCqGSM49BAMDA2gA\n" +
		"MGUCMQCXz0fXfG+vY+T+I8Kj0fXfG+vY+T+I8Kj0fXfG+vY+T+I8Kj0fXfG+vY+T\n" +
		"+I8Kj0fXfG+vY+T+I8Kj0fXfG+vY+T+I8Kj0fXfG+vY+T+I8Kj0fXfG+vY+T+I8=\n" +
		"-----END CERTIFICATE-----\n")
}
