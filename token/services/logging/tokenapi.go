/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package logging

import (
	"github.com/hyperledger-labs/fabric-smart-client/platform/common/services/logging"
	"go.uber.org/zap/zapcore"
)

// tokenAPIReplacements maps this package's path, which FSC resolves as the caller of
// getTokenAPILogger, to the "panurus" root the token API logged under.
var tokenAPIReplacements = map[string]string{"github.com.LFDT-Panurus.panurus.token.services.logging": "panurus"}

// DebugLogger adapts a Logger to the token API's optional token.DebugEnabler.
type DebugLogger struct {
	Logger
}

// DebugEnabled reports whether the wrapped logger emits debug records.
func (l DebugLogger) DebugEnabled() bool {
	return l.IsEnabledFor(zapcore.DebugLevel)
}

// tokenAPIRoot is the "panurus" logger every token API logger derives from. It is
// resolved once, at package initialisation, so neither a caller's stack depth nor a
// sub-component name can change or fail it later.
var tokenAPIRoot = mustGetTokenAPILogger()

// TokenAPILogger returns the logger the token API uses for the sub-component name,
// named "panurus.<name>", or "panurus" when name is empty. It never panics.
func TokenAPILogger(name string) DebugLogger {
	if len(name) == 0 {
		return DebugLogger{tokenAPIRoot}
	}

	return DebugLogger{tokenAPIRoot.Named(name)}
}

// mustGetTokenAPILogger and getTokenAPILogger mirror MustGetLogger and GetLogger.
// FSC resolves the caller's package a fixed number of frames up, so this chain must
// keep the same depth: the resolved package is then this one.
func mustGetTokenAPILogger() Logger {
	l, err := getTokenAPILogger()
	if err != nil {
		panic(err)
	}

	return l
}

func getTokenAPILogger() (Logger, error) {
	return logging.GetLoggerWithReplacements(tokenAPIReplacements, nil)
}
