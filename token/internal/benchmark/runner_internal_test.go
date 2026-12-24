/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package benchmark

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mathlib "github.com/IBM/mathlib"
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
		0, 0,
		runtimeStats{},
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
		0, 0,
		runtimeStats{},
	)

	assert.Equal(t, uint64(0), res.OpsTotal)
	assert.Equal(t, 1, res.GoRoutines)
	assert.Equal(t, time.Second, res.Duration)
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
	cases := GenerateCases([]uint64{32}, []mathlib.CurveID{mathlib.BN254}, nil, []int{1, 2}, nil)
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

	t.Run("GoBenchmarkParallel_DedicatedEnvPerGoroutine", func(t *testing.T) {
		type mutableEnv struct {
			inUse atomic.Bool
			hits  int // non-atomic: -race fails if shared across goroutines
		}
		var failed atomic.Bool
		testing.Benchmark(func(b *testing.B) {
			b.Helper()
			bt := NewTest[*mutableEnv](cases[:1])
			bt.GoBenchmarkParallel(b, func(c *Case) (*mutableEnv, error) {
				return &mutableEnv{}, nil
			}, func(ctx context.Context, env *mutableEnv) error {
				if !env.inUse.CompareAndSwap(false, true) {
					return errors.New("env shared concurrently across goroutines")
				}
				env.hits++
				env.inUse.Store(false)

				return nil
			})
			failed.Store(b.Failed())
		})
		assert.False(t, failed.Load(), "each parallel goroutine must receive its own env when -setup_samples=0")
	})
}

func TestSanitizeProfileName(t *testing.T) {
	assert.Equal(t, "TestFoo_bar_baz", sanitizeProfileName("TestFoo/bar baz"))
	assert.Equal(t, "TestFoo_bar_baz", sanitizeProfileName(`TestFoo\bar:baz`))
	assert.Equal(t, "cpu", sanitizeProfileName(""))
}

func TestComputeGCStats_MaxPauseAndHeapDelta(t *testing.T) {
	mStart := runtime.MemStats{
		NumGC:        2,
		PauseTotalNs: 100,
		HeapInuse:    1024,
	}
	mEnd := runtime.MemStats{
		NumGC:        5,
		PauseTotalNs: 100 + 2_000_000 + 5_000_000 + 1_000_000,
		HeapInuse:    4096,
	}
	// Ring buffer entries for GC cycles #3 (idx 2), #4 (idx 3), #5 (idx 4)
	mEnd.PauseNs[2] = 2_000_000
	mEnd.PauseNs[3] = 5_000_000
	mEnd.PauseNs[4] = 1_000_000

	gc := computeGCStats(mStart, mEnd, time.Second)
	assert.Equal(t, uint32(3), gc.numGC)
	assert.Equal(t, 5*time.Millisecond, gc.pauseMax)
	assert.Equal(t, int64(3072), gc.heapInuseDelta)
}

func TestComputeRuntimeStatsAndHistogramDelta(t *testing.T) {
	before := runtimeSnapshot{
		processCPU: 10 * time.Second,
		hasProcCPU: true,
		cpuGC:      0.5,
		mutexWait:  1.0,
		schedLatencies: &metrics.Float64Histogram{
			Counts:  []uint64{10, 5, 1},
			Buckets: []float64{0, 0.001, 0.01, math.Inf(1)},
		},
	}
	after := runtimeSnapshot{
		processCPU: 13 * time.Second, // +3.0s CPU over 1s * 4 procs = 4.0s avail => 75% utilization
		hasProcCPU: true,
		cpuGC:      1.5,  // +1.0s gc over 4.0s avail => 25% GC CPU
		mutexWait:  1.25, // +250ms mutex wait
		schedLatencies: &metrics.Float64Histogram{
			Counts:  []uint64{10 + 98, 5 + 2, 1}, // delta: 98 in [0, 1ms), 2 in [1ms, 10ms) => P99 in [1ms, 10ms) => 10ms
			Buckets: []float64{0, 0.001, 0.01, math.Inf(1)},
		},
	}

	rs := computeRuntimeStats(before, after, time.Second, 4)
	assert.InDelta(t, 75.0, rs.cpuUtilization, 1e-6)
	assert.InDelta(t, 25.0, rs.gcCPUFraction, 1e-6)
	assert.Equal(t, 250*time.Millisecond, rs.mutexWaitTotal)
	assert.Equal(t, 10*time.Millisecond, rs.schedLatencyP99)
}

