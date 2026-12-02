/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sdk

import (
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"go.uber.org/zap/zapcore"
)

// debugLogger adapts a zap-backed logger to the token API's optional DebugEnabler.
type debugLogger struct {
	logging.Logger
}

// DebugEnabled reports whether the wrapped logger emits debug records.
func (l debugLogger) DebugEnabled() bool {
	return l.IsEnabledFor(zapcore.DebugLevel)
}
