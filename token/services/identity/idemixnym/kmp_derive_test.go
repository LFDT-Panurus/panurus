/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"context"

	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/mock"
	kvs2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/kvs"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	"github.com/stretchr/testify/require"
)

// TestProvidedKeyManagerDeriveSigner checks that a key manager returned by the provider, as wallets
// get it, derives the signer of a combination of its own nyms.
func TestProvidedKeyManagerDeriveSigner(t *testing.T) {
	const dir = "../idemix/testdata/bls12_381_bbs_gurvy/idemix"
	curveID := math.BLS12_381_BBS_GURVY
	conf, err := crypto.NewConfig(dir)
	require.NoError(t, err)
	backend, err := kvs2.NewInMemory()
	require.NoError(t, err)
	keyStore, err := crypto.NewKeyStore(curveID, kvs2.Keystore(backend))
	require.NoError(t, err)
	kmp := NewKeyManagerProvider(conf.Ipk, curveID, keyStore, false, &mock.IdentityStoreService{})

	km, err := kmp.Get(t.Context(), &driver.IdentityConfiguration{ID: "alice", URL: dir})
	require.NoError(t, err)
	d, ok := km.(interface {
		DeriveSigner(ctx context.Context, raw []byte, auditInfo []byte) (driver.Signer, error)
	})
	require.True(t, ok, "provided key manager [%T] cannot derive signers", km)

	owners := make([][]byte, 2)
	ais := make([][]byte, 2)
	for i := range owners {
		desc, err := km.Identity(t.Context(), nil)
		require.NoError(t, err)
		owners[i], ais[i] = desc.Identity, desc.AuditInfo
	}
	curve, _, _, err := crypto.GetCurveAndTranslator(curveID)
	require.NoError(t, err)
	C, ref, err := CombinedReferenceAuditInfo(curve, owners, ais, []byte("bind"))
	require.NoError(t, err)

	signer, err := d.DeriveSigner(t.Context(), C, ref)
	require.NoError(t, err)
	sigma, err := signer.Sign([]byte("msg"))
	require.NoError(t, err)
	v, err := km.DeserializeVerifier(t.Context(), C)
	require.NoError(t, err)
	require.NoError(t, v.Verify([]byte("msg"), sigma))

	// a remote wallet has no key to derive from
	remoteConf, err := crypto.NewConfig(dir)
	require.NoError(t, err)
	remoteConf.Signer.Sk, remoteConf.Signer.Cred, remoteConf.Signer.Ski = nil, nil, nil
	raw, err := proto.Marshal(remoteConf)
	require.NoError(t, err)
	remote, err := kmp.Get(t.Context(), &driver.IdentityConfiguration{ID: "remote", Raw: raw})
	require.NoError(t, err)
	rd, ok := remote.(interface {
		DeriveSigner(ctx context.Context, raw []byte, auditInfo []byte) (driver.Signer, error)
	})
	require.True(t, ok)
	_, err = rd.DeriveSigner(t.Context(), C, ref)
	require.ErrorContains(t, err, "remote wallet")
}
