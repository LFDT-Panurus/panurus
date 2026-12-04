/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package logging_test

import (
	"testing"

	"log/slog"

	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/stretchr/testify/assert"
)

// TestTokenAPILoggerNames pins the names the token API logs under. Operators match
// them in FABRIC_LOGGING_SPEC, so they must not depend on the caller's package.
func TestTokenAPILoggerNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "", want: "panurus"},
		{name: "tms", want: "panurus.tms"},
		{name: "net.ch.ns", want: "panurus.net.ch.ns"},
	} {
		assert.Equal(t, tc.want, loggerName(t, logging.TokenAPILogger(tc.name)), "name [%s]", tc.name)
	}
}

func TestDebugLoggerDebugEnabled(t *testing.T) {
	t.Parallel()

	l := logging.TokenAPILogger("tms")
	assert.Equal(t, l.IsEnabledFor(slog.LevelDebug), l.DebugEnabled())
}

// TestTokenAPILoggerAcceptsAnyName checks that a TMS name outside the logging
// library's name syntax (here a space) yields a logger instead of a panic: the name
// comes from configuration, and a bad one must not take the node down.
func TestTokenAPILoggerAcceptsAnyName(t *testing.T) {
	var l logging.DebugLogger
	assert.NotPanics(t, func() { l = logging.TokenAPILogger("my net.ch.ns") })
	assert.Equal(t, "panurus.my net.ch.ns", loggerName(t, l))
}
