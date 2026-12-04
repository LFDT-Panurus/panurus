/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package bulletproof

import (
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/common"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/executor"
	"github.com/stretchr/testify/require"
)

// testRoot returns a fresh standalone root transcript, as a caller would give a range proof.
// Every Prove and Verify call needs its own.
func testRoot(c *math.Curve) *fiatshamir.Transcript {
	tr, err := fiatshamir.NewSystemTranscript(c, []byte("bulletproof-test-pp"), nil)
	if err != nil {
		panic(err)
	}

	return tr
}

// rcEnv is a RangeCorrectness setup with two commitments.
type rcEnv struct {
	curve             *math.Curve
	coms              []*math.G1
	values            []uint64
	bfs               []*math.Zr
	ped, left, right  []*math.G1
	P, Q              *math.G1
	bitLength, rounds uint64
}

func newRCEnv(t *testing.T) *rcEnv {
	t.Helper()
	curve := math.Curves[math.BN254]
	rand, err := curve.Rand()
	require.NoError(t, err)
	e := &rcEnv{curve: curve, bitLength: 32, rounds: 5, values: []uint64{10, 20}}
	e.ped = []*math.G1{curve.GenG1, curve.GenG1.Mul(curve.NewRandomZr(rand))}
	for range e.bitLength {
		e.left = append(e.left, curve.GenG1.Mul(curve.NewRandomZr(rand)))
		e.right = append(e.right, curve.GenG1.Mul(curve.NewRandomZr(rand)))
	}
	e.P = curve.GenG1.Mul(curve.NewRandomZr(rand))
	e.Q = curve.GenG1.Mul(curve.NewRandomZr(rand))
	for _, v := range e.values {
		bf := curve.NewRandomZr(rand)
		c := e.ped[0].Mul(curve.NewZrFromUint64(v))
		c.Add(e.ped[1].Mul(bf))
		e.bfs = append(e.bfs, bf)
		e.coms = append(e.coms, c)
	}

	return e
}

func (e *rcEnv) prover(provider executor.ExecutorProvider) *RangeCorrectnessProver {
	return NewRangeCorrectnessProver(e.coms, e.values, e.bfs, e.ped, e.left, e.right, e.P, e.Q, e.bitLength, e.rounds, e.curve, provider)
}

func (e *rcEnv) verifier(provider executor.ExecutorProvider, coms []*math.G1) *RangeCorrectnessVerifier {
	v := NewRangeCorrectnessVerifier(e.ped, e.left, e.right, e.P, e.Q, e.bitLength, e.rounds, e.curve, provider)
	v.Commitments = coms

	return v
}

func TestRangeCorrectnessRequiresTranscript(t *testing.T) {
	e := newRCEnv(t)
	_, err := e.prover(nil).Prove()
	require.ErrorIs(t, err, fiatshamir.ErrMissingTranscript)

	rc, err := e.prover(nil).WithTranscript(testRoot(e.curve)).Prove()
	require.NoError(t, err)
	require.ErrorIs(t, e.verifier(nil, e.coms).Verify(rc), fiatshamir.ErrMissingTranscript)

	// The single range prover/verifier too.
	_, err = NewRangeProver(e.coms[0], e.values[0], e.ped, e.bfs[0], e.left, e.right, e.P, e.Q, e.rounds, e.bitLength, e.curve, nil).Prove()
	require.ErrorIs(t, err, fiatshamir.ErrMissingTranscript)
	err = NewRangeVerifier(e.coms[0], e.ped, e.left, e.right, e.P, e.Q, e.rounds, e.bitLength, e.curve, nil).Verify(rc.Proofs[0])
	require.ErrorIs(t, err, fiatshamir.ErrMissingTranscript)
}

func TestRangeCorrectnessIsBoundToItsRoot(t *testing.T) {
	e := newRCEnv(t)
	rc, err := e.prover(nil).WithTranscript(testRoot(e.curve)).Prove()
	require.NoError(t, err)
	require.NoError(t, e.verifier(nil, e.coms).WithTranscript(testRoot(e.curve)).Verify(rc))

	otherPP, err := fiatshamir.NewSystemTranscript(e.curve, []byte("other pp"), nil)
	require.NoError(t, err)
	otherAction := testRoot(e.curve)
	otherAction.AbsorbLabeled("action", []byte("another aggregator statement"))
	for name, root := range map[string]*fiatshamir.Transcript{"other pp hash": otherPP, "other aggregator statement": otherAction} {
		require.Error(t, e.verifier(nil, e.coms).WithTranscript(root).Verify(rc), name)
	}
}

func TestRangeCorrectnessIsBoundToOutputPositions(t *testing.T) {
	e := newRCEnv(t)
	rc, err := e.prover(nil).WithTranscript(testRoot(e.curve)).Prove()
	require.NoError(t, err)

	// Swap both the proofs and the commitments: each proof still matches its commitment, so only
	// the output index absorbed into each clone tells the positions apart.
	swapped := &RangeCorrectness{Proofs: []*RangeProof{rc.Proofs[1], rc.Proofs[0]}}
	err = e.verifier(nil, []*math.G1{e.coms[1], e.coms[0]}).WithTranscript(testRoot(e.curve)).Verify(swapped)
	require.Error(t, err)
}

func TestRangeCorrectnessDoesNotChangeItsRoot(t *testing.T) {
	e := newRCEnv(t)
	root := testRoot(e.curve)
	before := root.State()
	_, err := e.prover(nil).WithTranscript(root).Prove()
	require.NoError(t, err)
	require.Equal(t, before, root.State(), "RangeCorrectness must clone its root, never absorb into it")
}

func TestRangeCorrectnessIsIndependentOfTheExecutor(t *testing.T) {
	e := newRCEnv(t)
	providers := map[string]executor.ExecutorProvider{
		"serial":    executor.SerialProvider{},
		"unbounded": executor.UnboundedProvider{},
	}
	for pn, p := range providers {
		rc, err := e.prover(p).WithTranscript(testRoot(e.curve)).Prove()
		require.NoError(t, err)
		for vn, v := range providers {
			require.NoError(t, e.verifier(v, e.coms).WithTranscript(testRoot(e.curve)).Verify(rc), "prove %s, verify %s", pn, vn)
		}
	}
}

func TestIPAAbsorbsItsDomainLabel(t *testing.T) {
	c := math.Curves[math.BN254]
	g := []*math.G1{c.GenG1, c.GenG1.Mul(c.NewZrFromInt(2))}
	h := []*math.G1{c.GenG1.Mul(c.NewZrFromInt(3)), c.GenG1.Mul(c.NewZrFromInt(4))}
	Q, com, ip := c.GenG1.Mul(c.NewZrFromInt(5)), c.GenG1.Mul(c.NewZrFromInt(6)), c.NewZrFromInt(7)

	labeled := testRoot(c)
	require.NoError(t, absorbIPAStatement(labeled, h, g, Q, com, ip))

	// The same statement without the label (the previous encoding) gives a different state.
	unlabeled := testRoot(c)
	genBytes, err := common.GetG1Array(h, g, []*math.G1{Q, com}).Bytes()
	require.NoError(t, err)
	unlabeled.Absorb(genBytes)
	unlabeled.Absorb(ip.Bytes())
	require.NotEqual(t, unlabeled.State(), labeled.State())

	// And the statement is still bound: another commitment gives another state.
	other := testRoot(c)
	require.NoError(t, absorbIPAStatement(other, h, g, Q, c.GenG1, ip))
	require.NotEqual(t, labeled.State(), other.State())
}
