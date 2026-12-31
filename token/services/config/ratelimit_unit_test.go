/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package config_test

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/LFDT-Panurus/panurus/token/services/config/mocks"
	"github.com/LFDT-Panurus/panurus/token/services/network/common/ratelimit"
	fscconfig "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/config"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/metrics/disabled"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewVerificationRateLimiter_DefaultsEnabled(t *testing.T) {
	cp := &mocks.Provider{}
	cp.IsSetReturns(false)

	l, err := config.NewVerificationRateLimiter(cp, &disabled.Provider{})
	require.NoError(t, err)
	require.NotNil(t, l)

	done, err := l.Allow("fsc_endorser", "peer-1")
	require.NoError(t, err)
	done(false)
}

func TestNewVerificationRateLimiter_DisabledExplicitly(t *testing.T) {
	cp, err := fscconfig.NewService("./testdata/token0")
	require.NoError(t, err)
	require.NoError(t, cp.MergeConfig([]byte("token:\n  validation:\n    rateLimit:\n      enabled: false\n")))

	l, err := config.NewVerificationRateLimiter(cp, &disabled.Provider{})
	require.NoError(t, err)
	assert.Nil(t, l)
}

func TestNewVerificationRateLimiter_PartialOverride(t *testing.T) {
	cp, err := fscconfig.NewService("./testdata/token0")
	require.NoError(t, err)
	require.NoError(t, cp.MergeConfig([]byte(
		"token:\n  validation:\n    rateLimit:\n      rate: 10\n      burst: 20\n      failureWeight: 20\n      idleTimeout: 2m\n",
	)))

	l, err := config.NewVerificationRateLimiter(cp, &disabled.Provider{})
	require.NoError(t, err)
	require.NotNil(t, l)

	// Burst=20, FailureWeight=20 -> 1 failed request exhausts the bucket.
	done, err := l.Allow("fsc_endorser", "peer-1")
	require.NoError(t, err)
	done(true)

	_, err = l.Allow("fsc_endorser", "peer-1")
	require.ErrorIs(t, err, ratelimit.ErrRateLimited)
}

func TestNewVerificationRateLimiter_InvalidValues(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{"negative rate", "rate: -1", "invalid rate"},
		{"zero burst", "burst: 0", "invalid burst"},
		{"negative baseCost", "baseCost: -0.5", "invalid baseCost"},
		{"zero failureWeight", "failureWeight: 0", "invalid failureWeight"},
		{"negative maxBuckets", "maxBuckets: -10", "invalid maxBuckets"},
		{"negative idleTimeout", "idleTimeout: -5s", "invalid idleTimeout"},
		{"unparseable idleTimeout", "idleTimeout: not-a-duration", "invalid idleTimeout"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp, err := fscconfig.NewService("./testdata/token0")
			require.NoError(t, err)
			require.NoError(t, cp.MergeConfig([]byte("token:\n  validation:\n    rateLimit:\n      "+tc.yaml+"\n")))

			_, err = config.NewVerificationRateLimiter(cp, &disabled.Provider{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestNewVerificationRateLimiter_UnmarshalError(t *testing.T) {
	cp := &mocks.Provider{}
	cp.IsSetReturns(true)
	cp.UnmarshalKeyReturns(assert.AnError)

	_, err := config.NewVerificationRateLimiter(cp, &disabled.Provider{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid configuration")
}
