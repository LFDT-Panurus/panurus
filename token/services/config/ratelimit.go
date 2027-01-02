/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package config

import (
	"math"
	"time"

	"github.com/LFDT-Panurus/panurus/token/core/common/metrics"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/config"
)

// verificationRateLimitPath is the process-wide configuration key holding the per-peer
// failure-weighted verification rate limiter settings (token.validation.rateLimit).
var verificationRateLimitPath = config.Join(RootKey, "validation", "rateLimit")

type verificationRateLimitConfig struct {
	Enabled       *bool    `yaml:"enabled,omitempty"`
	Rate          *float64 `yaml:"rate,omitempty"`
	Burst         *float64 `yaml:"burst,omitempty"`
	BaseCost      *float64 `yaml:"baseCost,omitempty"`
	FailureWeight *float64 `yaml:"failureWeight,omitempty"`
	MaxBuckets    *int     `yaml:"maxBuckets,omitempty"`
	IdleTimeout   string   `yaml:"idleTimeout,omitempty"`
}

func validatePositiveFloat(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return errors.Errorf("invalid %s [%v] for key [%s]: must be a finite positive number", name, v, verificationRateLimitPath)
	}

	return nil
}

func validateNonNegativeFloat(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return errors.Errorf("invalid %s [%v] for key [%s]: must be a finite non-negative number", name, v, verificationRateLimitPath)
	}

	return nil
}

// NewVerificationRateLimiter builds the node-wide per-peer failure-weighted verification rate
// limiter from token.validation.rateLimit. It is enabled by default; setting enabled: false
// returns a nil Limiter (disabling rate limiting). Explicit invalid numeric or duration values
// return a configuration error rather than being silently ignored.
func NewVerificationRateLimiter(cp Provider, mp metrics.Provider) (ratelimit.Limiter, error) {
	c := verificationRateLimitConfig{}
	if cp != nil && cp.IsSet(verificationRateLimitPath) {
		if err := cp.UnmarshalKey(verificationRateLimitPath, &c); err != nil {
			return nil, errors.Wrapf(err, "invalid configuration for key [%s]", verificationRateLimitPath)
		}
	}
	if c.Enabled != nil && !*c.Enabled {
		return nil, nil
	}

	cfg := ratelimit.DefaultConfig()
	if c.Rate != nil {
		if err := validatePositiveFloat("rate", *c.Rate); err != nil {
			return nil, err
		}
		cfg.Rate = *c.Rate
	}
	if c.Burst != nil {
		if err := validatePositiveFloat("burst", *c.Burst); err != nil {
			return nil, err
		}
		cfg.Burst = *c.Burst
	}
	if c.BaseCost != nil {
		if err := validateNonNegativeFloat("baseCost", *c.BaseCost); err != nil {
			return nil, err
		}
		cfg.BaseCost = *c.BaseCost
	}
	if c.FailureWeight != nil {
		if err := validatePositiveFloat("failureWeight", *c.FailureWeight); err != nil {
			return nil, err
		}
		cfg.FailureWeight = *c.FailureWeight
	}
	if c.MaxBuckets != nil {
		if *c.MaxBuckets <= 0 {
			return nil, errors.Errorf("invalid maxBuckets [%d] for key [%s]: must be positive", *c.MaxBuckets, verificationRateLimitPath)
		}
		cfg.MaxBuckets = *c.MaxBuckets
	}
	if len(c.IdleTimeout) > 0 {
		d, err := time.ParseDuration(c.IdleTimeout)
		if err != nil || d <= 0 {
			return nil, errors.Errorf("invalid idleTimeout [%s] for key [%s]: must be a positive duration", c.IdleTimeout, verificationRateLimitPath)
		}
		cfg.IdleTimeout = d
	}
	cfg.Metrics = mp

	return ratelimit.New(cfg), nil
}
