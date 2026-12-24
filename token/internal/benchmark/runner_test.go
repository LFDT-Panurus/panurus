/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package benchmark_test

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/internal/benchmark"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunBenchmark(t *testing.T) {
	setup := func() []byte {
		return make([]byte, 256)
	}

	work := func(data []byte) error {
		time.Sleep(500 * time.Microsecond)
		_ = len(data)

		return nil
	}

	res := benchmark.RunBenchmark(benchmark.NewConfig(2, 150*time.Millisecond, 20*time.Millisecond), setup, work)

	assert.Equal(t, 2, res.GoRoutines)
	assert.Positive(t, res.OpsTotal)
	assert.Positive(t, res.WorkerMinOps)
	assert.GreaterOrEqual(t, res.WorkerMaxOps, res.WorkerMinOps)
	assert.Zero(t, res.ErrorCount)
	assert.Zero(t, res.ErrorRate)
	assert.GreaterOrEqual(t, res.MaxLatency, res.P99Latency)
	assert.GreaterOrEqual(t, res.P99Latency, res.P50Latency)
	assert.GreaterOrEqual(t, res.P50Latency, res.MinLatency)
	assert.NotEmpty(t, res.Histogram)

	var buf bytes.Buffer
	res.Fprint(&buf)
	out := buf.String()
	assert.Contains(t, out, "Real Throughput")
	assert.Contains(t, out, "P99.99")
	assert.Contains(t, out, "Heap Inuse Delta")
	assert.Contains(t, out, "GC CPU")
	assert.Contains(t, out, "CPU Utilization")
	assert.Contains(t, out, "Mutex Wait")
	assert.Contains(t, out, "Sched Wait P99")
	assert.Contains(t, out, "Goroutines Leaked")
	assert.Contains(t, out, "Worker Ops (Min/Max)")
}

func TestRunBenchmark_ErrorRate(t *testing.T) {
	var counter atomic.Uint64
	workErr := errors.New("simulated failure")

	res := benchmark.RunBenchmark(
		benchmark.NewConfig(1, 150*time.Millisecond, 10*time.Millisecond),
		func() int { return 1 },
		func(int) error {
			time.Sleep(500 * time.Microsecond)
			if counter.Add(1)%2 == 0 {
				return workErr
			}

			return nil
		},
	)

	require.Positive(t, res.OpsTotal)
	assert.Positive(t, res.ErrorCount)
	assert.InDelta(t, 50.0, res.ErrorRate, 15.0)
}

func TestRunBenchmark_RateLimit(t *testing.T) {
	cfg := benchmark.Config{
		Workers:        1,
		Duration:       150 * time.Millisecond,
		WarmupDuration: 10 * time.Millisecond,
		RateLimit:      50, // ~7-8 ops in 150ms
	}

	res := benchmark.RunBenchmark(cfg, func() int { return 0 }, func(int) error {
		return nil
	})

	require.Positive(t, res.OpsTotal)
	assert.LessOrEqual(t, res.OpsTotal, uint64(30))
}

func TestResult_FprintSparkline(t *testing.T) {
	res := benchmark.Result{
		Config:     benchmark.NewConfig(1, 2*time.Second, 0),
		GoRoutines: 1,
		OpsTotal:   100,
		Duration:   2 * time.Second,
		Timeline: []benchmark.TimePoint{
			{Timestamp: 1 * time.Second, OpsSec: 40},
			{Timestamp: 2 * time.Second, OpsSec: 60},
		},
	}

	var buf bytes.Buffer
	res.Fprint(&buf)
	out := buf.String()
	assert.Contains(t, out, "--- Throughput Timeline ---")
	assert.Contains(t, out, "Timeline: [")
	assert.Contains(t, out, "(Max: 60 ops/s)")
}
