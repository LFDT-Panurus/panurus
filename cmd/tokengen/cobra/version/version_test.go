/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package version

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetInfo tests the GetInfo function.
func TestGetInfo(t *testing.T) {
	info := GetInfo()
	assert.Contains(t, info, ProgramName)
	assert.Contains(t, info, "Version:")
	assert.Contains(t, info, "Go version:")
	assert.Contains(t, info, "OS/Arch:")
}

// TestCmd tests the Cmd function.
func TestCmd(t *testing.T) {
	cmd := Cmd()
	assert.NotNil(t, cmd)
	assert.Equal(t, "version", cmd.Use)

	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{})
	err := cmd.Execute()
	require.NoError(t, err)
	assert.Contains(t, b.String(), ProgramName)

	// Test with trailing args
	cmd.SetArgs([]string{"extra"})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trailing args detected")
}

// TestCmdReportsPanurus checks that the text and JSON outputs carry the Panurus build info.
func TestCmdReportsPanurus(t *testing.T) {
	cmd := newCommand()
	b := bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, b.String(), "Panurus: panurus [")
	assert.Contains(t, b.String(), "protocol [2] envelope [1]")

	cmd = newCommand()
	b = bytes.NewBufferString("")
	cmd.SetOut(b)
	cmd.SetArgs([]string{"--json"})
	require.NoError(t, cmd.Execute())
	var got map[string]any
	require.NoError(t, json.Unmarshal(b.Bytes(), &got))
	assert.Equal(t, ProgramName, got["program"])
	assert.EqualValues(t, driver.ProtocolV2, got["protocol_version"])
	assert.EqualValues(t, 1, got["envelope_version"])
	assert.Equal(t, []any{"fabtoken.v1", "zkatdlognogh.v1"}, got["drivers"])
	assert.Contains(t, got, "panurus_version")
}