func TestRunBenchmark_CPUUtilizationMeasuresRecordedWindow(t *testing.T) {
	if _, ok := readProcessCPUTime(); !ok {
		t.Skip("process CPU time unavailable on this platform")
	}

	prevGC := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(prevGC)

	res, err := runBenchmark(
		NewConfig(1, 100*time.Millisecond, 10*time.Millisecond),
		defaultMonitorTick,
		func() (int, error) { return 0, nil },
		func(int) error {
			// Pure CPU work with zero allocations (0 GC cycles during recording).
			sum := 0
			for i := range 10_000 {
				sum += i * i
			}
			_ = sum

			return nil
		},
	)
	require.NoError(t, err)
	assert.Zero(t, res.NumGC)
	assert.Positive(t, res.CPUUtilization, "CPU utilization should be positive during CPU-bound recording even with 0 GC cycles")
}

func TestRunBenchmark_GoroutinesLeaked(t *testing.T) {
	t.Run("NoFalsePositivesWithManyWorkersAndSetupGoroutine", func(t *testing.T) {
		stop := make(chan struct{})
		t.Cleanup(func() { close(stop) })

		res, err := runBenchmark(
			NewConfig(16, 80*time.Millisecond, 20*time.Millisecond),
			defaultMonitorTick,
			func() (int, error) {
				// Simulate a persistent per-worker resource (e.g., connection pool) created in setup.
				go func() { <-stop }()

				return 1, nil
			},
			func(int) error {
				time.Sleep(time.Millisecond)

				return nil
			},
		)
		require.NoError(t, err)
		assert.Equal(t, int64(0), res.GoRoutinesLeaked)
	})

	t.Run("NoFalsePositivesWithZeroWarmupAndSetupGoroutine", func(t *testing.T) {
		stop := make(chan struct{})
		t.Cleanup(func() { close(stop) })

		res, err := runBenchmark(
			NewConfig(4, 60*time.Millisecond, 0),
			defaultMonitorTick,
			func() (int, error) {
				time.Sleep(10 * time.Millisecond)
				go func() { <-stop }()

				return 1, nil
			},
			func(int) error {
				time.Sleep(time.Millisecond)

				return nil
			},
		)
		require.NoError(t, err)
		assert.Equal(t, int64(0), res.GoRoutinesLeaked)
	})

	t.Run("DetectsActualLeak", func(t *testing.T) {
		stop := make(chan struct{})
		t.Cleanup(func() { close(stop) })

		var (
			setupCalls  atomic.Int64
			phase2Start atomic.Int64
			leakOnce    sync.Once
		)
		res, err := runBenchmark(
			NewConfig(1, 100*time.Millisecond, 20*time.Millisecond),
			defaultMonitorTick,
			func() (int, error) {
				// Phase 1 calls setup once; Phase 2 worker calls setup next.
				if setupCalls.Add(1) == 2 {
					phase2Start.Store(time.Now().UnixNano())
				}

				return 1, nil
			},
			func(int) error {
				time.Sleep(time.Millisecond)
				startNs := phase2Start.Load()
				if startNs > 0 && time.Since(time.Unix(0, startNs)) >= 30*time.Millisecond {
					leakOnce.Do(func() {
						go func() { <-stop }()
					})
				}

				return nil
			},
		)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, res.GoRoutinesLeaked, int64(1))
	})
}

func TestAggregateWorkerLatencies_MinMaxOps(t *testing.T) {
	w1 := workerStats{head: &chunk{idx: 2}}
	w2 := workerStats{head: &chunk{idx: 5}}
	w3 := workerStats{head: &chunk{idx: 3}}

	totalOps, minOps, maxOps, _, _, _, _ := aggregateWorkerLatencies([]workerStats{w1, w2, w3}, 10)
	assert.Equal(t, uint64(10), totalOps)
	assert.Equal(t, uint64(2), minOps)
	assert.Equal(t, uint64(5), maxOps)
}

func TestStartProfileInDir_WritesAllArtifacts(t *testing.T) {
	dir := t.TempDir()
	stop := startProfileInDir(t, dir)
	time.Sleep(10 * time.Millisecond)
	stop()

	prefix := sanitizeProfileName(t.Name())
	for _, suffix := range []string{
		"_cpu.pprof",
		"_heap.pprof",
		"_mutex.pprof",
		"_block.pprof",
		"_goroutine.pprof",
		"_trace.out",
	} {
		path := filepath.Join(dir, prefix+suffix)
		info, err := os.Stat(path)
		require.NoError(t, err, "expected profile artifact %s", suffix)
		assert.Positive(t, info.Size(), "expected non-empty profile artifact %s", suffix)
	}
}
