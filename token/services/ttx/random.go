/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ttx

import (
	"crypto/rand"
	"io"
	"sync/atomic"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

const (
	// NonceSize is the default NonceSize
	NonceSize = 24
	// maxNonceSize is the longest transaction nonce accepted from a peer.
	// The nonce is otherwise unchecked, so a peer could use it to carry arbitrary bytes.
	maxNonceSize = 64
)

// maxNonceSizeOverride, when positive, overrides maxNonceSize in tests so they can
// check that the ack stays safe without this cap.
var maxNonceSizeOverride atomic.Int64

func currentMaxNonceSize() int {
	if v := maxNonceSizeOverride.Load(); v > 0 {
		return int(v)
	}

	return maxNonceSize
}

// GetRandomBytes returns length random bytes, guaranteeing the buffer is fully filled
func GetRandomBytes(length int) ([]byte, error) {
	if length < 0 {
		return nil, errors.Errorf("invalid random bytes length [%d]", length)
	}
	key := make([]byte, length)

	// Ensure the buffer is completely filled
	_, err := io.ReadFull(rand.Reader, key)
	if err != nil {
		return nil, errors.Wrap(err, "error getting random bytes")
	}

	return key, nil
}

// GetRandomNonce returns a random byte array of length NonceSize
func GetRandomNonce() ([]byte, error) {
	return GetRandomBytes(NonceSize)
}
