/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package deserializer

import (
	"context"
	"testing"

	drvmock "github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	idriver "github.com/LFDT-Panurus/panurus/token/services/identity/driver"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// plainSignerDeserializer cannot derive signers.
type plainSignerDeserializer struct{}

func (plainSignerDeserializer) DeserializeSigner(context.Context, idriver.IdentityType, []byte) (driver.Signer, error) {
	return nil, errors.New("no signer")
}

// derivingSignerDeserializer derives signers.
type derivingSignerDeserializer struct {
	plainSignerDeserializer
	signer driver.Signer
	err    error
	raw    []byte
}

func (d *derivingSignerDeserializer) DeriveSigner(_ context.Context, _ idriver.IdentityType, raw []byte, _ []byte) (driver.Signer, error) {
	d.raw = raw

	return d.signer, d.err
}

// testNymType is the identity type used by the derivation tests.
const testNymType = 1001

func TestTypedSignerDeserializerMultiplex_DeriveSigner(t *testing.T) {
	id, err := identity.WrapWithType(testNymType, []byte("raw"))
	require.NoError(t, err)

	t.Run("not a typed identity", func(t *testing.T) {
		_, err := NewTypedSignerDeserializerMultiplex().DeriveSigner(t.Context(), []byte("garbage"), nil)
		require.Error(t, err)
	})
	t.Run("no deserializer for the type", func(t *testing.T) {
		_, err := NewTypedSignerDeserializerMultiplex().DeriveSigner(t.Context(), id, nil)
		require.ErrorContains(t, err, "no deserializer derives signers")
	})
	t.Run("skips deserializers that cannot derive and those that fail", func(t *testing.T) {
		signer := &drvmock.Signer{}
		failing := &derivingSignerDeserializer{err: errors.New("not mine")}
		ok := &derivingSignerDeserializer{signer: signer}
		m := NewTypedSignerDeserializerMultiplex()
		m.AddTypedSignerDeserializer(testNymType, plainSignerDeserializer{})
		m.AddTypedSignerDeserializer(testNymType, failing)
		m.AddTypedSignerDeserializer(testNymType, ok)
		got, err := m.DeriveSigner(t.Context(), id, []byte("ai"))
		require.NoError(t, err)
		require.Same(t, signer, got)
		require.Equal(t, []byte("raw"), ok.raw)
	})
	t.Run("all fail", func(t *testing.T) {
		m := NewTypedSignerDeserializerMultiplex()
		m.AddTypedSignerDeserializer(testNymType, &derivingSignerDeserializer{err: errors.New("not mine")})
		_, err := m.DeriveSigner(t.Context(), id, nil)
		require.ErrorContains(t, err, "not mine")
	})
}
