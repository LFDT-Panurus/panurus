/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package token

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// testRecorder captures everything logged through the Logger newTestLogger returns,
// so a test can assert on what the code under test logged.
type testRecorder struct {
	mu       sync.Mutex
	messages []string
}

// MessagesContaining returns the recorded messages that contain substr.
func (r *testRecorder) MessagesContaining(substr string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	var res []string
	for _, m := range r.messages {
		if strings.Contains(m, substr) {
			res = append(res, m)
		}
	}

	return res
}

func (r *testRecorder) record(template string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, fmt.Sprintf(template, args...))
}

// testLogger is a Logger that records every message, at every level, into a
// testRecorder. It reports debug as enabled, so the optional self-checks the code
// under test guards on debugEnabled run, as they did under a debug-level logger.
type testLogger struct{ rec *testRecorder }

// newTestLogger returns a recording Logger and the recorder holding its output.
func newTestLogger() (Logger, *testRecorder) {
	rec := &testRecorder{}

	return testLogger{rec: rec}, rec
}

func (l testLogger) Debugf(template string, args ...any) { l.rec.record(template, args...) }

func (l testLogger) DebugfContext(_ context.Context, template string, args ...any) {
	l.rec.record(template, args...)
}

func (l testLogger) Infof(template string, args ...any) { l.rec.record(template, args...) }

func (l testLogger) Warnf(template string, args ...any) { l.rec.record(template, args...) }

func (testLogger) DebugEnabled() bool { return true }
