/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"testing"

	"github.com/IBM/idemix/bbs"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/nym"
	"github.com/stretchr/testify/require"
)

// TestNymEIDCommitsToHashOfEnrollmentID checks that the value committed in the NymEID is
// the hash of the enrollment ID (bbs.FrFromOKM), not the raw string.
func TestNymEIDCommitsToHashOfEnrollmentID(t *testing.T) {
	cfg := sameOwnerConfigs()[0] // aries
	u := newSameOwnerUser(t, cfg.load(t), cfg.curveID)
	op := u.newNym(t)

	ai, err := nym.DeserializeAuditInfo(op.auditInfo)
	require.NoError(t, err)
	eid := ai.EnrollmentID()
	require.NotEmpty(t, eid)

	want := bbs.FrFromOKM([]byte(eid), u.curve)
	require.True(t, want.Equals(ai.EidNymAuditData.Attr), "committed attribute is not the hash of the enrollment ID")
	require.Equal(t, op.nymEID, ai.EidNymAuditData.Nym.Bytes())
}

// TestNymEIDAttributeBindsEnrollmentID checks, for every curve config, that the nyms of one
// user commit to the same attribute and that the attribute differs from the raw bytes.
func TestNymEIDAttributeBindsEnrollmentID(t *testing.T) {
	for _, cfg := range sameOwnerConfigs() {
		t.Run(cfg.name, func(t *testing.T) {
			u := newSameOwnerUser(t, cfg.load(t), cfg.curveID)
			a, b := u.newNym(t), u.newNym(t)
			require.NotEqual(t, a.nymEID, b.nymEID, "nyms must be unlinkable")

			aa, err := nym.DeserializeAuditInfo(a.auditInfo)
			require.NoError(t, err)
			ab, err := nym.DeserializeAuditInfo(b.auditInfo)
			require.NoError(t, err)
			require.Equal(t, aa.EnrollmentID(), ab.EnrollmentID())
			require.True(t, aa.EidNymAuditData.Attr.Equals(ab.EidNymAuditData.Attr))

			raw := u.curve.NewZrFromBytes([]byte(aa.EnrollmentID()))
			require.False(t, raw.Equals(aa.EidNymAuditData.Attr), "attribute must not be the raw enrollment ID")

			// aries hashes with bbs.FrFromOKM, the amcl (dlog) scheme with curve.HashToZr
			hash := bbs.FrFromOKM
			if cfg.curveID == math.BN254 {
				hash = func(b []byte, c *math.Curve) *math.Zr { return c.HashToZr(b) }
			}
			require.True(t, hash([]byte(aa.EnrollmentID()), u.curve).Equals(aa.EidNymAuditData.Attr))
		})
	}
}
