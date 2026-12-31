/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/LFDT-Panurus/panurus/token/driver"
	"github.com/LFDT-Panurus/panurus/token/services/buildinfo"
	fscnode "github.com/hyperledger-labs/fabric-smart-client/node"
	"github.com/hyperledger-labs/fabric-smart-client/node/cli"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// run executes the version command of the FSC commands, wrapped, with args.
func run(t *testing.T, args ...string) string {
	t.Helper()

	n, err := fscnode.New("")
	require.NoError(t, err)
	cmds := cli.Commands(n, nil)
	require.NoError(t, withPanurusVersion(cmds))
	root := &cobra.Command{Use: "node"}
	root.AddCommand(cmds...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{"version"}, args...))
	require.NoError(t, root.Execute())

	return out.String()
}

func TestVersionText(t *testing.T) {
	out := run(t)
	assert.Contains(t, out, "FSC version:")
	assert.Contains(t, out, " Panurus: panurus [")
	assert.Contains(t, out, "protocol [2] envelope [1]")
}

func TestVersionJSON(t *testing.T) {
	out := run(t, "--json")
	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	// FSC fields stay.
	for _, k := range []string{"fsc_version", "components", "stores", "framing_epoch"} {
		assert.Contains(t, got, k)
	}
	var p struct {
		Version  string   `json:"panurus_version"`
		Protocol uint32   `json:"protocol_version"`
		Envelope uint32   `json:"envelope_version"`
		Drivers  []string `json:"drivers"`
	}
	require.NoError(t, json.Unmarshal(got[panurusKey], &p))
	assert.NotEmpty(t, p.Version)
	assert.EqualValues(t, driver.ProtocolV2, p.Protocol)
	assert.EqualValues(t, 1, p.Envelope)
	assert.Equal(t, []string{"fabtoken.v1", "zkatdlognogh.v1"}, p.Drivers)
}

func TestWithPanurusVersionNoCommand(t *testing.T) {
	require.Error(t, withPanurusVersion([]*cobra.Command{{Use: "other"}}))
}

func TestAddPanurusRejectsClash(t *testing.T) {
	_, err := addPanurus([]byte(`{"panurus": 1}`), buildinfo.Info{})
	require.Error(t, err)
}
