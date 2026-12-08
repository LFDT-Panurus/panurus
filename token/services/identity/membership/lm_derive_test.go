/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package membership_test

import (
	"context"
	"testing"

	drvmock "github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/identity/membership/mock"
	tdriver "github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/membership"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// derivingKeyManager is a key manager that can derive signers.
type derivingKeyManager struct {
	*mock.KeyManager
	signer tdriver.Signer
	err    error
	raw    []byte
	ai     []byte
}

func (d *derivingKeyManager) DeriveSigner(_ context.Context, raw []byte, auditInfo []byte) (tdriver.Signer, error) {
	d.raw, d.ai = raw, auditInfo

	return d.signer, d.err
}

func TestTypedSignerDeserializer_DeriveSigner(t *testing.T) {
	t.Run("key manager without derivation", func(t *testing.T) {
		d := &membership.TypedSignerDeserializer{KeyManager: &mock.KeyManager{}}
		_, err := d.DeriveSigner(t.Context(), 1001, []byte("id"), []byte("ai"))
		require.ErrorContains(t, err, "cannot derive signers")
	})
	t.Run("forwards to the key manager", func(t *testing.T) {
		signer := &drvmock.Signer{}
		km := &derivingKeyManager{KeyManager: &mock.KeyManager{}, signer: signer}
		d := &membership.TypedSignerDeserializer{KeyManager: km}
		got, err := d.DeriveSigner(t.Context(), 1001, []byte("id"), []byte("ai"))
		require.NoError(t, err)
		require.Same(t, signer, got)
		require.Equal(t, []byte("id"), km.raw)
		require.Equal(t, []byte("ai"), km.ai)
	})
	t.Run("propagates the key manager error", func(t *testing.T) {
		km := &derivingKeyManager{KeyManager: &mock.KeyManager{}, err: errors.New("boom")}
		d := &membership.TypedSignerDeserializer{KeyManager: km}
		_, err := d.DeriveSigner(t.Context(), 1001, []byte("id"), []byte("ai"))
		require.ErrorContains(t, err, "boom")
	})
}
