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

// TokenAPILogger returns the logger the token API uses for the sub-component name,
// named "panurus.<name>", or "panurus" when name is empty.
func TokenAPILogger(name string) DebugLogger {
	return DebugLogger{mustGetTokenAPILogger(name)}
}

// mustGetTokenAPILogger and getTokenAPILogger mirror MustGetLogger and GetLogger.
// FSC resolves the caller's package a fixed number of frames up, so this chain must
// keep the same depth: the resolved package is then this one, not TokenAPILogger's
// caller.
func mustGetTokenAPILogger(name string) Logger {
	l, err := getTokenAPILogger(name)
	if err != nil {
		panic(err)
	}

	return l
}

func getTokenAPILogger(name string) (Logger, error) {
	var params []string
	if len(name) != 0 {
		params = []string{name}
	}

	return logging.GetLoggerWithReplacements(tokenAPIReplacements, params)
}
