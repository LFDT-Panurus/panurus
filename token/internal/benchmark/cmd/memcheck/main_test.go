/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"bytes"
	"testing"
	"text/tabwriter"

	"github.com/google/pprof/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAggregateSamples_PartialSampleTypes(t *testing.T) {
	p := &profile.Profile{
		SampleType: []*profile.ValueType{
			{Type: "alloc_space", Unit: "bytes"},
		},
		Sample: []*profile.Sample{
			{Value: []int64{2048}},
		},
	}

	i1, i2, i3, i4 := findSampleTypeIndices(p)
	require.Equal(t, 0, i1)
	require.Equal(t, -1, i2)
	require.Equal(t, -1, i3)
	require.Equal(t, -1, i4)

	data := aggregateSamples(p, i1, i2, i3, i4)
	assert.Equal(t, int64(2048), data.totalAllocBytes)
	assert.Equal(t, int64(0), data.totalInUseBytes)
}

func TestPrintSections_ZeroTotalsDoNotProduceNaN(t *testing.T) {
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)

	stats := []*FuncStat{
		{Name: "github.com/app/pkg.Foo", FlatAllocBytes: 1000, FlatInUseBytes: 0, Callers: map[string]int64{"main.main": 1000}},
	}
	lines := []*LineStat{
		{File: "a/b/c.go", Line: 10, Function: "pkg.Foo", AllocBytes: 1000},
	}
	labels := []*LabelStat{
		{Name: "worker:1", AllocBytes: 1000, InUseBytes: 0},
	}
	stacks := []StackRecord{
		{Stack: []string{"pkg.Foo", "main.main"}, Bytes: 1000},
	}

	printHotLines(w, lines, 0)
	printLabelStats(w, labels, 0)
	printTopAllocators(w, stats, 0)
	printLeakCandidates(w, stats, 0, 1000)
	printFlameGraph(w, stacks, 0)
	require.NoError(t, w.Flush())

	out := buf.String()
	assert.NotContains(t, out, "NaN")
	assert.NotContains(t, out, "Inf")
}

func TestPrintBlameTrace_NonStdlibLeafStillTagged(t *testing.T) {
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)

	printBlameTrace(w, []string{"github.com/app/pkg.Alloc", "github.com/app/pkg.Caller"})
	require.NoError(t, w.Flush())

	out := buf.String()
	assert.Contains(t, out, "(Allocator)")
	assert.Contains(t, out, "[LIKELY CAUSE / ENTRY POINT]")
}

func TestPrintBlameTrace_StdlibLeafTagsFirstUserFrame(t *testing.T) {
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)

	printBlameTrace(w, []string{"runtime.makeslice", "bytes.makeSlice", "github.com/app/pkg.Handler"})
	require.NoError(t, w.Flush())

	out := buf.String()
	assert.Contains(t, out, "runtime.makeslice  (Allocator)")
	assert.Contains(t, out, "pkg.Handler  <-- [LIKELY CAUSE / ENTRY POINT]")
}

func TestFormatBytes(t *testing.T) {
	assert.Equal(t, "512 B", formatBytes(512))
	assert.Equal(t, "1.0 KB", formatBytes(1024))
	assert.Equal(t, "1.5 MB", formatBytes(1536*1024))
}
