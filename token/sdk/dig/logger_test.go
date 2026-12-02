/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"testing"

	"github.com/LFDT-Panurus/panurus/token"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTokenLoggerFactoryNames checks that TMS loggers keep the names operators match
// in FABRIC_LOGGING_SPEC, independent of the package the factory lives in, and that
// they answer token.DebugEnabler, which gates the debug-only self-checks.
func TestTokenLoggerFactoryNames(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"tms":       "panurus.tms",
		"net.ch.ns": "panurus.net.ch.ns",
	} {
		l := tokenLoggerFactory(name)
		dl, ok := l.(logging.DebugLogger)
		require.True(t, ok, "name [%s]: got [%T]", name, l)
		assert.Equal(t, want, dl.Zap().Name())
		_, ok = l.(token.DebugEnabler)
		assert.True(t, ok, "name [%s] must implement token.DebugEnabler", name)
	}
}
