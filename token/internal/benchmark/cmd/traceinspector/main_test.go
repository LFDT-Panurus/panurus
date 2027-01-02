/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"bytes"
	"runtime/trace"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	exptrace "golang.org/x/exp/trace"
)

func TestAnalyze_FinalizesStillBlockedGoroutines(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, trace.Start(&buf))

	started := make(chan struct{})
	release := make(chan struct{})
	go func() {
		close(started)
		<-release
	}()
	<-started
	time.Sleep(40 * time.Millisecond)
	trace.Stop()
	close(release)

	res, err := analyze(&buf, AnalysisOptions{
		LatencyThreshold: 10 * time.Millisecond,
		BlockThreshold:   10 * time.Millisecond,
	})
	require.NoError(t, err)

	foundBlocked := false
	for _, gs := range res.GoroutineStats {
		if gs.IsRunning && gs.BlockedTime >= 20*time.Millisecond {
			foundBlocked = true

			break
		}
	}
	assert.True(t, foundBlocked, "expected still-blocked goroutine to have finalized BlockedTime >= 20ms")
}

func TestAnalyze_InvalidTraceReturnsError(t *testing.T) {
	_, err := analyze(bytes.NewReader([]byte("not a trace")), AnalysisOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create trace reader")
}

func TestResult_PrintDeterministic(t *testing.T) {
	res := &Result{
		GoroutineStats: map[exptrace.GoID]*GoroutineStats{
			3: {
				ID:            3,
				IsRunning:     true,
				CreationStack: "a.go:3",
				BlockedTime:   10 * time.Millisecond,
				BlockReasons:  map[string]time.Duration{"chan send": 5 * time.Millisecond, "chan receive": 5 * time.Millisecond},
				CPUTime:       20 * time.Millisecond,
				RunningTime:   20 * time.Millisecond,
			},
			1: {
				ID:            1,
				IsRunning:     true,
				CreationStack: "a.go:1",
				BlockedTime:   10 * time.Millisecond,
				BlockReasons:  map[string]time.Duration{"Sync": 10 * time.Millisecond},
				CPUTime:       20 * time.Millisecond,
				RunningTime:   20 * time.Millisecond,
			},
			2: {
				ID:            2,
				IsRunning:     true,
				CreationStack: "a.go:2",
				BlockedTime:   10 * time.Millisecond,
				BlockReasons:  map[string]time.Duration{"Mutex": 10 * time.Millisecond},
				CPUTime:       20 * time.Millisecond,
				RunningTime:   20 * time.Millisecond,
			},
		},
	}

	var buf bytes.Buffer
	res.Fprint(&buf)
	out := buf.String()

	idx1 := strings.Index(out, "[LEAK?] G1 created at: a.go:1")
	idx2 := strings.Index(out, "[LEAK?] G2 created at: a.go:2")
	idx3 := strings.Index(out, "[LEAK?] G3 created at: a.go:3")
	require.NotEqual(t, -1, idx1)
	require.NotEqual(t, -1, idx2)
	require.NotEqual(t, -1, idx3)
	assert.Less(t, idx1, idx2)
	assert.Less(t, idx2, idx3)

	b1 := strings.Index(out, "  G1: 10ms blocked")
	b2 := strings.Index(out, "  G2: 10ms blocked")
	b3 := strings.Index(out, "  G3: 10ms blocked (most time on: chan receive)")
	require.NotEqual(t, -1, b1)
	require.NotEqual(t, -1, b2)
	require.NotEqual(t, -1, b3)
	assert.Less(t, b1, b2)
	assert.Less(t, b2, b3)

	c1 := strings.Index(out, "  G1: CPU=20ms")
	c2 := strings.Index(out, "  G2: CPU=20ms")
	c3 := strings.Index(out, "  G3: CPU=20ms")
	require.NotEqual(t, -1, c1)
	require.NotEqual(t, -1, c2)
	require.NotEqual(t, -1, c3)
	assert.Less(t, c1, c2)
	assert.Less(t, c2, c3)
}
