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

func TestCmd(t *testing.T) {
	cmd := Cmd()
	require.Equal(t, "version", cmd.Use)

	var text bytes.Buffer
	cmd.SetOut(&text)
	cmd.SetArgs([]string{})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, text.String(), ProgramName+":")
	assert.Contains(t, text.String(), "Protocol version: 2")

	cmd = Cmd()
	var raw bytes.Buffer
	cmd.SetOut(&raw)
	cmd.SetArgs([]string{"--json"})
	require.NoError(t, cmd.Execute())
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw.Bytes(), &got))
	assert.Equal(t, ProgramName, got["program"])
	assert.EqualValues(t, driver.ProtocolV2, got["protocol_version"])
	assert.EqualValues(t, 1, got["envelope_version"])
	assert.Equal(t, []any{"fabtoken.v1", "zkatdlognogh.v1"}, got["drivers"])

	cmd = Cmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"extra"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trailing args detected")
}
