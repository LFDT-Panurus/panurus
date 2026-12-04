/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/nym"
	"github.com/stretchr/testify/require"
)

func TestCombinedReferenceAuditInfoSignAndVerify(t *testing.T) {
	for _, cfg := range sameOwnerConfigs() {
		t.Run(cfg.name, func(t *testing.T) {
			u := newSameOwnerUser(t, cfg.load(t), cfg.curveID)
			owners, ais := statementOf([]*nymOpening{u.newNym(t), u.newNym(t), u.newNym(t)})
			bind := []byte("bind")
			msg := []byte("msg")

			C, ref, err := CombinedReferenceAuditInfo(u.curve, owners, ais, bind)
			require.NoError(t, err)
			desc, err := u.km.Identity(t.Context(), ref)
			require.NoError(t, err)
			require.Equal(t, C, []byte(desc.Identity))
			sigma, err := desc.Signer.Sign(msg)
			require.NoError(t, err)

			// the verifier recomputes C from the owners only
			Cv, _, err := CombineNymEIDs(u.curve, owners, bind)
			require.NoError(t, err)
			require.Equal(t, C, Cv.Bytes())
			v, err := u.km.DeserializeVerifier(t.Context(), Cv.Bytes())
			require.NoError(t, err)
			require.NoError(t, v.Verify(msg, sigma))

			// order and binding change C
			Cr, _, err := CombineNymEIDs(u.curve, [][]byte{owners[1], owners[0], owners[2]}, bind)
			require.NoError(t, err)
			require.NotEqual(t, C, Cr.Bytes())
			Cb, _, err := CombineNymEIDs(u.curve, owners, []byte("other"))
			require.NoError(t, err)
			require.NotEqual(t, C, Cb.Bytes())
		})
	}
}

