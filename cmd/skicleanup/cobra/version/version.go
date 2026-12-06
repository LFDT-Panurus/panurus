/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package version provides the version command of skicleanup.
package version

import (
	"github.com/LFDT-Panurus/panurus/token/services/buildinfo"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/spf13/cobra"
)

// ProgramName is the name of the tool.
const ProgramName = "skicleanup"

// Cmd returns the Cobra command that prints the version information of skicleanup.
func Cmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print skicleanup version.",
		Long: `Print the Panurus version, the protocol versions and the supported drivers of skicleanup.
With --json it prints one JSON object.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return errors.New("trailing args detected")
			}
			// Parsing of the command line is done so silence cmd usage
			cmd.SilenceUsage = true

			return buildinfo.Write(cmd.OutOrStdout(), ProgramName, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the version information as JSON")

	return cmd
}
