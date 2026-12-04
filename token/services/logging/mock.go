/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package logging

import (
	"context"
	"log/slog"
)

// MockLogger is a Logger that discards every record. Its zero value is ready to use.
type MockLogger struct{}

func (*MockLogger) Debug(...any)                                  {}
func (*MockLogger) Debugf(string, ...any)                         {}
func (*MockLogger) Debugw(string, ...any)                         {}
func (*MockLogger) DebugfContext(context.Context, string, ...any) {}
func (*MockLogger) DebugwContext(context.Context, string, ...any) {}
func (*MockLogger) Info(...any)                                   {}
func (*MockLogger) Infof(string, ...any)                          {}
func (*MockLogger) Infow(string, ...any)                          {}
func (*MockLogger) InfofContext(context.Context, string, ...any)  {}
func (*MockLogger) InfowContext(context.Context, string, ...any)  {}
func (*MockLogger) Warn(...any)                                   {}
func (*MockLogger) Warnf(string, ...any)                          {}
func (*MockLogger) Warnw(string, ...any)                          {}
func (*MockLogger) WarnfContext(context.Context, string, ...any)  {}
func (*MockLogger) WarnwContext(context.Context, string, ...any)  {}
func (*MockLogger) Error(...any)                                  {}
func (*MockLogger) Errorf(string, ...any)                         {}
func (*MockLogger) Errorw(string, ...any)                         {}
func (*MockLogger) ErrorfContext(context.Context, string, ...any) {}
func (*MockLogger) ErrorwContext(context.Context, string, ...any) {}
func (*MockLogger) IsEnabledFor(slog.Level) bool                  { return false }
func (l *MockLogger) With(...any) Logger                          { return l }
func (l *MockLogger) Named(string) Logger                         { return l }
