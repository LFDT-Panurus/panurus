/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package identity_test

import (
	"context"
	"testing"

	drvmock "github.com/LFDT-Panurus/panurus/internal/mock/token/driver/mock"
	idmock "github.com/LFDT-Panurus/panurus/internal/mock/token/services/identity/mock"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/require"
)

// derivingDeserializer is a signer deserializer that derives signers.
type derivingDeserializer struct {
	*idmock.Deserializer
	signer driver.Signer
	err    error
}

func (d *derivingDeserializer) DeriveSigner(context.Context, []byte, []byte) (driver.Signer, error) {
	return d.signer, d.err
}

func newDeriveTestProvider(des identity.Deserializer) *identity.Provider {
	return identity.NewProvider(logging.MustGetLogger(), &idmock.Storage{}, des, &idmock.NetworkBinderService{}, &idmock.EnrollmentIDUnmarshaler{}, nil)
}

func TestProvider_DeriveSigner(t *testing.T) {
	id := driver.Identity("combined")
	ctx := t.Context()

	_, err := newDeriveTestProvider(&idmock.Deserializer{}).DeriveSigner(ctx, id, []byte("ai"))
	require.ErrorContains(t, err, "not supported")

	signer := &drvmock.Signer{}
	p := newDeriveTestProvider(&derivingDeserializer{Deserializer: &idmock.Deserializer{}, signer: signer})
	got, err := p.DeriveSigner(ctx, id, []byte("ai"))
	require.NoError(t, err)
	require.Same(t, signer, got)
	// a derived signer is not registered
	me, err := p.IsMe(ctx, id)
	require.NoError(t, err)
	require.False(t, me)

	_, err = newDeriveTestProvider(&derivingDeserializer{Deserializer: &idmock.Deserializer{}, err: errors.New("boom")}).DeriveSigner(ctx, id, nil)
	require.ErrorContains(t, err, "boom")

	_, err = newDeriveTestProvider(&derivingDeserializer{Deserializer: &idmock.Deserializer{}}).DeriveSigner(ctx, id, nil)
	require.ErrorContains(t, err, "no signer derived")
}
