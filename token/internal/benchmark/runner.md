# Go Benchmark Runner

This package provides a robust, high-precision benchmark runner for Go applications. 
It goes beyond standard Go testing benchmarks by offering detailed statistical analysis, memory profiling, latency distribution visualization, and automated health checks.

## Overview

The `benchmark` package is designed to measure the performance of a specific operation (the "unit of work") under concurrent load. 
It orchestrates the execution of this work across multiple goroutines, captures precise latency data, and generates a comprehensive report.

## Key Features

*   **Concurrent Execution**: Runs the benchmark across a user-defined number of workers (goroutines).
*   **Open-Loop & Closed-Loop Modes**:
    *   **Closed-Loop**: Workers run as fast as possible (standard benchmark).
    *   **Open-Loop (Rate-Limited)**: Workers pace operations to a target total ops/sec rate. Note: latency is measured per `work()` call rather than from scheduled arrival time, so queueing delay under saturation (Coordinated Omission) is not accumulated.
*   **Time Series Visualization**: Generates a "Sparkline" graph of throughput over time to detect performance degradation or cold starts.
*   **Two-Phase Measurement**:
    *   **Phase 1 (Memory)**: Runs serially in isolation to accurately measure heap allocations per operation without concurrency noise.
    *   **Phase 2 (Throughput/Latency)**: Runs concurrently to measure real-world throughput and latency distribution.
*   **Low-Overhead Recording**: Uses pre-allocated memory chunks to record latency data, ensuring the measuring process itself doesn't trigger Garbage Collection (GC) or skew results.
*   **High-Precision Statistics**: Calculates **P99.9**, **P99.99**, IQR, Jitter, and Coefficient of Variation (CV) using exact data (no sampling approximations).
*   **Visual Output**: Generates an ASCII-based latency heatmap and color-coded status indicators directly in the terminal.
*   **Automated Analysis**: Provides "Analysis & Recommendations" at the end of the run, flagging issues like high variance, GC pressure, or unstable tail latencies.

## Usage

The core entry point is the generic `RunBenchmark` function, which accepts a `Config` object to control execution parameters.

### Function Signature

```
// Config controls the benchmark execution.
type Config struct {
Workers        int           // Number of concurrent goroutines
Duration       time.Duration // Time to record execution
WarmupDuration time.Duration // Time to run before recording
RateLimit      float64       // Total Ops/Sec limit (0 = Unlimited/Closed-Loop)
}

// RunBenchmark executes the benchmark.
// T is the type of data created by setup() and passed to work().
func RunBenchmark[T any](
cfg Config,                   // Configuration object
setup func() T,               // Function to prepare per-worker state once before the loop
work func(T) error,           // The function to benchmark
) Result
```

### Example

```
package main

import (
"time"

"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
"your/package/benchmark" // Import the runner
)

func main() {
// Define the configuration
cfg := benchmark.Config{
Workers:        10,            // 10 concurrent workers
Duration:       5*time.Second, // Run for 5 seconds
WarmupDuration: 1*time.Second, // Warmup to stabilize pools/JIT
RateLimit:      0,             // 0 = Full Speed (Closed-Loop)
}

    // Run the benchmark
    result := benchmark.RunBenchmark(
        cfg,
        func() int {        // Setup: Prepare data (not timed)
            // Example: Create a payload or connection
            return 42 
        },
        func(input int) error {   // Work: The operation to measure (timed)
            // Simulate work
            if process(input) != nil {
                return errors.New("failed")
            }
            return nil
        },
    )

    // Print the detailed report to stdout
    result.Print()
}
```

## Output Breakdown

The `Result.Print()` method outputs a structured report divided into several sections:

### 1. Main Metrics
Basic throughput and volume statistics.
*   **Total Ops**: Total number of operations completed.
*   **Real Throughput**: Observed operations per second (Wall Clock).
*   **Pure Throughput**: Theoretical maximum throughput (excludes overhead).
*   **Overhead**: Calculates the percentage of time lost to coordination or setup costs.

### 2. Latency Distribution
A detailed look at how long operations took.
*   **P50, P95, P99**: Standard percentiles.
*   **P99.9, P99.99**: Critical tail latency metrics for SLA verification.
*   **Tail Latency Check**: Compares Max Latency to P99 to identify extreme outliers (e.g., "Max is 12x P99").

### 3. Stability Metrics
Measures how consistent the system is.
*   **Std Dev**: Standard deviation of latencies.
*   **IQR (Interquartile Range)**: A measure of spread that is robust against outliers (difference between P75 and P25).
*   **Jitter**: The average change in latency between consecutive operations on the same worker.
*   **CV (Coefficient of Variation)**: `StdDev / Mean`. Used to grade stability (e.g., <5% is "Excellent").

