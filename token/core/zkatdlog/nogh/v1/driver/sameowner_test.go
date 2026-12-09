/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package driver

import (
	"testing"

	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/internal/mock/token/services/identity/idemixnym/mock"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym"
	"github.com/LFDT-Panurus/panurus/token/services/identity/x509"
	kvs2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/stretchr/testify/require"
)

const idemixTestdata = "../../../../../services/identity/idemix/testdata/"

type nymWallet struct {
	km   *idemixnym.KeyManager
	conf *crypto.Config
}

func newNymWallet(tb testing.TB, dir string) *nymWallet {
	tb.Helper()
	conf, err := crypto.NewConfig(idemixTestdata + dir)
	require.NoError(tb, err)
	kvs, err := kvs2.NewInMemory()
	require.NoError(tb, err)
	keyStore, err := crypto.NewKeyStore(math.BLS12_381_BBS_GURVY, kvs2.Keystore(kvs))
	require.NoError(tb, err)
	csp, err := crypto.NewBCCSP(keyStore, math.BLS12_381_BBS_GURVY)
	require.NoError(tb, err)
	backend, err := idemix.NewKeyManager(conf, types.EidNymRhNym, csp)
	require.NoError(tb, err)

	return &nymWallet{km: idemixnym.NewKeyManager(backend, &mock.IdentityStoreService{}), conf: conf}
}

// owners returns n fresh typed owner identities of the wallet with their audit infos.
func (w *nymWallet) owners(tb testing.TB, n int) ([]driver.Identity, [][]byte) {
	tb.Helper()
	owners := make([]driver.Identity, n)
	ais := make([][]byte, n)
	for i := range owners {
		desc, err := w.km.Identity(tb.Context(), nil)
		require.NoError(tb, err)
		owners[i], err = identity.WrapWithType(idemixnym.IdentityType, desc.Identity)
		require.NoError(tb, err)
		ais[i] = desc.AuditInfo
	}

	return owners, ais
}

func newSameOwnerTestDeserializer(tb testing.TB, wallets ...*nymWallet) *Deserializer {
	tb.Helper()
	pp := &v1.PublicParams{}
	for _, w := range wallets {
		pp.IdemixIssuerPublicKeys = append(pp.IdemixIssuerPublicKeys, &v1.IdemixIssuerPublicKey{PublicKey: w.conf.Ipk, Curve: math.BLS12_381_BBS_GURVY})
	}
	d, err := NewDeserializer(pp)
	require.NoError(tb, err)

	return d
}

func TestCombinedOwnerSignAndVerify(t *testing.T) {
	alice := newNymWallet(t, "bls12_381_bbs_gurvy/idemix")
	otherIssuer := newNymWallet(t, "bls12_381_bbs/idemix")
	// alice's issuer is not the first one: the verifier must not stop at the first issuer key
	d := newSameOwnerTestDeserializer(t, otherIssuer, alice)
	owners, ais := alice.owners(t, 3)
	bind := []byte("bind")
	msg := []byte("request")

	combined, err := d.CombineOwners(t.Context(), owners, ais, bind)
	require.NoError(t, err)
	ti, err := identity.UnmarshalTypedIdentity(combined.Identity)
	require.NoError(t, err)
	require.Equal(t, idemixnym.IdentityType, ti.Type)

	// alice's wallet signs for the combination
	desc, err := alice.km.Identity(t.Context(), combined.AuditInfo)
	require.NoError(t, err)
	require.Equal(t, []byte(ti.Identity), []byte(desc.Identity))
	sigma, err := desc.Signer.Sign(msg)
	require.NoError(t, err)

	id, verifier, err := d.GetCombinedOwnerVerifier(t.Context(), owners, bind)
	require.NoError(t, err)
	require.Equal(t, combined.Identity, id)
	require.NoError(t, verifier.Verify(msg, sigma))
	require.Error(t, verifier.Verify([]byte("other request"), sigma))

	// the signature does not count for another binding, another order, or a single owner
	_, v, err := d.GetCombinedOwnerVerifier(t.Context(), owners, []byte("other"))
	require.NoError(t, err)
	require.Error(t, v.Verify(msg, sigma))
	_, v, err = d.GetCombinedOwnerVerifier(t.Context(), []driver.Identity{owners[1], owners[0], owners[2]}, bind)
	require.NoError(t, err)
	require.Error(t, v.Verify(msg, sigma))
	ov, err := d.GetOwnerVerifier(t.Context(), owners[0])
	require.NoError(t, err)
	require.Error(t, ov.Verify(msg, sigma))
}

