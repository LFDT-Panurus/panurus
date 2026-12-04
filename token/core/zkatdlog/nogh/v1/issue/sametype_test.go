/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/
package issue_test

import (
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/common/encoding/asn1"
	ppproto "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/protos-go/v1/pp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/issue"
	v1 "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSameTypeProof(t *testing.T) {
	prover, verifier := GetSameTypeProverAndVerifier(t)
	proof, err := prover.Prove()
	require.NoError(t, err)
	assert.NotNil(t, proof)
	err = verifier.WithTranscript(newTestTranscript(t, math.Curves[1])).Verify(proof)
	require.NoError(t, err)
}

func prepareTokens(t *testing.T, pp []*math.G1) []*math.G1 {
	t.Helper()
	curve := math.Curves[1]
	rand, err := curve.Rand()
	require.NoError(t, err)

	bf := make([]*math.Zr, 2)
	values := make([]uint64, 2)

	for i := range 2 {
		bf[i] = curve.NewRandomZr(rand)
	}
	values[0] = 100
	values[1] = 50

	tokens := make([]*math.G1, len(values))
	for i := range values {
		tokens[i] = NewToken(curve.NewZrFromInt(int64(values[i])), bf[i], "ABC", pp, curve) // #nosec G115
	}

	return tokens
}

func GetSameTypeProverAndVerifier(t *testing.T) (*issue.SameTypeProver, *issue.SameTypeVerifier) {
	t.Helper()
	pp := preparePedersenParameters(t)
	curve := math.Curves[1]

	rand, err := curve.Rand()
	require.NoError(t, err)
	blindingFactor := curve.NewRandomZr(rand)
	com := pp[0].Mul(curve.HashToZr([]byte("ABC")))
	com.Add(pp[2].Mul(blindingFactor))

	tokens := prepareTokens(t, pp)

	return issue.NewSameTypeProver("ABC", blindingFactor, com, pp, math.Curves[1]).WithTranscript(newTestTranscript(t, curve)),
		issue.NewSameTypeVerifier(tokens, pp, math.Curves[1])
}

func TestSameTypeDeserializeError(t *testing.T) {
	st := &issue.SameType{}
	err := st.Deserialize([]byte("invalid"))
	require.ErrorIs(t, err, issue.ErrUnmarshalSameTypeFailed)

	// Partial data
	curve := math.Curves[1]
	rand, _ := curve.Rand()
	raw, err := issue.NewSameTypeProver("ABC", curve.NewRandomZr(rand), curve.GenG1.Mul(curve.NewRandomZr(rand)), preparePedersenParameters(t), curve).WithTranscript(newTestTranscript(t, curve)).Prove()
	require.NoError(t, err)
	serialized, err := raw.Serialize()
	require.NoError(t, err)

	for i := range len(serialized) - 1 {
		err = st.Deserialize(serialized[:i])
		assert.Error(t, err)
	}
}

func TestSameTypeVerifyError(t *testing.T) {
	prover, verifier := GetSameTypeProverAndVerifier(t)
	proof, err := prover.Prove()
	require.NoError(t, err)

	// Wrong challenge
	curve := math.Curves[1]
	randReader, err := curve.Rand()
	require.NoError(t, err)

	originalChallenge := proof.Challenge
	proof.Challenge = curve.NewRandomZr(randReader)
	err = verifier.WithTranscript(newTestTranscript(t, curve)).Verify(proof)
	require.ErrorIs(t, err, issue.ErrInvalidSameTypeProof)
	proof.Challenge = originalChallenge

	// Wrong commitment to type
	originalCommitment := proof.CommitmentToType
	proof.CommitmentToType = curve.GenG1.Mul(curve.NewRandomZr(randReader))
	err = verifier.WithTranscript(newTestTranscript(t, curve)).Verify(proof)
	require.ErrorIs(t, err, issue.ErrInvalidSameTypeProof)
	proof.CommitmentToType = originalCommitment
}

func preparePedersenParameters(t *testing.T) []*math.G1 {
	t.Helper()
	curve := math.Curves[1]
	rand, err := curve.Rand()
	require.NoError(t, err)

	pp := make([]*math.G1, 3)

	for i := range 3 {
		pp[i] = curve.GenG1.Mul(curve.NewRandomZr(rand))
	}

	return pp
}

func NewToken(value *math.Zr, rand *math.Zr, tokenType string, pp []*math.G1, curve *math.Curve) *math.G1 {
	token := curve.NewG1()
	token.Add(pp[0].Mul(curve.HashToZr([]byte(tokenType))))
	token.Add(pp[1].Mul(value))
	token.Add(pp[2].Mul(rand))

	return token
}

// TestSameTypeVerify_ForgedCommitmentToType is T-GAP-C5: verifies that replacing
// CommitmentToType in an otherwise valid SameType proof with a different point
// causes the Fiat-Shamir challenge check to fail.
//
// The CommitmentToType value comes from the attacker-supplied proof bytes. An
// attacker who substitutes a different point shifts the challenge hash, so the
// recomputed challenge will not match the one stored in the proof. The Pedersen
// binding property ensures that finding a collision (a different point that
// produces the same challenge) is computationally infeasible.
func TestSameTypeVerify_ForgedCommitmentToType(t *testing.T) {
	prover, verifier := GetSameTypeProverAndVerifier(t)
	proof, err := prover.Prove()
	require.NoError(t, err)

	// Replace CommitmentToType with a random point.
	curve := math.Curves[1]
	rand, err := curve.Rand()
	require.NoError(t, err)

	originalCommitment := proof.CommitmentToType
	proof.CommitmentToType = curve.GenG1.Mul(curve.NewRandomZr(rand))

	err = verifier.WithTranscript(newTestTranscript(t, curve)).Verify(proof)
	require.Error(t, err, "T-GAP-C5: forged CommitmentToType must cause verification failure")
	require.ErrorIs(t, err, issue.ErrInvalidSameTypeProof)

	// Restore original and confirm the proof is still valid after restore.
	proof.CommitmentToType = originalCommitment
	err = verifier.WithTranscript(newTestTranscript(t, curve)).Verify(proof)
	require.NoError(t, err, "T-GAP-C5: restored proof must still pass verification")
}

