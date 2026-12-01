/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package deserializer_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/deserializer"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnerEIDResolver(t *testing.T) {
	t.Run("dispatches registered typed identity", func(t *testing.T) {
		r := deserializer.NewOwnerEIDResolver()
		r.AddExtractor(driver.X509IdentityType, deserializer.OwnerEIDExtractorFunc(func(raw []byte) (string, error) {
			return "eid:" + string(raw), nil
		}))

		owner, err := identity.WrapWithType(driver.X509IdentityType, []byte("alice"))
		require.NoError(t, err)

		eID, err := r.ResolveOwnerEnrollmentID(owner)
		require.NoError(t, err)
		assert.Equal(t, "eid:alice", eID)
	})

	t.Run("returns ErrUnresolvableIdentity for unregistered type", func(t *testing.T) {
		r := deserializer.NewOwnerEIDResolver()
		owner, err := identity.WrapWithType(driver.IdemixIdentityType, []byte("nym"))
		require.NoError(t, err)

		_, err = r.ResolveOwnerEnrollmentID(owner)
		require.ErrorIs(t, err, driver.ErrUnresolvableIdentity)
	})

	t.Run("uses raw fallback for untyped owner and wraps decode errors", func(t *testing.T) {
		r := deserializer.NewOwnerEIDResolver()
		_, err := r.ResolveOwnerEnrollmentID(driver.Identity("raw-alice"))
		require.ErrorIs(t, err, driver.ErrUnresolvableIdentity)

		r.SetRawFallback(deserializer.OwnerEIDExtractorFunc(func(raw []byte) (string, error) {
			if string(raw) == "bad" {
				return "", errors.New("invalid cert")
			}

			return "raw:" + string(raw), nil
		}))

		eID, err := r.ResolveOwnerEnrollmentID(driver.Identity("raw-alice"))
		require.NoError(t, err)
		assert.Equal(t, "raw:raw-alice", eID)

		_, err = r.ResolveOwnerEnrollmentID(driver.Identity("bad"))
		require.ErrorIs(t, err, driver.ErrUnresolvableIdentity)
	})

	t.Run("returns empty for empty owner", func(t *testing.T) {
		r := deserializer.NewOwnerEIDResolver()
		eID, err := r.ResolveOwnerEnrollmentID(nil)
		require.NoError(t, err)
		assert.Empty(t, eID)
	})
}
