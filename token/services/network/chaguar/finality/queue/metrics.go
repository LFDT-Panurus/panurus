/*

Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0

*/

package queue

import (
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
)

// queueMetrics holds the instrumentation for the eventQueue.
type queueMetrics struct {
	// PendingEvents is a gauge tracking how many events are waiting to be taken
	// by a worker. It is raised before an event is handed to the buffer and
	// lowered when a worker takes it, or when the event is not accepted, so it
	// returns to zero once the queue drains. Raising it before the send keeps a
	// worker from lowering it first and driving it negative; the trade-off is
	// that an EnqueueBlocking caller blocked on a full buffer is already
	// counted, so the gauge can exceed QueueSize, and a value above QueueSize
	// means producers are waiting for space.
	PendingEvents metrics.Gauge
	// EnqueueDrops counts the total number of events dropped because the queue
	// was full at the time of a non-blocking Enqueue call.
	EnqueueDrops metrics.Counter
	// ProcessingErrors counts the total number of errors returned by
	// event.Process inside worker goroutines.
	ProcessingErrors metrics.Counter
	// ProcessingDuration is a histogram of successful event processing times in
	// worker goroutines, measured in seconds. Only recorded on success; error
	// paths are already counted by ProcessingErrors.
	ProcessingDuration metrics.Histogram
}

func newMetrics(p metrics.Provider) *queueMetrics {
	if p == nil {
		p = &noopProvider{}
	}

	return &queueMetrics{
		PendingEvents: p.NewGauge(metrics.GaugeOpts{
			Name: "finality_queue_pending_events",
			Help: "Number of finality events waiting for a worker, including EnqueueBlocking callers blocked on a full buffer, so it can exceed the queue size",
		}),
		EnqueueDrops: p.NewCounter(metrics.CounterOpts{
			Name: "finality_queue_enqueue_drops_total",
			Help: "Total number of finality events dropped because the queue was full",
		}),
		ProcessingErrors: p.NewCounter(metrics.CounterOpts{
			Name: "finality_queue_processing_errors_total",
			Help: "Total number of errors returned by event.Process in worker goroutines",
		}),
		ProcessingDuration: p.NewHistogram(metrics.HistogramOpts{
			Name:                           "finality_queue_processing_duration_seconds",
			Help:                           "Histogram of successful event processing time in worker goroutines (seconds)",
			Buckets:                        []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
			NativeHistogramBucketFactor:    1.1,
			NativeHistogramMaxBucketNumber: 100,
		}),
	}
}

// NewMetrics creates a new queueMetrics instance with the given provider.
// It is exported so that the metrics reference guard can instantiate the queue
// instrumentation without starting a worker pool; see
// docs/development/metrics.md.
func NewMetrics(p metrics.Provider) *queueMetrics {
	return newMetrics(p)
}

// noopProvider is a metrics.Provider that discards all observations.
// It is used when no provider is configured (e.g. in tests).
type noopProvider struct{}

func (p *noopProvider) NewCounter(_ metrics.CounterOpts) metrics.Counter { return &noopCounter{} }
func (p *noopProvider) NewGauge(_ metrics.GaugeOpts) metrics.Gauge       { return &noopGauge{} }
func (p *noopProvider) NewHistogram(_ metrics.HistogramOpts) metrics.Histogram {
	return &noopHistogram{}
}

type noopCounter struct{}

func (c *noopCounter) With(_ ...string) metrics.Counter { return c }
func (c *noopCounter) Add(_ float64)                    {}

type noopGauge struct{}

func (g *noopGauge) With(_ ...string) metrics.Gauge { return g }
func (g *noopGauge) Add(_ float64)                  {}
func (g *noopGauge) Set(_ float64)                  {}

type noopHistogram struct{}

func (h *noopHistogram) With(_ ...string) metrics.Histogram { return h }
func (h *noopHistogram) Observe(_ float64)                  {}