### 4. Memory, GC & Runtime Health
*   **Memory**: Bytes allocated per operation (Phase 1).
*   **Allocs**: Number of heap allocations per operation (Phase 1).
*   **Alloc Rate**: Total memory pressure on the system in MB/s.
*   **Heap Inuse Delta**: Net change in `HeapInuse` bytes across the recorded window.
*   **GC Overhead & Pause**: Percentage of wall-clock time lost to Stop-The-World GC pauses, total STW pause time, and max single STW pause.
*   **GC CPU**: Total GC CPU share (STW + concurrent mark/assist) of completed GC cycles across the recorded window (`Duration * GOMAXPROCS`) via `runtime/metrics`.
*   **CPU Utilization**: Active percentage of recorded-window `GOMAXPROCS` CPU time consumed by the process (via OS `getrusage` on Unix).
*   **Mutex Wait & Sched Wait P99**: Cumulative goroutine mutex wait time and P99 runnable-queue latency via `runtime/metrics` (always-on, zero hot-path overhead).
*   **Goroutines Created / Leaked**: Peak net goroutines above the post-warmup baseline during recording, and net goroutines still running above that baseline (excluding workers and monitor) after workers exit.
*   **Worker Ops (Min/Max)**: Fewest and most operations completed by any single worker (shown when `Workers > 1`).

> **Opt-in Profiling (`-profile`)**: Running tests/benchmarks with `-profile` captures `<test>_cpu.pprof`, `<test>_heap.pprof`, `<test>_mutex.pprof`, `<test>_block.pprof`, `<test>_goroutine.pprof`, and `<test>_trace.out` under `./profile/` for root-cause attribution (compatible with `cmd/memcheck` and `cmd/traceinspector`).

### 5. Latency Heatmap
An ASCII bar chart visualizing the distribution of latencies. It uses color coding (Green/Yellow/Red) to indicate frequency density.

```
Range           Freq    Distribution Graph
100µs-200µs     500     ██████ (5.0%)
200µs-400µs     8000    ██████████████████████ (80.0%)
...
```

### 6. Throughput Timeline (Sparkline)
A condensed graph showing performance over time (1-second buckets). Helps identify degradation or cold starts.
```
Timeline: [ ▅▇██▆▄ ] (Max: 5000 ops/s)
```

### 7. Analysis & Recommendations
The runner automatically evaluates the results and prints warnings or pass/fail statuses:
*   **[WARN] Low sample size**: If total operations < 5000.
*   **[FAIL] High Variance**: If the Coefficient of Variation > 20%.
*   **[INFO] High Allocations**: If allocations > 100/op (warns about GC pressure).
*   **[CRITICAL] Massive Latency Spikes**: If the Max latency is significantly higher than the P99.

## Limitations & Considerations

While this runner is robust for general application testing, users should be aware of the following constraints:

### 1. Memory Consumption at Scale
The runner retains **every** latency sample in memory to provide precise percentiles (P99, P99.9) without approximation errors.
*   **Impact**: It consumes approximately **80MB of RAM per 10 million operations**.
*   **Constraint**: Running long "soak tests" (e.g., billions of operations) may trigger an Out-Of-Memory (OOM) crash.

### 2. Per-Worker "Setup" Function
The `setup()` function runs once per worker goroutine before the start barrier, so all workers finish initializing before warmup, goroutine-baseline capture, and recording begin.
*   **Impact**: `setup()` time is excluded from both *Latency* and *Real Throughput* metrics, and persistent goroutines spawned by `setup()` are included in the pre-recording baseline.
*   **Constraint**: Ensure `work(d)` does not rely on fresh state per call unless it resets or allocates it itself.

### 3. Nanosecond Precision
The runner uses standard `time.Now()` and `time.Since()`.
*   **Constraint**: For operations taking less than **50-100ns** (like simple arithmetic), the overhead of the timer itself becomes significant. This runner is best suited for operations in the microsecond/millisecond range (e.g., DB queries, API calls, cryptographic functions).

### 4. Coarse Histogram
The visualization is hardcoded to 20 buckets using an exponential scale.
*   **Constraint**: You cannot "zoom in" to a specific latency range or change the bucket resolution via configuration.

### 5. Stop-Time Latency
The runner signals workers to stop using an atomic flag, but it waits for the current operation to finish.
*   **Constraint**: If a single operation hangs or takes minutes, the benchmark cannot stop immediately when the duration expires. It must wait for stragglers to complete.