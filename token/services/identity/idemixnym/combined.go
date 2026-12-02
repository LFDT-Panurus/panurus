/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package idemixnym

import (
	"bytes"
	"encoding/json"

	"github.com/IBM/idemix/bccsp/types"
	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym/nym"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

// combinedDomain separates the hash of the combination weights from other hashes.
const combinedDomain = "panurus.idemixnym.combined.v1"

// ErrInvalidCombination is returned when NymEIDs cannot be combined.
var ErrInvalidCombination = errors.New("invalid nym combination")

// CombineNymEIDs returns the combined NymEID C = sum(lambda_i * NymEID_i), where the weights
// lambda_i are derived from all the NymEIDs, in order, and bind, and sum to one.
// If all NymEIDs commit to the same enrollment ID, C commits to it too, with randomness
// sum(lambda_i * r_i): the owner can sign for C with one signature.
// It also returns the weights.
func CombineNymEIDs(curve *math.Curve, nymEIDs [][]byte, bind []byte) (*math.G1, []*math.Zr, error) {
	if curve == nil {
		return nil, nil, errors.Wrap(ErrInvalidCombination, "nil curve")
	}
	if len(nymEIDs) < 2 {
		return nil, nil, errors.Wrap(ErrInvalidCombination, "at least two nyms are required")
	}
	nyms := make([]*math.G1, len(nymEIDs))
	for i, raw := range nymEIDs {
		g, err := curve.NewG1FromBytes(raw)
		if err != nil {
			return nil, nil, errors.Wrapf(ErrInvalidCombination, "invalid nym [%d]: %s", i, err)
		}
		if g.IsInfinity() {
			return nil, nil, errors.Wrapf(ErrInvalidCombination, "invalid nym [%d]: point at infinity", i)
		}
		nyms[i] = g
	}
	lambdas := combinationWeights(curve, nyms, bind)
	C := nyms[0].Mul(lambdas[0])
	for i := 1; i < len(nyms); i++ {
		C.Add(nyms[i].Mul(lambdas[i]))
	}
	if C.IsInfinity() {
		return nil, nil, errors.Wrap(ErrInvalidCombination, "combined nym is the point at infinity")
	}

	return C, lambdas, nil
}

// combinationWeights derives lambda_1..lambda_{n-1} by hashing the statement, and sets
// lambda_0 = 1 - sum(lambda_i). The prover cannot choose them: this is what prevents
// combining another user's NymEID with weights that cancel its enrollment ID.
func combinationWeights(curve *math.Curve, nyms []*math.G1, bind []byte) []*math.Zr {
	var base bytes.Buffer
	base.WriteString(combinedDomain)
	base.Write(curve.NewZrFromInt(int64(len(nyms))).Bytes())
	for _, n := range nyms {
		base.Write(n.Bytes())
	}
	base.Write(bind)
	prefix := base.Bytes()

	q := curve.GroupOrder
	lambdas := make([]*math.Zr, len(nyms))
	sum := curve.NewZrFromInt(0)
	for i := 1; i < len(nyms); i++ {
		h := append(append([]byte{}, prefix...), curve.NewZrFromInt(int64(i)).Bytes()...)
		lambdas[i] = curve.HashToZr(h)
		sum = curve.ModAdd(sum, lambdas[i], q)
	}
	lambdas[0] = curve.ModSub(curve.NewZrFromInt(1), sum, q)

	return lambdas
}

// CombinedReferenceAuditInfo returns the combined NymEID of the passed NymEIDs and a reference
// audit info for it. The owner's key manager uses the reference audit info to create a signer
// for the combined NymEID (see KeyManager.Identity).
// auditInfos[i] must be the idemixnym audit info of nymEIDs[i]; all must carry the same
// enrollment ID.
func CombinedReferenceAuditInfo(curve *math.Curve, nymEIDs [][]byte, auditInfos [][]byte, bind []byte) ([]byte, []byte, error) {
	if len(auditInfos) != len(nymEIDs) {
		return nil, nil, errors.Wrapf(ErrInvalidCombination, "got [%d] audit infos for [%d] nyms", len(auditInfos), len(nymEIDs))
	}
	C, lambdas, err := CombineNymEIDs(curve, nymEIDs, bind)
	if err != nil {
		return nil, nil, err
	}
	q := curve.GroupOrder
	R := curve.NewZrFromInt(0)
	var first *nym.AuditInfo
	for i, raw := range auditInfos {
		ai, err := nym.DeserializeAuditInfo(raw)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "failed deserializing audit info [%d]", i)
		}
		if ai.EidNymAuditData == nil || ai.EidNymAuditData.Nym == nil || ai.EidNymAuditData.Rand == nil || ai.EidNymAuditData.Attr == nil {
			return nil, nil, errors.Wrapf(ErrInvalidCombination, "missing eid nym audit data [%d]", i)
		}
		if !bytes.Equal(ai.EidNymAuditData.Nym.Bytes(), nymEIDs[i]) {
			return nil, nil, errors.Wrapf(ErrInvalidCombination, "audit info [%d] does not belong to its nym", i)
		}
		// Attr is the enrollment ID attribute committed in the NymEID
		if i == 0 {
			first = ai
		} else if !ai.EidNymAuditData.Attr.Equals(first.EidNymAuditData.Attr) {
			return nil, nil, errors.Wrapf(ErrInvalidCombination, "nym [%d] has a different enrollment id", i)
		}
		R = curve.ModAdd(R, curve.ModMul(lambdas[i], ai.EidNymAuditData.Rand, q), q)
	}
	ref := &nym.AuditInfo{
		AuditInfo: &crypto.AuditInfo{
			EidNymAuditData: &types.AttrNymAuditData{Nym: C, Rand: R, Attr: first.EidNymAuditData.Attr},
			RhNymAuditData:  first.RhNymAuditData,
			Attributes:      first.Attributes,
		},
		// replaced by the signature of the new identity when the key manager creates it
		IdemixSignature: first.IdemixSignature,
	}
	raw, err := json.Marshal(ref)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed marshalling reference audit info")
	}

	return C.Bytes(), raw, nil
}
