/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package benchmark

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	math "github.com/IBM/mathlib"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnalyzeResults_ZeroLatencyDoesNotPanic(t *testing.T) {
	c := &chunk{idx: 3} // all zero durations
	workers := []workerStats{{head: c}}

	res := analyzeResults(
		NewConfig(1, time.Second, 0),
		workers,
		0, 0,
		runtime.MemStats{}, runtime.MemStats{},
		time.Second,
		nil,
		0,
	)

	assert.Equal(t, uint64(3), res.OpsTotal)
	assert.Equal(t, time.Duration(0), res.MinLatency)
	assert.Equal(t, time.Duration(0), res.MaxLatency)
	assert.Equal(t, time.Duration(0), res.AvgLatency)
	assert.Len(t, res.Histogram, 1)
	assert.Equal(t, 3, res.Histogram[0].Count)
}

func TestAnalyzeResults_ZeroOps(t *testing.T) {
	res := analyzeResults(
		NewConfig(1, time.Second, 0),
		[]workerStats{{head: &chunk{}}},
		0, 0,
		runtime.MemStats{}, runtime.MemStats{},
		time.Second,
		nil,
		0,
	)

	assert.Equal(t, uint64(0), res.OpsTotal)
	assert.InDelta(t, 100.0, res.ErrorRate, 1e-9)
}

func TestCalcHistogramImproved_MinEqualsMax(t *testing.T) {
	val := 100 * time.Millisecond
	buckets := calcHistogramImproved([]time.Duration{val, val}, val, val, 20)
	require.Len(t, buckets, 1)
	assert.Equal(t, val, buckets[0].LowBound)
	assert.Equal(t, val, buckets[0].HighBound)
	assert.Equal(t, 2, buckets[0].Count)

	assert.Nil(t, calcHistogramImproved([]time.Duration{val}, val, val, 0))
	assert.Nil(t, calcHistogramImproved(nil, val, val, 20))

	// Zero min with 1ns max falls back to a single bucket preserving the original 0ns lower bound.
	zeroBuckets := calcHistogramImproved([]time.Duration{0, time.Nanosecond}, 0, time.Nanosecond, 20)
	require.Len(t, zeroBuckets, 1)
	assert.Equal(t, time.Duration(0), zeroBuckets[0].LowBound)
	assert.Equal(t, time.Nanosecond, zeroBuckets[0].HighBound)
	assert.Equal(t, 2, zeroBuckets[0].Count)
}

func TestRunBenchmark_MonitorGoroutineNotCountedInBaseline(t *testing.T) {
	res, err := runBenchmark(
		NewConfig(1, 120*time.Millisecond, 10*time.Millisecond),
		20*time.Millisecond,
		func() (int, error) { return 1, nil },
		func(int) error {
			time.Sleep(500 * time.Microsecond)

			return nil
		},
	)
	require.NoError(t, err)
	require.NotEmpty(t, res.Timeline, "expected monitorTimeline to tick at least once")
	assert.Equal(t, int64(0), res.GoRoutinesCreated)
}

func TestRunBenchmark_SetupErrorFailsFast(t *testing.T) {
	setupErr := errors.New("setup failed")

	t.Run("Phase1", func(t *testing.T) {
		start := time.Now()
		_, err := runBenchmark(
			NewConfig(2, 5*time.Second, 5*time.Second),
			defaultMonitorTick,
			func() (int, error) { return 0, setupErr },
			func(int) error { return nil },
		)
		require.ErrorIs(t, err, setupErr)
		assert.Less(t, time.Since(start), time.Second)
	})

	t.Run("WorkerPhase2", func(t *testing.T) {
		var calls atomic.Int64
		start := time.Now()
		_, err := runBenchmark(
			NewConfig(2, 5*time.Second, 5*time.Second),
			defaultMonitorTick,
			func() (int, error) {
				if calls.Add(1) == 1 {
					// Succeed in Phase 1 (measureMemory), fail in Phase 2 workers.
					return 1, nil
				}

				return 0, setupErr
			},
			func(int) error { return nil },
		)
		require.ErrorIs(t, err, setupErr)
		assert.Less(t, time.Since(start), time.Second)
	})
}