// rawSerializer wraps pre-marshalled bytes to satisfy asn1.Serializer, letting the
// test inject an already-corrupted SameType sub-proof into a BulletProof envelope.
type rawSerializer struct {
	raw []byte
}

func (r *rawSerializer) Serialize() ([]byte, error) { return r.raw, nil }
func (r *rawSerializer) Deserialize([]byte) error   { return nil }

// TestBulletProofVerifierRejectsTruncatedSameTypeProof guards against a BulletProof
// whose SameType sub-proof was serialized with missing trailing ASN.1 elements. In
// that case Deserialize leaves Challenge/CommitmentToType nil without returning an
// error (asn1.NextZr/NextG1 return (nil, nil) past the end of the encoded values),
// and previously the missing SameType.Validate step let those nil fields reach
// SameTypeVerifier.Verify's Mul/Sub calls and BulletProofVerifier.Verify's
// CommitmentToType.Copy(), panicking instead of returning an error.
func TestBulletProofVerifierRejectsTruncatedSameTypeProof(t *testing.T) {
	curve := math.Curves[math.BN254]
	pp, err := v1.Setup(32, nil, math.BN254)
	require.NoError(t, err)

	tokens, tw, err := token.GetTokensWithWitness([]uint64{10}, "ABC", pp.PedersenGenerators, curve, ppproto.HashID_HASH_ID_UNSPECIFIED)
	require.NoError(t, err)
	prover, err := issue.NewProver(tw, tokens, pp)
	require.NoError(t, err)
	proofBytes, err := prover.Prove()
	require.NoError(t, err)

	bp := &issue.BulletProof{}
	require.NoError(t, bp.Deserialize(proofBytes, math.BN254))

	// Truncate the SameType sub-proof to only its first 2 of 4 elements.
	truncatedSameType, err := asn1.MarshalMath(bp.SameType.Type, bp.SameType.BlindingFactor)
	require.NoError(t, err)

	corrupted, err := asn1.Marshal[asn1.Serializer](
		&rawSerializer{truncatedSameType},
		bp.RangeCorrectness,
	)
	require.NoError(t, err)

	verifier, err := issue.NewVerifier(tokens, pp, rp.RangeProofType)
	require.NoError(t, err)

	var verifyErr error
	require.NotPanics(t, func() {
		verifyErr = verifier.Verify(corrupted)
	})
	require.Error(t, verifyErr)
	require.ErrorIs(t, verifyErr, issue.ErrInvalidIssueProof)
}

// testPPHash stands in for the public-parameters hash in the SameType tests.
var testPPHash = []byte("sametype-test-pp")

// newTestTranscript returns a fresh root transcript, as the issue prover or verifier would
// create it. Prover and verifier each need their own, and so does every Verify call.
func newTestTranscript(tb testing.TB, c *math.Curve) *fiatshamir.Transcript {
	tb.Helper()
	tr, err := fiatshamir.NewSystemTranscript(c, testPPHash, nil)
	require.NoError(tb, err)

	return tr
}

func TestSameTypeRequiresTranscript(t *testing.T) {
	pp := preparePedersenParameters(t)
	curve := math.Curves[1]
	rand, err := curve.Rand()
	require.NoError(t, err)
	bf := curve.NewRandomZr(rand)
	com := pp[0].Mul(curve.HashToZr([]byte("ABC")))
	com.Add(pp[2].Mul(bf))

	_, err = issue.NewSameTypeProver("ABC", bf, com, pp, curve).Prove()
	require.ErrorIs(t, err, issue.ErrMissingTranscript)

	prover, verifier := GetSameTypeProverAndVerifier(t)
	proof, err := prover.Prove()
	require.NoError(t, err)
	require.ErrorIs(t, verifier.Verify(proof), issue.ErrMissingTranscript)
}

func TestSameTypeIsBoundToItsRoot(t *testing.T) {
	curve := math.Curves[1]
	prover, verifier := GetSameTypeProverAndVerifier(t)
	proof, err := prover.Prove()
	require.NoError(t, err)

	otherPP, err := fiatshamir.NewSystemTranscript(curve, []byte("other pp"), nil)
	require.NoError(t, err)
	otherAction := newTestTranscript(t, curve)
	otherAction.AbsorbLabeled("action", []byte("another statement"))

	tests := []struct {
		name string
		tr   *fiatshamir.Transcript
		ok   bool
	}{
		{"same root", newTestTranscript(t, curve), true},
		{"other pp hash", otherPP, false},
		{"other caller statement", otherAction, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := verifier.WithTranscript(tt.tr).Verify(proof)
			if tt.ok {
				require.NoError(t, err)

				return
			}
			require.ErrorIs(t, err, issue.ErrInvalidSameTypeProof)
		})
	}
}

func TestSameTypeContinuesTheTranscript(t *testing.T) {
	curve := math.Curves[1]
	prover, _ := GetSameTypeProverAndVerifier(t)
	before := prover.Transcript().State()
	_, err := prover.Prove()
	require.NoError(t, err)
	assert.NotEqual(t, before, prover.Transcript().State(), "Prove must absorb into the transcript it was given")
	assert.Equal(t, before, newTestTranscript(t, curve).State())
}