func TestCombinedReferenceAuditInfoRejects(t *testing.T) {
	u := newSameOwnerUser(t, loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix")(t), math.BLS12_381_BBS_GURVY)
	a, b := u.newNym(t), u.newNym(t)
	c := u.curve

	t.Run("different enrollment id", func(t *testing.T) {
		other := newSameOwnerUser(t, loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix2")(t), math.BLS12_381_BBS_GURVY)
		o := other.newNym(t)
		_, _, err := CombinedReferenceAuditInfo(c, [][]byte{a.nymEID, o.nymEID}, [][]byte{a.auditInfo, o.auditInfo}, nil)
		require.ErrorIs(t, err, ErrInvalidCombination)
	})
	t.Run("audit info of another nym", func(t *testing.T) {
		_, _, err := CombinedReferenceAuditInfo(c, [][]byte{a.nymEID, b.nymEID}, [][]byte{a.auditInfo, a.auditInfo}, nil)
		require.ErrorIs(t, err, ErrInvalidCombination)
	})
	t.Run("audit info count", func(t *testing.T) {
		_, _, err := CombinedReferenceAuditInfo(c, [][]byte{a.nymEID, b.nymEID}, [][]byte{a.auditInfo}, nil)
		require.ErrorIs(t, err, ErrInvalidCombination)
	})
	t.Run("invalid audit info", func(t *testing.T) {
		_, _, err := CombinedReferenceAuditInfo(c, [][]byte{a.nymEID, b.nymEID}, [][]byte{a.auditInfo, []byte("{}")}, nil)
		require.Error(t, err)
	})
	t.Run("single nym", func(t *testing.T) {
		_, _, err := CombineNymEIDs(c, [][]byte{a.nymEID}, nil)
		require.ErrorIs(t, err, ErrInvalidCombination)
	})
	t.Run("invalid nym", func(t *testing.T) {
		_, _, err := CombineNymEIDs(c, [][]byte{a.nymEID, {1, 2, 3}}, nil)
		require.ErrorIs(t, err, ErrInvalidCombination)
	})
	t.Run("nil curve", func(t *testing.T) {
		_, _, err := CombineNymEIDs(nil, [][]byte{a.nymEID, b.nymEID}, nil)
		require.ErrorIs(t, err, ErrInvalidCombination)
	})
	t.Run("weights sum to one", func(t *testing.T) {
		_, lambdas, err := CombineNymEIDs(c, [][]byte{a.nymEID, b.nymEID, a.nymEID}, nil)
		require.NoError(t, err)
		sum := c.NewZrFromInt(0)
		for _, l := range lambdas {
			sum = c.ModAdd(sum, l, c.GroupOrder)
		}
		require.True(t, sum.Equals(c.NewZrFromInt(1)))
	})
}

func FuzzCombineNymEIDs(f *testing.F) {
	u := newSameOwnerUser(f, loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix")(f), math.BLS12_381_BBS_GURVY)
	a, b := u.newNym(f), u.newNym(f)
	f.Add(a.nymEID, b.nymEID, []byte("bind"))
	f.Add([]byte{}, []byte{}, []byte{})
	f.Add(a.nymEID[:10], b.nymEID, []byte{})
	f.Add(a.nymEID, a.nymEID, []byte{})
	f.Fuzz(func(t *testing.T, n0, n1, bind []byte) {
		_, _, _ = CombineNymEIDs(u.curve, [][]byte{n0, n1}, bind)
	})
}

func TestKeyManagerDeriveSigner(t *testing.T) {
	alice := newSameOwnerUser(t, loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix")(t), math.BLS12_381_BBS_GURVY)
	bob := newSameOwnerUser(t, loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix2")(t), math.BLS12_381_BBS_GURVY)
	owners, ais := statementOf([]*nymOpening{alice.newNym(t), alice.newNym(t)})
	C, ref, err := CombinedReferenceAuditInfo(alice.curve, owners, ais, []byte("bind"))
	require.NoError(t, err)

	signer, err := alice.km.DeriveSigner(t.Context(), C, ref)
	require.NoError(t, err)
	sigma, err := signer.Sign([]byte("msg"))
	require.NoError(t, err)
	v, err := alice.km.DeserializeVerifier(t.Context(), C)
	require.NoError(t, err)
	require.NoError(t, v.Verify([]byte("msg"), sigma))

	// another user's key cannot derive a signer for alice's combination; the enrollment ID check
	// rejects it before computing an identity
	_, err = bob.km.DeriveSigner(t.Context(), C, ref)
	require.ErrorContains(t, err, "another enrollment ID")
	_, err = alice.km.DeriveSigner(t.Context(), C, []byte("not an audit info"))
	require.Error(t, err)
	// the audit info must open the requested identity
	_, err = alice.km.DeriveSigner(t.Context(), owners[0], ref)
	require.ErrorContains(t, err, "does not open")
	_, err = alice.km.DeriveSigner(t.Context(), nil, ref)
	require.Error(t, err)
	_, err = alice.km.DeriveSigner(t.Context(), C, nil)
	require.Error(t, err)
}

// TestCombinedForeignOwnerCannotSign shows that a combination that mixes another user's NymEID
// cannot be signed for, even by a party that knows all the openings (e.g. the auditor).
func TestCombinedForeignOwnerCannotSign(t *testing.T) {
	alice := newSameOwnerUser(t, loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix")(t), math.BLS12_381_BBS_GURVY)
	bob := newSameOwnerUser(t, loadDirConfig("../idemix/testdata/bls12_381_bbs_gurvy/idemix2")(t), math.BLS12_381_BBS_GURVY)
	owners, ais := statementOf([]*nymOpening{alice.newNym(t), bob.newNym(t)})
	c := alice.curve
	C, lambdas, err := CombineNymEIDs(c, owners, nil)
	require.NoError(t, err)

	// the opening of C that a party knowing both openings computes
	R := c.NewZrFromInt(0)
	parsed := make([]*nym.AuditInfo, len(ais))
	for i, raw := range ais {
		parsed[i], err = nym.DeserializeAuditInfo(raw)
		require.NoError(t, err)
		R = c.ModAdd(R, c.ModMul(lambdas[i], parsed[i].EidNymAuditData.Rand, c.GroupOrder), c.GroupOrder)
	}
	require.False(t, parsed[0].EidNymAuditData.Attr.Equals(parsed[1].EidNymAuditData.Attr))
	msg := []byte("msg")
	v, err := alice.km.DeserializeVerifier(t.Context(), C.Bytes())
	require.NoError(t, err)

	for i, u := range []*sameOwnerUser{alice, bob} {
		first := parsed[i]
		ref, err := json.Marshal(&nym.AuditInfo{
			AuditInfo: &crypto.AuditInfo{
				EidNymAuditData: &types.AttrNymAuditData{Nym: C, Rand: R, Attr: first.EidNymAuditData.Attr},
				RhNymAuditData:  first.RhNymAuditData,
				Attributes:      first.Attributes,
			},
			IdemixSignature: first.IdemixSignature,
		})
		require.NoError(t, err)
		signer, err := u.km.DeriveSigner(t.Context(), C.Bytes(), ref)
		if err != nil {
			continue // the backend refuses to sign: rejected
		}
		sigma, err := signer.Sign(msg)
		if err != nil {
			continue
		}
		require.Error(t, v.Verify(msg, sigma), "user [%d] signed for a mixed combination", i)
	}
}

// BenchmarkCombinedVerify compares the validator cost of one combined signature against one
// signature per input.
func BenchmarkCombinedVerify(b *testing.B) {
	for _, cfg := range sameOwnerConfigs() {
		u := newSameOwnerUser(b, cfg.load(b), cfg.curveID)
		for _, n := range []int{2, 8, 32} {
			ops := make([]*nymOpening, n)
			for i := range ops {
				ops[i] = u.newNym(b)
			}
			owners, ais := statementOf(ops)
			bind := []byte("bind")
			msg := []byte("msg")

			C, ref, err := CombinedReferenceAuditInfo(u.curve, owners, ais, bind)
			require.NoError(b, err)
			signer, err := u.km.DeriveSigner(b.Context(), C, ref)
			require.NoError(b, err)
			sigma, err := signer.Sign(msg)
			require.NoError(b, err)
			b.Run(fmt.Sprintf("%s/combined/n=%d", cfg.name, n), func(b *testing.B) {
				for b.Loop() {
					Cv, _, err := CombineNymEIDs(u.curve, owners, bind)
					require.NoError(b, err)
					v, err := u.km.DeserializeVerifier(b.Context(), Cv.Bytes())
					require.NoError(b, err)
					require.NoError(b, v.Verify(msg, sigma))
				}
			})

			sigmas := make([][]byte, n)
			for i := range ops {
				s, err := u.km.DeriveSigner(b.Context(), owners[i], ais[i])
				require.NoError(b, err)
				sigmas[i], err = s.Sign(msg)
				require.NoError(b, err)
			}
			b.Run(fmt.Sprintf("%s/per-input/n=%d", cfg.name, n), func(b *testing.B) {
				for b.Loop() {
					for i := range owners {
						v, err := u.km.DeserializeVerifier(b.Context(), owners[i])
						require.NoError(b, err)
						require.NoError(b, v.Verify(msg, sigmas[i]))
					}
				}
			})
		}
	}
}