func TestComputeRateLimitInterval_ExtremeRate(t *testing.T) {
	iv := computeRateLimitInterval(Config{Workers: 1, RateLimit: 2e9})
	assert.Equal(t, time.Nanosecond, iv)

	assert.Equal(t, time.Duration(0), computeRateLimitInterval(Config{Workers: 1, RateLimit: 0}))
}

func TestComputeGCStats_ZeroDuration(t *testing.T) {
	gc := computeGCStats(runtime.MemStats{}, runtime.MemStats{}, 0)
	assert.Zero(t, gc.gcOverhead)
	assert.Zero(t, gc.allocRate)
}

func TestGenerateCasesAndDefaults(t *testing.T) {
	cases := GenerateCases([]uint64{32}, []math.CurveID{math.BN254}, nil, []int{1, 2}, nil)
	require.Len(t, cases, 2)
	assert.Equal(t, runtime.NumCPU(), cases[0].BenchmarkCase.Workers)
	assert.Equal(t, 0, cases[0].BenchmarkCase.NumInputs)
	assert.Equal(t, 1, cases[0].BenchmarkCase.NumOutputs)
	assert.Equal(t, 2, cases[1].BenchmarkCase.NumOutputs)

	bits, curves, defCases, err := GenerateCasesWithDefaults()
	require.NoError(t, err)
	assert.NotEmpty(t, bits)
	assert.NotEmpty(t, curves)
	assert.NotEmpty(t, defCases)
}

func TestGoBenchmarkAndParallel(t *testing.T) {
	origSamples := *setupSamples
	defer func() { *setupSamples = origSamples }()
	*setupSamples = 0

	cases := []TestCase{
		{Name: "case1", BenchmarkCase: &Case{Workers: 1, Bits: 32}},
		{Name: "case2", BenchmarkCase: &Case{Workers: 1, Bits: 64}},
	}

	t.Run("GoBenchmark", func(t *testing.T) {
		var envCalls atomic.Int64
		res := testing.Benchmark(func(b *testing.B) {
			b.Helper()
			bt := NewTest[uint64](cases[:1])
			bt.GoBenchmark(b, func(c *Case) (uint64, error) {
				envCalls.Add(1)

				return c.Bits, nil
			}, func(ctx context.Context, env uint64) error {
				return nil
			})
		})
		assert.GreaterOrEqual(t, envCalls.Load(), int64(1))
		assert.GreaterOrEqual(t, res.N, 1)
	})

	t.Run("GoBenchmarkParallel_ExcludesSetupTime", func(t *testing.T) {
		var (
			firstWork          atomic.Bool
			elapsedAtFirstWork atomic.Int64
		)
		testing.Benchmark(func(b *testing.B) {
			b.Helper()
			runParallelCase(b, cases[0], func(c *Case) (uint64, error) {
				time.Sleep(30 * time.Millisecond)

				return c.Bits, nil
			}, func(ctx context.Context, env uint64) error {
				if firstWork.CompareAndSwap(false, true) {
					elapsedAtFirstWork.Store(int64(b.Elapsed()))
				}

				return nil
			})
		})
		require.True(t, firstWork.Load(), "expected work to run")
		// With b.ResetTimer(), the 30ms setup sleep is excluded before the first work call.
		assert.Less(t, time.Duration(elapsedAtFirstWork.Load()), 15*time.Millisecond)
	})

	t.Run("GoBenchmarkParallel_WorkErrorSafe", func(t *testing.T) {
		var failed atomic.Bool
		testing.Benchmark(func(b *testing.B) {
			b.Helper()
			bt := NewTest[int](cases[:1])
			bt.GoBenchmarkParallel(b, func(c *Case) (int, error) {
				return 1, nil
			}, func(ctx context.Context, env int) error {
				return errors.New("boom")
			})
			failed.Store(b.Failed())
		})
		assert.True(t, failed.Load(), "expected benchmark to be marked failed on work error")
	})
}

func TestSanitizeProfileName(t *testing.T) {
	assert.Equal(t, "TestFoo_bar_baz", sanitizeProfileName("TestFoo/bar baz"))
	assert.Equal(t, "TestFoo_bar_baz", sanitizeProfileName(`TestFoo\bar:baz`))
	assert.Equal(t, "cpu", sanitizeProfileName(""))
}