func TestCombinedOwnerRejects(t *testing.T) {
	alice := newNymWallet(t, "bls12_381_bbs_gurvy/idemix")
	bob := newNymWallet(t, "bls12_381_bbs_gurvy/idemix2")
	d := newSameOwnerTestDeserializer(t, alice)
	aliceOwners, aliceAIs := alice.owners(t, 2)
	bobOwners, bobAIs := bob.owners(t, 1)
	bind := []byte("bind")

	t.Run("owners with different enrollment ids", func(t *testing.T) {
		_, err := d.CombineOwners(t.Context(), []driver.Identity{aliceOwners[0], bobOwners[0]}, [][]byte{aliceAIs[0], bobAIs[0]}, bind)
		require.ErrorIs(t, err, ErrSameOwnerNotSupported)
	})
	t.Run("alice cannot sign for a combination with bob", func(t *testing.T) {
		mixed := []driver.Identity{aliceOwners[0], bobOwners[0]}
		_, v, err := d.GetCombinedOwnerVerifier(t.Context(), mixed, bind)
		require.NoError(t, err)
		// best effort of alice: reuse her own reference audit info for the mixed statement
		combined, err := d.CombineOwners(t.Context(), aliceOwners, aliceAIs, bind)
		require.NoError(t, err)
		desc, err := alice.km.Identity(t.Context(), combined.AuditInfo)
		require.NoError(t, err)
		sigma, err := desc.Signer.Sign([]byte("request"))
		require.NoError(t, err)
		require.Error(t, v.Verify([]byte("request"), sigma))
	})
	t.Run("non idemixnym owner", func(t *testing.T) {
		x509Owner, err := identity.WrapWithType(x509.IdentityType, []byte("cert"))
		require.NoError(t, err)
		_, _, err = d.GetCombinedOwnerVerifier(t.Context(), []driver.Identity{aliceOwners[0], x509Owner}, bind)
		require.ErrorIs(t, err, ErrSameOwnerNotSupported)
		_, err = d.CombineOwners(t.Context(), []driver.Identity{aliceOwners[0], x509Owner}, aliceAIs, bind)
		require.ErrorIs(t, err, ErrSameOwnerNotSupported)
	})
	t.Run("untyped owner", func(t *testing.T) {
		_, _, err := d.GetCombinedOwnerVerifier(t.Context(), []driver.Identity{aliceOwners[0], []byte("garbage")}, bind)
		require.Error(t, err)
	})
	t.Run("single owner", func(t *testing.T) {
		_, _, err := d.GetCombinedOwnerVerifier(t.Context(), aliceOwners[:1], bind)
		require.ErrorIs(t, err, ErrSameOwnerNotSupported)
	})
	t.Run("no idemix issuer", func(t *testing.T) {
		empty := newSameOwnerTestDeserializer(t)
		_, _, err := empty.GetCombinedOwnerVerifier(t.Context(), aliceOwners, bind)
		require.ErrorIs(t, err, ErrSameOwnerNotSupported)
		_, err = empty.CombineOwners(t.Context(), aliceOwners, aliceAIs, bind)
		require.ErrorIs(t, err, ErrSameOwnerNotSupported)
	})
}

// FuzzGetCombinedOwnerVerifier feeds untrusted owners, binding and signature to the validator path.
func FuzzGetCombinedOwnerVerifier(f *testing.F) {
	alice := newNymWallet(f, "bls12_381_bbs_gurvy/idemix")
	d := newSameOwnerTestDeserializer(f, alice)
	owners, ais := alice.owners(f, 2)
	bind := []byte("bind")
	combined, err := d.CombineOwners(f.Context(), owners, ais, bind)
	require.NoError(f, err)
	desc, err := alice.km.Identity(f.Context(), combined.AuditInfo)
	require.NoError(f, err)
	sigma, err := desc.Signer.Sign([]byte("msg"))
	require.NoError(f, err)

	f.Add([]byte(owners[0]), []byte(owners[1]), bind, sigma)
	f.Add([]byte{}, []byte{}, []byte{}, []byte{})
	f.Add([]byte(owners[0][:len(owners[0])/2]), []byte(owners[1]), bind, sigma)
	f.Add([]byte(owners[0]), []byte(owners[0]), []byte{}, sigma[:len(sigma)/2])
	f.Fuzz(func(t *testing.T, o0, o1, bind, sigma []byte) {
		_, v, err := d.GetCombinedOwnerVerifier(t.Context(), []driver.Identity{o0, o1}, bind)
		if err != nil {
			return
		}
		_ = v.Verify([]byte("msg"), sigma)
	})
}
