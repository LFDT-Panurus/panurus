/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package buildinfo

import (
	"bytes"
	"encoding/json"
	"runtime/debug"
	"testing"

	fabdriver "github.com/LFDT-Panurus/panurus/token/core/fabtoken/v1/driver"
	zkdriver "github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/driver"
	"github.com/LFDT-Panurus/panurus/token/driver"
	jsession "github.com/LFDT-Panurus/panurus/token/services/utils/json/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModuleVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		bi   *debug.BuildInfo
		want string
	}{
		{name: "no build info", bi: nil, want: Unknown},
		{name: "not linked", bi: &debug.BuildInfo{Deps: []*debug.Module{{Path: "other", Version: "v1.0.0"}}}, want: Unknown},
		{
			name: "dependency",
			bi:   &debug.BuildInfo{Deps: []*debug.Module{{Path: ModulePath, Version: "v0.29.0"}}},
			want: "v0.29.0",
		},
		{
			name: "dependency replaced by a local directory",
			bi: &debug.BuildInfo{Deps: []*debug.Module{{
				Path: ModulePath, Version: "v0.28.0", Replace: &debug.Module{Path: "./../../"},
			}}},
			want: Devel,
		},
		{
			name: "dependency replaced by a version",
			bi: &debug.BuildInfo{Deps: []*debug.Module{{
				Path: ModulePath, Version: "v0.28.0", Replace: &debug.Module{Path: "example.com/fork", Version: "v0.30.0"},
			}}},
			want: "v0.30.0",
		},
		{name: "main module", bi: &debug.BuildInfo{Main: debug.Module{Path: ModulePath, Version: "v0.29.1"}}, want: "v0.29.1"},
		{name: "main module without version", bi: &debug.BuildInfo{Main: debug.Module{Path: ModulePath}}, want: Devel},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, moduleVersion(tt.bi))
		})
	}
}

func TestGet(t *testing.T) {
	t.Parallel()

	info := Get()
	assert.EqualValues(t, driver.ProtocolV2, info.ProtocolVersion)
	assert.Equal(t, jsession.CurrentVersion, info.EnvelopeVersion)
	assert.Equal(t, []string{"fabtoken.v1", "zkatdlognogh.v1"}, info.Drivers)
	assert.NotEmpty(t, info.PanurusVersion)
}

// TestDriversMatchFactories fails when a driver factory is renamed or versioned without
// the reported identifiers following.
func TestDriversMatchFactories(t *testing.T) {
	t.Parallel()

	got := Drivers()
	assert.Contains(t, got, string(fabdriver.NewPPMFactory().Name))
	assert.Contains(t, got, string(zkdriver.NewPPMFactory().Name))
	assert.Len(t, got, 2)
}

func TestWrite(t *testing.T) {
	t.Parallel()

	var text bytes.Buffer
	require.NoError(t, Write(&text, "tool", false))
	for _, want := range []string{"tool:", "Panurus version:", "Protocol version: 2", "Envelope version: 1", "fabtoken.v1, zkatdlognogh.v1", "Go version:", "OS/Arch:"} {
		assert.Contains(t, text.String(), want)
	}

	var raw bytes.Buffer
	require.NoError(t, Write(&raw, "tool", true))
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw.Bytes(), &got))
	assert.Equal(t, "tool", got["program"])
	assert.EqualValues(t, driver.ProtocolV2, got["protocol_version"])
	assert.EqualValues(t, 1, got["envelope_version"])
	assert.Equal(t, []any{"fabtoken.v1", "zkatdlognogh.v1"}, got["drivers"])
	for _, k := range []string{"panurus_version", "vcs_revision", "vcs_modified", "go_version", "os", "arch"} {
		assert.Contains(t, got, k)
	}
}

func TestInfoFormats(t *testing.T) {
	t.Parallel()

	info := Info{PanurusVersion: "v0.29.0", ProtocolVersion: 1, EnvelopeVersion: 1, Drivers: []string{"a.v1", "b.v1"}}
	assert.Equal(t, "panurus [v0.29.0] protocol [1] envelope [1] drivers [a.v1,b.v1]", info.String())

	raw, err := json.Marshal(info)
	require.NoError(t, err)
	assert.JSONEq(t,
		`{"panurus_version":"v0.29.0","protocol_version":1,"envelope_version":1,"drivers":["a.v1","b.v1"]}`,
		string(raw))
}
