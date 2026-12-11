/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package crypto

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// allowedPEMTypes defines the valid PEM block types we accept.
var allowedPEMTypes = []string{
	"CERTIFICATE",
	"PRIVATE KEY",
	"RSA PRIVATE KEY",
	"EC PRIVATE KEY",
	"PUBLIC KEY",
}

func readFile(file string) ([]byte, error) {
	fileCont, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.Wrapf(err, "could not read file %s", file)
	}

	return fileCont, nil
}

func readPemFile(file string) ([]byte, error) {
	bytes, err := readFile(file)
	if err != nil {
		return nil, errors.Wrapf(err, "reading from file %s failed", file)
	}

	b, _ := pem.Decode(bytes)
	if b == nil {
		return nil, errors.Errorf("no pem content for file %s", file)
	}

	// Also check that the type is what we expect (cert vs key..)
	if !slices.Contains(allowedPEMTypes, b.Type) {
		return nil, errors.Errorf("unexpected PEM block type %q in file %s", b.Type, file)
	}

	return bytes, nil
}

func getPemMaterialFromDir(dir string) ([][]byte, error) {
	_, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return nil, err
	}

	content := make([][]byte, 0)
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, errors.Wrapf(err, "could not read directory %s", dir)
	}

	for _, f := range files {
		fullName := filepath.Join(dir, f.Name())
		f, err := os.Stat(fullName)
		if err != nil {
			continue
		}
		if f.IsDir() {
			continue
		}
		item, err := readPemFile(fullName)
		if err != nil {
			continue
		}
		content = append(content, item)
	}

	return content, nil
}

func PemDecodeCert(pemBytes []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("bytes are not PEM encoded")
	}

	switch block.Type {
	case "CERTIFICATE":
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.WithMessagef(err, "pem bytes are not cert encoded ")
		}

		return cert, nil
	default:
		return nil, errors.Errorf("bad type %s, expected 'CERTIFICATE'", block.Type)
	}
}
