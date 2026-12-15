/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package evm

import (
	"bytes"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"

	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/client"
	"github.com/LFDT-Panurus/panurus/x/token/services/network/evm/eip712"
)

// privateKeyLength is the byte length of a secp256k1 private-key scalar.
const privateKeyLength = 32

// maxKeyFileBytes bounds how much data loadKey reads from a keystore file so a misconfigured or
// swapped large file cannot exhaust memory on every signing operation.
const maxKeyFileBytes = 4096

// warnedPermissiveKey tracks keystore paths that have already logged an overly-permissive mode
// warning so on-demand per-signature loading does not flood logs on every transaction.
var warnedPermissiveKey sync.Map

// loadKey reads a secp256k1 private key from a file holding its hex-encoded scalar, optionally
// 0x-prefixed and with surrounding whitespace, which is the format foundry and the common EVM dev
// tooling emit.
//
// Encrypted keystores are deliberately not supported here: this is the key material an operator
// provisions for a node, and adding a passphrase path without somewhere safe to source the passphrase
// from would be security theatre. Production custody (HSM, rotation) is called out as deployment work
// in the design, and the signer is an interface, so a custody-backed implementation can replace this
// without touching the driver.
func loadKey(path string) (*secp256k1.PrivateKey, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("evm keystore: empty key path")
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, errors.Wrapf(err, "evm keystore: failed to read the key at [%s]", path)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, errors.Wrapf(err, "evm keystore: failed to stat the key at [%s]", path)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Errorf("evm keystore: key path [%s] is not a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if _, alreadyWarned := warnedPermissiveKey.LoadOrStore(filepath.Clean(path), struct{}{}); !alreadyWarned {
			logger.Warnf("evm keystore: key file [%s] has overly permissive mode %04o; restrict to 0600", path, info.Mode().Perm())
		}
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxKeyFileBytes+1))
	if err != nil {
		return nil, errors.Wrapf(err, "evm keystore: failed to read the key at [%s]", path)
	}
	defer clear(raw)
	if len(raw) > maxKeyFileBytes {
		return nil, errors.Errorf("evm keystore: key file at [%s] exceeds %d byte limit", path, maxKeyFileBytes)
	}

	scalar, err := decodeKeyScalar(raw)
	if err != nil {
		return nil, errors.Wrapf(err, "evm keystore: invalid key material at [%s]", path)
	}
	defer clear(scalar)

	key, err := eip712.DecodePrivateKeyScalar(scalar)
	if err != nil {
		return nil, errors.Wrapf(err, "evm keystore: the key at [%s] is invalid: %v", path, err)
	}

	return key, nil
}

// LoadKeyForAddress loads a key and checks it derives the expected address, so a configuration that
// pairs the wrong key with an address fails at startup rather than by producing signatures nobody
// accepts. An empty expected address skips the check.
func LoadKeyForAddress(path, expected string) (*secp256k1.PrivateKey, error) {
	key, err := loadKey(path)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(expected) == "" {
		return key, nil
	}

	want, err := client.HexToAddress(expected)
	if err != nil {
		key.Zero()

		return nil, errors.Wrapf(err, "evm keystore: invalid expected address [%s]", expected)
	}
	if got := eip712.PubKeyToAddress(key.PubKey()); got != want {
		key.Zero()

		return nil, errors.Errorf(
			"evm keystore: the key at [%s] derives address %s, configuration says %s", path, got, want)
	}

	return key, nil
}

// decodeKeyScalar parses the hex scalar in place from raw bytes (tolerating a 0x prefix and
// surrounding whitespace) without allocating an immutable Go string copy of the private key.
func decodeKeyScalar(raw []byte) ([]byte, error) {
	b := bytes.TrimSpace(raw)
	b = bytes.TrimPrefix(b, []byte("0x"))
	b = bytes.TrimPrefix(b, []byte("0X"))
	if len(b) != hex.EncodedLen(privateKeyLength) {
		if len(b)%2 != 0 {
			return nil, errors.New("key must be hex encoded: odd length hex string")
		}

		return nil, errors.Errorf("key must be %d bytes, got %d", privateKeyLength, len(b)/2)
	}

	scalar := make([]byte, privateKeyLength)
	if _, err := hex.Decode(scalar, b); err != nil {
		clear(scalar)

		return nil, errors.Wrap(err, "key must be hex encoded")
	}

	return scalar, nil
}
