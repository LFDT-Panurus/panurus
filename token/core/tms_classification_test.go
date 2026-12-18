/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package core_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LFDT-Panurus/panurus/token/core"
	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/config"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTMSProvider_FailClosedOnUnreadableSource verifies that ErrTMSNotFound is returned only when
// every public-parameter source positively confirms absence, and never when any source fails to
// answer (network/fetch error, timeout, storage error, unreadable or malformed config).
func TestTMSProvider_FailClosedOnUnreadableSource(t *testing.T) {
	t.Run("fetch error is not ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.fetcher.FetchReturns(nil, errors.New("peer unavailable"))

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)
		assert.Contains(t, err.Error(), "peer unavailable")
	})

	t.Run("fetch timeout is not ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.provider.SetFetchTimeout(20 * time.Millisecond)
		unblock := make(chan struct{})
		defer close(unblock)
		c.fetcher.FetchStub = func() ([]byte, error) {
			<-unblock

			return nil, nil
		}

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)
		assert.Contains(t, err.Error(), "timed out")
	})

	t.Run("storage error is not ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.storage.PublicParamsReturns(nil, errors.New("db I/O error"))

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)
		assert.Contains(t, err.Error(), "db I/O error")
	})

	t.Run("config lookup error is not ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.config.ConfigurationForReturns(nil, errors.New("corrupt config"))

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)
		assert.Contains(t, err.Error(), "corrupt config")
	})

	t.Run("malformed publicParameters config is not ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.config.ConfigurationForReturns(c.tmsConfig, nil)
		c.tmsConfig.UnmarshalKeyReturns(errors.New("yaml decode error"))

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)
		assert.Contains(t, err.Error(), "yaml decode error")
	})

	t.Run("unreadable publicParameters.path is not ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.config.ConfigurationForReturns(c.tmsConfig, nil)
		missingPath := filepath.Join(c.tempDir, "does-not-exist.bin")
		c.tmsConfig.UnmarshalKeyStub = func(_ string, rawVal any) error {
			rawVal.(*core.PublicParameters).Path = missingPath

			return nil
		}

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)
		assert.Contains(t, err.Error(), missingPath)
	})

	t.Run("empty file at publicParameters.path is not ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.config.ConfigurationForReturns(c.tmsConfig, nil)
		emptyPath := filepath.Join(c.tempDir, "empty-pp.bin")
		require.NoError(t, os.WriteFile(emptyPath, nil, 0o600))
		c.tmsConfig.UnmarshalKeyStub = func(_ string, rawVal any) error {
			rawVal.(*core.PublicParameters).Path = emptyPath

			return nil
		}

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)
		assert.Contains(t, err.Error(), "is empty")
	})

	t.Run("all sources confirmed empty returns ErrTMSNotFound", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.storage.PublicParamsReturns(nil, nil)
		c.config.ConfigurationForReturns(nil, config.ErrConfigurationNotFound)
		c.fetcher.FetchReturns(nil, nil)

		_, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.Error(t, err)
		require.ErrorIs(t, err, core.ErrTMSNotFound)
	})

	t.Run("configured publicParameters.path masks a fetch failure", func(t *testing.T) {
		c := newPPFallbackContext(t)
		c.fetcher.FetchReturns(nil, errors.New("peer unavailable"))
		configPP := c.pubParams(t, "ok")
		require.NoError(t, os.WriteFile(c.configPPPath, configPP, 0o600))
		c.config.ConfigurationForReturns(c.tmsConfig, nil)
		c.tmsConfig.UnmarshalKeyStub = func(_ string, rawVal any) error {
			rawVal.(*core.PublicParameters).Path = c.configPPPath

			return nil
		}

		tms, err := c.provider.GetTokenManagerService(newPPFallbackOpts(c, nil))
		require.NoError(t, err)
		assert.Equal(t, c.tms, tms)
	})

	t.Run("classification is re-evaluated per request and not cached on failure", func(t *testing.T) {
		c := newPPFallbackContext(t)
		opts := newPPFallbackOpts(c, nil)

		// First call: fetch fails -> fails closed (not ErrTMSNotFound).
		c.fetcher.FetchReturns(nil, errors.New("peer down"))
		_, err := c.provider.GetTokenManagerService(opts)
		require.Error(t, err)
		require.NotErrorIs(t, err, core.ErrTMSNotFound)

		// Second call: peer recovers and confirms empty -> ErrTMSNotFound.
		c.fetcher.FetchReturns(nil, nil)
		_, err = c.provider.GetTokenManagerService(opts)
		require.Error(t, err)
		require.ErrorIs(t, err, core.ErrTMSNotFound)

		// Third call: ledger now holds valid params -> succeeds.
		c.fetcher.FetchReturns(c.pubParams(t, "ok"), nil)
		tms, err := c.provider.GetTokenManagerService(opts)
		require.NoError(t, err)
		assert.Equal(t, c.tms, tms)
	})
}

var _ = driver.ServiceOptions{}
