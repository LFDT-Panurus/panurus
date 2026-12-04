/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package csp

import (
	"testing"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp/executor"
	"github.com/stretchr/testify/require"
)

// rcEnv is a CSP RangeCorrectness setup with two commitments.
type rcEnv struct {
	curve            *math.Curve
	coms             []*math.G1
	values           []uint64
	bfs              []*math.Zr
	ped, left, right []*math.G1
	n                uint64
}

func newRCEnv(t *testing.T) *rcEnv {
	t.Helper()
	curve := math.Curves[math.BN254]
	rand, err := curve.Rand()
	require.NoError(t, err)
	e := &rcEnv{curve: curve, n: 8, values: []uint64{3, 5}}
	e.ped = []*math.G1{curve.HashToG1([]byte("ped-0")), curve.HashToG1([]byte("ped-1"))}
	for i := uint64(0); i <= e.n; i++ {
		e.left = append(e.left, curve.HashToG1([]byte{byte(i), 0}))
		e.right = append(e.right, curve.HashToG1([]byte{byte(i), 1}))
	}
	for _, v := range e.values {
		bf := curve.NewRandomZr(rand)
		e.bfs = append(e.bfs, bf)
		e.coms = append(e.coms, curve.MultiScalarMul(e.ped, []*math.Zr{curve.NewZrFromUint64(v), bf}))
	}

	return e
}

func (e *rcEnv) prover(provider executor.ExecutorProvider) *RangeCorrectnessProver {
	return NewRangeCorrectnessProver(e.coms, e.values, e.bfs, e.ped, e.left, e.right, e.n, e.curve, provider)
}

func (e *rcEnv) verifier(provider executor.ExecutorProvider, coms []*math.G1) *RangeCorrectnessVerifier {
	v := NewRangeCorrectnessVerifier(e.ped, e.left, e.right, e.n, e.curve, provider)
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
	_, err = NewRangeProver(e.coms[0], e.curve.NewZrFromUint64(e.values[0]), e.bfs[0], e.ped, e.left, e.right, e.n, e.curve).Prove()
	require.ErrorIs(t, err, fiatshamir.ErrMissingTranscript)
	err = NewRangeVerifier(e.ped, e.left, e.right, e.coms[0], e.n, e.curve).Verify(rc.Proofs[0])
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

// TestInnerCSPIsBoundToItsRangeProof checks that the inner CSP argument continues the transcript of
// the range proof that contains it: the inner CSP of one range proof does not verify inside another.
func TestInnerCSPIsBoundToItsRangeProof(t *testing.T) {
	e := newRCEnv(t)
	rc, err := e.prover(nil).WithTranscript(testRoot(e.curve)).Prove()
	require.NoError(t, err)

	spliced := *rc.Proofs[0]
	spliced.cspProof = rc.Proofs[1].cspProof
	err = e.verifier(nil, e.coms).WithTranscript(testRoot(e.curve)).Verify(&RangeCorrectness{Proofs: []*RangeProof{&spliced, rc.Proofs[1]}})
	require.Error(t, err)
}
