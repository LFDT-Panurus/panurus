/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"path/filepath"
	"testing"

	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/mock"
	kvs2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/stretchr/testify/require"
)

type sameOwnerConfig struct {
	name    string
	curveID math.CurveID
	load    func(t testing.TB) *crypto.Config
}

func sameOwnerConfigs() []sameOwnerConfig {
	return []sameOwnerConfig{
		{
			name:    "aries/bls12_381_bbs_gurvy",
			curveID: math.BLS12_381_BBS_GURVY,
			load:    loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix"),
		},
		{
			name:    "dlog/bn254",
			curveID: math.BN254,
			load: func(tb testing.TB) *crypto.Config {
				tb.Helper()
				dir := "../idemix/testdata/fp256bn_amcl/charlie.ExtraId2"
				ipk, err := crypto.ReadFile(filepath.Join(dir, "IssuerPublicKey"))
				require.NoError(tb, err)
				conf, err := crypto.NewConfigWithIPK(ipk, dir, true)
				require.NoError(tb, err)

				return conf
			},
		},
	}
}

func loadDirConfig(dir string) func(t testing.TB) *crypto.Config {
	return func(tb testing.TB) *crypto.Config {
		tb.Helper()
		conf, err := crypto.NewConfig(dir)
		require.NoError(tb, err)

		return conf
	}
}

// sameOwnerUser is the wallet of one idemix user.
type sameOwnerUser struct {
	km    *KeyManager
	curve *math.Curve
}

// nymOpening is a NymEID with its audit info.
type nymOpening struct {
	nymEID    []byte
	auditInfo []byte
}

func newSameOwnerUser(tb testing.TB, conf *crypto.Config, curveID math.CurveID) *sameOwnerUser {
	tb.Helper()
	kvs, err := kvs2.NewInMemory()
	require.NoError(tb, err)
	keyStore, err := crypto.NewKeyStore(curveID, kvs2.Keystore(kvs))
	require.NoError(tb, err)
	csp, err := crypto.NewBCCSP(keyStore, curveID)
	require.NoError(tb, err)
	backend, err := idemix.NewKeyManager(conf, types.EidNymRhNym, csp)
	require.NoError(tb, err)
	curve, _, _, err := crypto.GetCurveAndTranslator(curveID)
	require.NoError(tb, err)

	return &sameOwnerUser{
		km:    NewKeyManager(backend, &mock.IdentityStoreService{}),
		curve: curve,
	}
}

// newNym creates a fresh idemixnym owner identity.
func (u *sameOwnerUser) newNym(tb testing.TB) *nymOpening {
	tb.Helper()
	desc, err := u.km.Identity(tb.Context(), nil)
	require.NoError(tb, err)

	return &nymOpening{nymEID: desc.Identity, auditInfo: desc.AuditInfo}
}

func statementOf(ops []*nymOpening) ([][]byte, [][]byte) {
	owners := make([][]byte, len(ops))
	ais := make([][]byte, len(ops))
	for i, o := range ops {
		owners[i] = o.nymEID
		ais[i] = o.auditInfo
	}

	return owners, ais
}
