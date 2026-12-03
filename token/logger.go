/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import "context"

// Logger is the logging behaviour the token API needs from its host. It is declared
// here, rather than aliased from a logging library, so that the token API carries no
// logging dependency of its own. Any logger exposing these methods satisfies it.
type Logger interface {
	Debugf(template string, args ...any)
	DebugfContext(ctx context.Context, template string, args ...any)
	Infof(template string, args ...any)
	Warnf(template string, args ...any)
}

// LoggerFactory returns the Logger a sub-component should log through. name is the
// dotted name of that component, e.g. the "<network>.<channel>.<namespace>" of a TMS.
type LoggerFactory func(name string) Logger

// DebugEnabler is an optional interface a Logger may implement to tell the token API
// whether debug records are emitted. It is kept off Logger so that the contract stays
// minimal; a logger that does not implement it counts as debug-disabled.
type DebugEnabler interface {
	// DebugEnabled reports whether the logger would emit debug records.
	DebugEnabled() bool
}

// debugEnabled reports whether l would emit debug records. A logger that cannot
// answer counts as debug-disabled, which only skips optional self-checks.
func debugEnabled(l Logger) bool {
	c, ok := l.(DebugEnabler)

	return ok && c.DebugEnabled()
}

// noopLogger discards everything. It stands in for a nil Logger so that the token
// API never has to nil-check before logging.
type noopLogger struct{}

func (noopLogger) Debugf(string, ...any)                         {}
func (noopLogger) DebugfContext(context.Context, string, ...any) {}
func (noopLogger) Infof(string, ...any)                          {}
func (noopLogger) Warnf(string, ...any)                          {}
