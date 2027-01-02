/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package ratelimit

import (
	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
)

// componentLabel is the bounded-cardinality label identifying which endorsement ingress
// component (e.g. fsc_endorser, evm_endorser) recorded a denial or failure penalty.
const componentLabel = "component"

// limiterMetrics are the Prometheus metrics of the per-peer verification rate limiter.
//
// The provider passed to newMetrics must be the process-wide metrics.Provider, not a
// TMS-scoped provider (metrics.NewTMSProvider), because the limiter is shared node-wide
// across all token management services. Per-peer IDs and token pseudonyms (such as nymEID)
// are never placed in metric labels to keep cardinality bounded and preserve anonymity.
type limiterMetrics struct {
	// Denied counts ingress requests rejected before expensive signature verification
	// because the remote peer exhausted its failure-weighted allowance.
	Denied metrics.Counter
	// Penalties counts verification failures charged against a peer's bucket.
	Penalties metrics.Counter
	// BucketsActive is the number of live per-peer buckets held by the limiter.
	BucketsActive metrics.Gauge
}

// newMetrics returns the verification rate limiter metrics. A nil provider yields metrics
// that discard everything.
func newMetrics(p metrics.Provider) *limiterMetrics {
	if p == nil {
		p = &disabled.Provider{}
	}

	return &limiterMetrics{
		Denied: p.NewCounter(metrics.CounterOpts{
			Name:       "denied_total",
			Help:       "Total number of endorsement requests denied by the per-peer verification rate limiter",
			LabelNames: []string{componentLabel},
		}),
		Penalties: p.NewCounter(metrics.CounterOpts{
			Name:       "penalties_total",
			Help:       "Total number of verification failure penalties recorded by the per-peer rate limiter",
			LabelNames: []string{componentLabel},
		}),
		BucketsActive: p.NewGauge(metrics.GaugeOpts{
			Name: "buckets_active",
			Help: "Number of live per-peer buckets held by the verification rate limiter",
		}),
	}
}
