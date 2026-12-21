/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package benchmark

import (
	"math"
	"runtime/metrics"
	"time"
)

const (
	metricCPUTotal     = "/cpu/classes/total:cpu-seconds"
	metricCPUIdle      = "/cpu/classes/idle:cpu-seconds"
	metricCPUGC        = "/cpu/classes/gc/total:cpu-seconds"
	metricMutexWait    = "/sync/mutex/wait/total:seconds"
	metricSchedLatency = "/sched/latencies:seconds"
)

type runtimeSnapshot struct {
	cpuTotal       float64
	cpuIdle        float64
	cpuGC          float64
	mutexWait      float64
	schedLatencies *metrics.Float64Histogram
}

type runtimeStats struct {
	cpuUtilization  float64
	gcCPUFraction   float64
	mutexWaitTotal  time.Duration
	schedLatencyP99 time.Duration
}

func readRuntimeSnapshot() runtimeSnapshot {
	samples := []metrics.Sample{
		{Name: metricCPUTotal},
		{Name: metricCPUIdle},
		{Name: metricCPUGC},
		{Name: metricMutexWait},
		{Name: metricSchedLatency},
	}
	metrics.Read(samples)

	var snap runtimeSnapshot
	if samples[0].Value.Kind() == metrics.KindFloat64 {
		snap.cpuTotal = samples[0].Value.Float64()
	}
	if samples[1].Value.Kind() == metrics.KindFloat64 {
		snap.cpuIdle = samples[1].Value.Float64()
	}
	if samples[2].Value.Kind() == metrics.KindFloat64 {
		snap.cpuGC = samples[2].Value.Float64()
	}
	if samples[3].Value.Kind() == metrics.KindFloat64 {
		snap.mutexWait = samples[3].Value.Float64()
	}
	if samples[4].Value.Kind() == metrics.KindFloat64Histogram {
		snap.schedLatencies = cloneHistogram(samples[4].Value.Float64Histogram())
	}

	return snap
}

func cloneHistogram(h *metrics.Float64Histogram) *metrics.Float64Histogram {
	if h == nil {
		return nil
	}
	counts := make([]uint64, len(h.Counts))
	copy(counts, h.Counts)
	buckets := make([]float64, len(h.Buckets))
	copy(buckets, h.Buckets)

	return &metrics.Float64Histogram{
		Counts:  counts,
		Buckets: buckets,
	}
}

func computeRuntimeStats(before, after runtimeSnapshot) runtimeStats {
	var rs runtimeStats

	cpuTotalDelta := after.cpuTotal - before.cpuTotal
	if cpuTotalDelta > 0 {
		cpuIdleDelta := max(after.cpuIdle-before.cpuIdle, 0)
		active := max(cpuTotalDelta-cpuIdleDelta, 0)
		rs.cpuUtilization = min((active/cpuTotalDelta)*100, 100)

		cpuGCDelta := max(after.cpuGC-before.cpuGC, 0)
		rs.gcCPUFraction = min((cpuGCDelta/cpuTotalDelta)*100, 100)
	}

	if mutexDelta := after.mutexWait - before.mutexWait; mutexDelta > 0 {
		rs.mutexWaitTotal = time.Duration(mutexDelta * float64(time.Second))
	}

	rs.schedLatencyP99 = histogramDeltaPercentile(before.schedLatencies, after.schedLatencies, 0.99)

	return rs
}

// histogramDeltaPercentile computes the given percentile (0 < p <= 1) of the
// sample delta between two runtime/metrics Float64Histograms representing
// durations in seconds.
func histogramDeltaPercentile(before, after *metrics.Float64Histogram, p float64) time.Duration {
	if after == nil || len(after.Counts) == 0 || len(after.Buckets) < len(after.Counts)+1 {
		return 0
	}

	var total uint64
	deltas := make([]uint64, len(after.Counts))
	for i, afterCount := range after.Counts {
		var beforeCount uint64
		if before != nil && i < len(before.Counts) {
			beforeCount = before.Counts[i]
		}
		if afterCount > beforeCount {
			d := afterCount - beforeCount
			deltas[i] = d
			total += d
		}
	}
	if total == 0 {
		return 0
	}

	target := uint64(math.Ceil(p * float64(total)))
	if target == 0 {
		target = 1
	}

	var cum uint64
	for i, d := range deltas {
		cum += d
		if cum >= target {
			val := after.Buckets[i+1]
			if math.IsInf(val, 1) {
				val = after.Buckets[i]
			}
			if val <= 0 || math.IsInf(val, -1) || math.IsNaN(val) {
				return 0
			}

			return time.Duration(val * float64(time.Second))
		}
	}

	return 0
}
