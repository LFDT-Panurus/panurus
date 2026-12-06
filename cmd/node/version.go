/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/LFDT-Panurus/panurus/token/services/buildinfo"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/spf13/cobra"
)

// panurusKey is the key of the Panurus build info in the `version --json` object.
const panurusKey = "panurus"

// withPanurusVersion makes the `version` command in cmds print the Panurus build info after
// the FSC output. With --json it adds the object under the "panurus" key and keeps the FSC
// fields. FSC offers no hook for this: it builds the command and exposes it only through
// cli.Commands.
func withPanurusVersion(cmds []*cobra.Command) error {
	for _, c := range cmds {
		if c.Name() != "version" {
			continue
		}
		fsc := c.RunE
		if fsc == nil {
			return errors.New("the version command has no RunE")
		}
		c.RunE = func(cmd *cobra.Command, args []string) error {
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return errors.Wrap(err, "failed reading the json flag")
			}
			out := cmd.OutOrStdout()
			if !asJSON {
				if err := fsc(cmd, args); err != nil {
					return err
				}
				_, err := fmt.Fprintf(out, " Panurus: %s\n", buildinfo.Get())

				return err
			}

			// Capture the FSC object, then print it with the Panurus info added.
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			defer cmd.SetOut(out)
			if err := fsc(cmd, args); err != nil {
				return err
			}
			raw, err := addPanurus(buf.Bytes(), buildinfo.Get())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, string(raw))

			return err
		}

		return nil
	}

	return errors.New("no version command found")
}

// addPanurus returns the JSON object fsc with the key "panurus" set to info.
func addPanurus(fsc []byte, info buildinfo.Info) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(fsc, &obj); err != nil {
		return nil, errors.Wrap(err, "failed parsing the FSC version report")
	}
	if _, ok := obj[panurusKey]; ok {
		return nil, errors.Errorf("the FSC version report already has the key [%s]", panurusKey)
	}
	raw, err := json.Marshal(info)
	if err != nil {
		return nil, errors.Wrap(err, "failed marshalling the Panurus build info")
	}
	obj[panurusKey] = raw

	out, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return nil, errors.Wrap(err, "failed marshalling the version report")
	}

	return out, nil
}
