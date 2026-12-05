/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package version

import (
	"fmt"
	"runtime"
	"runtime/debug"

	"github.com/LFDT-Panurus/panurus/token/services/buildinfo"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/spf13/cobra"
)

const ProgramName = "tokengen"

// Commit, Time, Modified hold build-time information.
var Commit, Time, Modified = func() (string, string, string) {
	if info, ok := debug.ReadBuildInfo(); ok {
		var revision string
		var time string
		var modified string
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				revision = setting.Value
			}
			if setting.Key == "vcs.time" {
				time = setting.Value
			}
			if setting.Key == "vcs.modified" {
				modified = setting.Value
			}
		}

		return revision, time, modified
	}

	return "", "", ""
}()

// Cmd returns the Cobra Command for printing the version.
func Cmd() *cobra.Command {
	return cobraCommand
}

var cobraCommand = newCommand()

func newCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print tokengen version.",
		Long: `Print current version of tokengen, the Panurus version, the protocol versions and the supported drivers.
With --json it prints one JSON object.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return errors.New("trailing args detected")
			}
			// Parsing of the command line is done so silence cmd usage
			cmd.SilenceUsage = true
			if asJSON {
				return buildinfo.Write(cmd.OutOrStdout(), ProgramName, true)
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s Panurus: %s\n", GetInfo(), buildinfo.Get())

			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the version information as JSON")

	return cmd
}

// GetInfo returns version information for the tokengen tool.
func GetInfo() string {
	return fmt.Sprintf("%s\n"+
		" Version: (%s, %s, %s)\n "+
		" Go version: %s\n"+
		" OS/Arch: %s\n",
		ProgramName, Commit, Time, Modified,
		runtime.Version(),
		fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH))
}
